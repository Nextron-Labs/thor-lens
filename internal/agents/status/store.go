package status

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// parseTimeString tries multiple time formats to parse a time string
func parseTimeString(s string) time.Time {
	formats := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02 15:04:05",       // SQLite CURRENT_TIMESTAMP format
		"2006-01-02T15:04:05",       // ISO without timezone
		"2006-01-02T15:04:05Z07:00", // ISO with timezone
	}
	for _, format := range formats {
		if t, err := time.Parse(format, s); err == nil {
			return t
		}
	}
	// Return current time as fallback to avoid year 0001 issue
	return time.Now()
}

// StatusStore manages agent execution status in SQLite
type StatusStore struct {
	db *sql.DB
}

// NewStatusStore creates a new status store
func NewStatusStore(caseDir string) (*StatusStore, error) {
	dbPath := filepath.Join(caseDir, "agent_status.sqlite")
	db, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL")
	if err != nil {
		return nil, fmt.Errorf("failed to open status database: %w", err)
	}

	store := &StatusStore{db: db}
	if err := store.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to migrate status database: %w", err)
	}

	return store, nil
}

// migrate creates the database schema
func (s *StatusStore) migrate() error {
	schema := `
		CREATE TABLE IF NOT EXISTS agent_runs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id TEXT NOT NULL UNIQUE,
			scenario_name TEXT NOT NULL,
			scenario_path TEXT NOT NULL,
			status TEXT NOT NULL,
			started_at TEXT DEFAULT CURRENT_TIMESTAMP,
			completed_at TEXT,
			error_message TEXT,
			dry_run BOOLEAN DEFAULT 0
		);

		CREATE TABLE IF NOT EXISTS agent_steps (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id TEXT NOT NULL,
			step_index INTEGER NOT NULL,
			step_name TEXT NOT NULL,
			step_type TEXT NOT NULL,
			status TEXT NOT NULL,
			started_at TEXT,
			completed_at TEXT,
			error_message TEXT,
			FOREIGN KEY (run_id) REFERENCES agent_runs(run_id) ON DELETE CASCADE
		);

		CREATE TABLE IF NOT EXISTS agent_stats (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id TEXT NOT NULL UNIQUE,
			events_analyzed INTEGER DEFAULT 0,
			tags_applied INTEGER DEFAULT 0,
			comments_added INTEGER DEFAULT 0,
			bookmarks_set INTEGER DEFAULT 0,
			llm_calls INTEGER DEFAULT 0,
			mcp_calls INTEGER DEFAULT 0,
			todos_processed INTEGER DEFAULT 0,
			todos_skipped INTEGER DEFAULT 0,
			todos_failed INTEGER DEFAULT 0,
			updated_at TEXT DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (run_id) REFERENCES agent_runs(run_id) ON DELETE CASCADE
		);

		CREATE TABLE IF NOT EXISTS agent_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id TEXT NOT NULL,
			step_index INTEGER,
			level TEXT NOT NULL,
			message TEXT NOT NULL,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (run_id) REFERENCES agent_runs(run_id) ON DELETE CASCADE
		);

		CREATE INDEX IF NOT EXISTS idx_agent_runs_status ON agent_runs(status);
		CREATE INDEX IF NOT EXISTS idx_agent_runs_started_at ON agent_runs(started_at DESC);
		CREATE INDEX IF NOT EXISTS idx_agent_steps_run_id ON agent_steps(run_id);
		CREATE INDEX IF NOT EXISTS idx_agent_logs_run_id ON agent_logs(run_id);
	`

	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}

	// Migrate: Add new columns to agent_stats if they don't exist
	migrations := []string{
		"ALTER TABLE agent_stats ADD COLUMN mcp_calls INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN todos_processed INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN todos_skipped INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN todos_failed INTEGER DEFAULT 0",
	}
	for _, migration := range migrations {
		// SQLite doesn't support IF NOT EXISTS for ALTER TABLE ADD COLUMN
		// So we'll just ignore errors (column already exists)
		s.db.Exec(migration)
	}

	return nil
}

// Close closes the database connection
func (s *StatusStore) Close() error {
	return s.db.Close()
}

// CreateRun creates a new agent run record
func (s *StatusStore) CreateRun(runID, scenarioName, scenarioPath string, dryRun bool) error {
	_, err := s.db.Exec(
		"INSERT INTO agent_runs (run_id, scenario_name, scenario_path, status, dry_run) VALUES (?, ?, ?, 'pending', ?)",
		runID, scenarioName, scenarioPath, dryRun,
	)
	if err != nil {
		return fmt.Errorf("failed to create run: %w", err)
	}

	// Initialize stats
	_, err = s.db.Exec(
		"INSERT INTO agent_stats (run_id) VALUES (?)",
		runID,
	)
	if err != nil {
		return fmt.Errorf("failed to initialize stats: %w", err)
	}

	return nil
}

// UpdateRunStatus updates the status of a run
func (s *StatusStore) UpdateRunStatus(runID, status, errorMsg string) error {
	now := time.Now().Format(time.RFC3339)

	var err error
	if status == "completed" || status == "partial" || status == "failed" || status == "cancelled" {
		_, err = s.db.Exec(
			"UPDATE agent_runs SET status = ?, completed_at = ?, error_message = ? WHERE run_id = ?",
			status, now, errorMsg, runID,
		)
	} else {
		_, err = s.db.Exec(
			"UPDATE agent_runs SET status = ?, error_message = ? WHERE run_id = ?",
			status, errorMsg, runID,
		)
	}

	if err != nil {
		return fmt.Errorf("failed to update run status: %w", err)
	}
	return nil
}

// AddStep adds a step to a run
func (s *StatusStore) AddStep(runID string, stepIndex int, stepName, stepType string) error {
	_, err := s.db.Exec(
		"INSERT INTO agent_steps (run_id, step_index, step_name, step_type, status) VALUES (?, ?, ?, ?, 'pending')",
		runID, stepIndex, stepName, stepType,
	)
	if err != nil {
		return fmt.Errorf("failed to add step: %w", err)
	}
	return nil
}

// UpdateStepStatus updates the status of a step
func (s *StatusStore) UpdateStepStatus(runID string, stepIndex int, status, errorMsg string) error {
	now := time.Now().Format(time.RFC3339)

	var err error
	if status == "running" {
		_, err = s.db.Exec(
			"UPDATE agent_steps SET status = ?, started_at = ? WHERE run_id = ? AND step_index = ?",
			status, now, runID, stepIndex,
		)
	} else if status == "completed" || status == "partial" || status == "failed" || status == "cancelled" {
		_, err = s.db.Exec(
			"UPDATE agent_steps SET status = ?, completed_at = ?, error_message = ? WHERE run_id = ? AND step_index = ?",
			status, now, errorMsg, runID, stepIndex,
		)
	} else {
		_, err = s.db.Exec(
			"UPDATE agent_steps SET status = ?, error_message = ? WHERE run_id = ? AND step_index = ?",
			status, errorMsg, runID, stepIndex,
		)
	}

	if err != nil {
		return fmt.Errorf("failed to update step status: %w", err)
	}
	return nil
}

// UpdateStats updates execution statistics
func (s *StatusStore) UpdateStats(runID string, stats AgentStats) error {
	now := time.Now().Format(time.RFC3339)
	_, err := s.db.Exec(
		`UPDATE agent_stats SET 
			events_analyzed = ?,
			tags_applied = ?,
			comments_added = ?,
			bookmarks_set = ?,
			llm_calls = ?,
			mcp_calls = ?,
			todos_processed = ?,
			todos_skipped = ?,
			todos_failed = ?,
			updated_at = ?
		WHERE run_id = ?`,
		stats.EventsAnalyzed,
		stats.TagsApplied,
		stats.CommentsAdded,
		stats.BookmarksSet,
		stats.LLMCalls,
		stats.MCPCalls,
		stats.TodosProcessed,
		stats.TodosSkipped,
		stats.TodosFailed,
		now,
		runID,
	)
	if err != nil {
		return fmt.Errorf("failed to update stats: %w", err)
	}
	return nil
}

// GetRun retrieves a run by ID
func (s *StatusStore) GetRun(runID string) (*AgentRun, error) {
	var run AgentRun
	var startedAt, completedAt, errorMsg sql.NullString
	var stats AgentStats

	err := s.db.QueryRow(
		`SELECT r.id, r.run_id, r.scenario_name, r.scenario_path, r.status, 
			r.started_at, r.completed_at, r.error_message, r.dry_run,
			s.events_analyzed, s.tags_applied, s.comments_added, s.bookmarks_set,
			s.llm_calls, s.mcp_calls, s.todos_processed, s.todos_skipped, s.todos_failed
		FROM agent_runs r
		LEFT JOIN agent_stats s ON r.run_id = s.run_id
		WHERE r.run_id = ?`,
		runID,
	).Scan(
		&run.ID, &run.RunID, &run.ScenarioName, &run.ScenarioPath, &run.Status,
		&startedAt, &completedAt, &errorMsg, &run.DryRun,
		&stats.EventsAnalyzed, &stats.TagsApplied, &stats.CommentsAdded, &stats.BookmarksSet,
		&stats.LLMCalls, &stats.MCPCalls, &stats.TodosProcessed, &stats.TodosSkipped, &stats.TodosFailed,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("run not found: %s", runID)
		}
		return nil, fmt.Errorf("failed to get run: %w", err)
	}

	if startedAt.Valid {
		// Try multiple time formats since SQLite CURRENT_TIMESTAMP uses different format
		run.StartedAt = parseTimeString(startedAt.String)
	}
	if completedAt.Valid {
		completed := parseTimeString(completedAt.String)
		run.CompletedAt = &completed
	}
	if errorMsg.Valid {
		run.ErrorMessage = errorMsg.String
	}

	// Only include stats if at least one field is non-zero
	if hasStats(stats) {
		run.Stats = &stats
	}

	return &run, nil
}

// ListRuns lists runs with optional status filter
func (s *StatusStore) ListRuns(statusFilter string, limit int) ([]AgentRun, error) {
	var query string
	var args []interface{}

	if statusFilter != "" {
		query = `SELECT r.id, r.run_id, r.scenario_name, r.scenario_path, r.status, 
			r.started_at, r.completed_at, r.error_message, r.dry_run,
			s.events_analyzed, s.tags_applied, s.comments_added, s.bookmarks_set,
			s.llm_calls, s.mcp_calls, s.todos_processed, s.todos_skipped, s.todos_failed
		FROM agent_runs r
		LEFT JOIN agent_stats s ON r.run_id = s.run_id
		WHERE r.status = ? ORDER BY r.started_at DESC LIMIT ?`
		args = []interface{}{statusFilter, limit}
	} else {
		query = `SELECT r.id, r.run_id, r.scenario_name, r.scenario_path, r.status, 
			r.started_at, r.completed_at, r.error_message, r.dry_run,
			s.events_analyzed, s.tags_applied, s.comments_added, s.bookmarks_set,
			s.llm_calls, s.mcp_calls, s.todos_processed, s.todos_skipped, s.todos_failed
		FROM agent_runs r
		LEFT JOIN agent_stats s ON r.run_id = s.run_id
		ORDER BY r.started_at DESC LIMIT ?`
		args = []interface{}{limit}
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list runs: %w", err)
	}
	defer rows.Close()

	// Initialize as empty slice (not nil) so JSON marshals to [] not null
	runs := make([]AgentRun, 0)
	for rows.Next() {
		var run AgentRun
		var startedAt, completedAt, errorMsg sql.NullString
		var stats AgentStats

		err := rows.Scan(
			&run.ID, &run.RunID, &run.ScenarioName, &run.ScenarioPath, &run.Status,
			&startedAt, &completedAt, &errorMsg, &run.DryRun,
			&stats.EventsAnalyzed, &stats.TagsApplied, &stats.CommentsAdded, &stats.BookmarksSet,
			&stats.LLMCalls, &stats.MCPCalls, &stats.TodosProcessed, &stats.TodosSkipped, &stats.TodosFailed,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan run: %w", err)
		}

		if startedAt.Valid {
			run.StartedAt = parseTimeString(startedAt.String)
		}
		if completedAt.Valid {
			completed := parseTimeString(completedAt.String)
			run.CompletedAt = &completed
		}
		if errorMsg.Valid {
			run.ErrorMessage = errorMsg.String
		}

		// Only include stats if at least one field is non-zero
		if hasStats(stats) {
			run.Stats = &stats
		}

		runs = append(runs, run)
	}

	return runs, rows.Err()
}

// GetRunSteps retrieves all steps for a run
func (s *StatusStore) GetRunSteps(runID string) ([]AgentStep, error) {
	rows, err := s.db.Query(
		"SELECT id, run_id, step_index, step_name, step_type, status, started_at, completed_at, error_message FROM agent_steps WHERE run_id = ? ORDER BY step_index",
		runID,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to get steps: %w", err)
	}
	defer rows.Close()

	var steps []AgentStep
	for rows.Next() {
		var step AgentStep
		var startedAt, completedAt, errorMsg sql.NullString

		err := rows.Scan(
			&step.ID, &step.RunID, &step.StepIndex, &step.StepName, &step.StepType, &step.Status,
			&startedAt, &completedAt, &errorMsg,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan step: %w", err)
		}

		if startedAt.Valid {
			started := parseTimeString(startedAt.String)
			step.StartedAt = &started
		}
		if completedAt.Valid {
			completed := parseTimeString(completedAt.String)
			step.CompletedAt = &completed
		}
		if errorMsg.Valid {
			step.ErrorMessage = errorMsg.String
		}

		steps = append(steps, step)
	}

	return steps, rows.Err()
}

// GetRunStats retrieves statistics for a run
func (s *StatusStore) GetRunStats(runID string) (*AgentStats, error) {
	var stats AgentStats
	var updatedAt sql.NullString

	err := s.db.QueryRow(
		"SELECT id, run_id, events_analyzed, tags_applied, comments_added, bookmarks_set, llm_calls, mcp_calls, todos_processed, todos_skipped, todos_failed, updated_at FROM agent_stats WHERE run_id = ?",
		runID,
	).Scan(
		&stats.ID, &stats.RunID, &stats.EventsAnalyzed, &stats.TagsApplied,
		&stats.CommentsAdded, &stats.BookmarksSet, &stats.LLMCalls, &stats.MCPCalls,
		&stats.TodosProcessed, &stats.TodosSkipped, &stats.TodosFailed, &updatedAt,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("stats not found for run: %s", runID)
		}
		return nil, fmt.Errorf("failed to get stats: %w", err)
	}

	if updatedAt.Valid {
		stats.UpdatedAt = parseTimeString(updatedAt.String)
	}

	return &stats, nil
}

func hasStats(stats AgentStats) bool {
	return stats.EventsAnalyzed > 0 || stats.TagsApplied > 0 ||
		stats.CommentsAdded > 0 || stats.BookmarksSet > 0 || stats.LLMCalls > 0 ||
		stats.MCPCalls > 0 || stats.TodosProcessed > 0 || stats.TodosSkipped > 0 ||
		stats.TodosFailed > 0
}

// AddLog adds a log entry
func (s *StatusStore) AddLog(runID string, stepIndex *int, level, message string) error {
	_, err := s.db.Exec(
		"INSERT INTO agent_logs (run_id, step_index, level, message) VALUES (?, ?, ?, ?)",
		runID, stepIndex, level, message,
	)
	if err != nil {
		return fmt.Errorf("failed to add log: %w", err)
	}
	return nil
}

// DeleteRun deletes a run and all associated data (steps, stats, logs)
// Foreign key CASCADE will automatically delete related records
func (s *StatusStore) DeleteRun(runID string) error {
	_, err := s.db.Exec("DELETE FROM agent_runs WHERE run_id = ?", runID)
	if err != nil {
		return fmt.Errorf("failed to delete run: %w", err)
	}
	return nil
}
