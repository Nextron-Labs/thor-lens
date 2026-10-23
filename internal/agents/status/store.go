package status

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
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

// sqliteDSN returns the go-sqlite3 DSN that opens the database file dbPath with
// the given connection parameters. go-sqlite3 splits the DSN at the first '?',
// so a '?' inside the path (a case folder named "q?a") would cut the file name
// short and open a different, shared file. Only such paths are passed as a
// file: URI with an escaped path; every other path keeps the plain form.
// This is a copy of sqliteDSN in internal/storage/annotations.go; sharing it
// would make this package depend on the DuckDB-backed storage package.
func sqliteDSN(dbPath, params string) string {
	if !strings.Contains(dbPath, "?") {
		return dbPath + "?" + params
	}
	return "file:" + (&url.URL{Path: filepath.ToSlash(dbPath)}).EscapedPath() + "?" + params
}

// NewStatusStore creates a new status store
func NewStatusStore(caseDir string) (*StatusStore, error) {
	dbPath := filepath.Join(caseDir, "agent_status.sqlite")
	db, err := sql.Open("sqlite3", sqliteDSN(dbPath, "_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000"))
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
			scenario_id TEXT NOT NULL DEFAULT '',
			scenario_name TEXT NOT NULL,
			scenario_path TEXT NOT NULL,
			llm_provider TEXT NOT NULL DEFAULT '',
			llm_model TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			started_at TEXT DEFAULT CURRENT_TIMESTAMP,
			completed_at TEXT,
			error_message TEXT,
			dry_run BOOLEAN DEFAULT 0,
			annotations_reverted_at TEXT,
			annotation_revert_status TEXT NOT NULL DEFAULT '',
			max_runtime_seconds INTEGER NOT NULL DEFAULT 0,
			max_llm_calls INTEGER NOT NULL DEFAULT 0,
			max_actions INTEGER NOT NULL DEFAULT 0,
			max_steps INTEGER NOT NULL DEFAULT 0,
			max_depth INTEGER NOT NULL DEFAULT 0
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
			http_requests INTEGER DEFAULT 0,
			input_tokens INTEGER DEFAULT 0,
			output_tokens INTEGER DEFAULT 0,
			total_tokens INTEGER DEFAULT 0,
			mcp_calls INTEGER DEFAULT 0,
			todos_processed INTEGER DEFAULT 0,
			todos_skipped INTEGER DEFAULT 0,
			todos_failed INTEGER DEFAULT 0,
			steps_taken INTEGER DEFAULT 0,
			max_depth_reached INTEGER DEFAULT 0,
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

		CREATE TABLE IF NOT EXISTS agent_investigation_trace (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id TEXT NOT NULL,
			sequence INTEGER NOT NULL,
			timestamp TEXT NOT NULL,
			phase TEXT NOT NULL,
			kind TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL,
			details TEXT,
			event_id TEXT,
			todo_id TEXT,
			tool_name TEXT,
			query TEXT,
			result_count INTEGER,
			decision TEXT,
			metadata_json TEXT,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(run_id, sequence),
			FOREIGN KEY (run_id) REFERENCES agent_runs(run_id) ON DELETE CASCADE
		);

		CREATE INDEX IF NOT EXISTS idx_agent_runs_status ON agent_runs(status);
		CREATE INDEX IF NOT EXISTS idx_agent_runs_started_at ON agent_runs(started_at DESC);
		CREATE INDEX IF NOT EXISTS idx_agent_steps_run_id ON agent_steps(run_id);
		CREATE INDEX IF NOT EXISTS idx_agent_logs_run_id ON agent_logs(run_id);
		CREATE INDEX IF NOT EXISTS idx_agent_trace_run_sequence
			ON agent_investigation_trace(run_id, sequence);
		CREATE INDEX IF NOT EXISTS idx_agent_trace_event_id
			ON agent_investigation_trace(event_id);
	`

	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}

	// Add columns introduced after the original status schema. SQLite does not
	// support IF NOT EXISTS for ALTER TABLE ADD COLUMN, so duplicate-column
	// errors are the expected no-op when reopening a current case. Other errors
	// must remain fatal so a partially migrated case is never opened silently.
	migrations := []string{
		"ALTER TABLE agent_runs ADD COLUMN scenario_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE agent_runs ADD COLUMN llm_provider TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE agent_runs ADD COLUMN llm_model TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE agent_runs ADD COLUMN annotations_reverted_at TEXT",
		"ALTER TABLE agent_runs ADD COLUMN annotation_revert_status TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE agent_runs ADD COLUMN max_runtime_seconds INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE agent_runs ADD COLUMN max_llm_calls INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE agent_runs ADD COLUMN max_actions INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE agent_runs ADD COLUMN max_steps INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE agent_runs ADD COLUMN max_depth INTEGER NOT NULL DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN mcp_calls INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN http_requests INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN input_tokens INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN output_tokens INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN total_tokens INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN todos_processed INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN todos_skipped INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN todos_failed INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN steps_taken INTEGER DEFAULT 0",
		"ALTER TABLE agent_stats ADD COLUMN max_depth_reached INTEGER DEFAULT 0",
	}
	for _, migration := range migrations {
		if _, err := s.db.Exec(migration); err != nil &&
			!strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("apply status migration %q: %w", migration, err)
		}
	}

	return nil
}

// Close closes the database connection
func (s *StatusStore) Close() error {
	return s.db.Close()
}

// ReferencedEventIDs returns evidence IDs retained in completed or active
// investigation traces. Evidence-set mutations use this to avoid leaving an
// AI assessment history pointing at an event that no longer exists.
func (s *StatusStore) ReferencedEventIDs() ([]string, error) {
	rows, err := s.db.Query(`
		SELECT DISTINCT event_id
		FROM agent_investigation_trace
		WHERE event_id IS NOT NULL AND TRIM(event_id) <> ''
		ORDER BY event_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]string, 0)
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			return nil, err
		}
		result = append(result, eventID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// CreateRun creates a new agent run record
func (s *StatusStore) CreateRun(runID, scenarioName, scenarioPath string, dryRun bool) error {
	return s.CreateRunWithScenarioID(runID, "", scenarioName, scenarioPath, dryRun)
}

// CreateRunWithScenarioID creates a run while retaining the stable scenario
// identifier used by annotation provenance and evaluation tooling.
func (s *StatusStore) CreateRunWithScenarioID(runID, scenarioID, scenarioName, scenarioPath string, dryRun bool) error {
	return s.CreateRunWithLimits(runID, scenarioID, scenarioName, scenarioPath, dryRun, AgentRunLimits{})
}

// CreateRunWithLimits creates a run and snapshots its effective execution
// budget so the UI can compare live and historical usage against the exact
// limits that governed that run.
func (s *StatusStore) CreateRunWithLimits(runID, scenarioID, scenarioName, scenarioPath string, dryRun bool, limits AgentRunLimits) error {
	// The run and its stats row are created in one transaction, so a failure
	// between the two inserts cannot leave a run without stats behind.
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin run creation: %w", err)
	}
	defer tx.Rollback()

	_, err = tx.Exec(
		`INSERT INTO agent_runs (
			run_id, scenario_id, scenario_name, scenario_path, status, dry_run,
			max_runtime_seconds, max_llm_calls, max_actions, max_steps, max_depth
		) VALUES (?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?)`,
		runID, scenarioID, scenarioName, scenarioPath, dryRun,
		limits.MaxRuntimeSeconds, limits.MaxLLMCalls, limits.MaxActions, limits.MaxSteps, limits.MaxDepth,
	)
	if err != nil {
		return fmt.Errorf("failed to create run: %w", err)
	}

	// Initialize stats
	_, err = tx.Exec(
		"INSERT INTO agent_stats (run_id) VALUES (?)",
		runID,
	)
	if err != nil {
		return fmt.Errorf("failed to initialize stats: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit run creation: %w", err)
	}
	return nil
}

// UpdateRunLLM records the effective provider and model used by a run. The
// model may become more specific after a provider resolves an alias.
func (s *StatusStore) UpdateRunLLM(runID, provider, model string) error {
	_, err := s.db.Exec(
		"UPDATE agent_runs SET llm_provider = ?, llm_model = ? WHERE run_id = ?",
		provider, model, runID,
	)
	if err != nil {
		return fmt.Errorf("failed to update run LLM metadata: %w", err)
	}
	return nil
}

// UpdateRunStatus updates the status of a run
func (s *StatusStore) UpdateRunStatus(runID, status, errorMsg string) error {
	now := time.Now().Format(time.RFC3339)

	var err error
	if status == "completed" || status == "partial" || status == "failed" || status == "cancelled" {
		_, err = s.db.Exec(
			`UPDATE agent_runs
			 SET status = ?, completed_at = ?, error_message = ?
			 WHERE run_id = ? AND status IN ('pending', 'running')`,
			status, now, errorMsg, runID,
		)
	} else {
		_, err = s.db.Exec(
			`UPDATE agent_runs
			 SET status = ?, error_message = ?
			 WHERE run_id = ? AND status IN ('pending', 'running')`,
			status, errorMsg, runID,
		)
	}

	if err != nil {
		return fmt.Errorf("failed to update run status: %w", err)
	}
	return nil
}

// FinishActiveRun atomically settles a pending/running run and all of its
// unfinished steps. It returns false when another terminal transition (for
// example cancellation during service-case shutdown) won the race first.
func (s *StatusStore) FinishActiveRun(runID, terminalStatus, errorMsg string) (bool, error) {
	switch terminalStatus {
	case "completed", "partial", "failed", "cancelled":
	default:
		return false, fmt.Errorf("run terminal status must be completed, partial, failed, or cancelled")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return false, fmt.Errorf("begin active run completion: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(time.RFC3339)
	result, err := tx.Exec(
		`UPDATE agent_runs
		 SET status = ?, completed_at = ?, error_message = ?
		 WHERE run_id = ? AND status IN ('pending', 'running')`,
		terminalStatus, now, errorMsg, runID,
	)
	if err != nil {
		return false, fmt.Errorf("finish active run: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count finished runs: %w", err)
	}
	if affected == 0 {
		return false, nil
	}
	if _, err := tx.Exec(
		`UPDATE agent_steps
		 SET status = ?, completed_at = ?, error_message = ?
		 WHERE run_id = ? AND status IN ('pending', 'running')`,
		terminalStatus, now, errorMsg, runID,
	); err != nil {
		return false, fmt.Errorf("finish active run steps: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit active run completion: %w", err)
	}
	return true, nil
}

// CancelActiveRun marks a pending/running run and its unfinished steps as
// cancelled. It returns false when the run does not exist or is already
// terminal, allowing callers to distinguish a stale worker record safely.
func (s *StatusStore) CancelActiveRun(runID, message string) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, fmt.Errorf("begin active run cancellation: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(time.RFC3339)
	result, err := tx.Exec(
		`UPDATE agent_runs
		 SET status = 'cancelled', completed_at = ?, error_message = ?
		 WHERE run_id = ? AND status IN ('pending', 'running')`,
		now, message, runID,
	)
	if err != nil {
		return false, fmt.Errorf("cancel active run: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count cancelled runs: %w", err)
	}
	if affected == 0 {
		return false, nil
	}
	if _, err := tx.Exec(
		`UPDATE agent_steps
		 SET status = 'cancelled', completed_at = ?, error_message = ?
		 WHERE run_id = ? AND status IN ('pending', 'running')`,
		now, message, runID,
	); err != nil {
		return false, fmt.Errorf("cancel active run steps: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit active run cancellation: %w", err)
	}
	return true, nil
}

// CancelAllActiveRuns reconciles durable pending/running records left behind
// by a previous service process. New workers are not created until after this
// startup reconciliation completes.
func (s *StatusStore) CancelAllActiveRuns(message string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin active run reconciliation: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.Exec(
		`UPDATE agent_steps
		 SET status = 'cancelled', completed_at = ?, error_message = ?
		 WHERE status IN ('pending', 'running')
		   AND run_id IN (
		     SELECT run_id FROM agent_runs WHERE status IN ('pending', 'running')
		   )`,
		now, message,
	); err != nil {
		return 0, fmt.Errorf("reconcile active run steps: %w", err)
	}
	result, err := tx.Exec(
		`UPDATE agent_runs
		 SET status = 'cancelled', completed_at = ?, error_message = ?
		 WHERE status IN ('pending', 'running')`,
		now, message,
	)
	if err != nil {
		return 0, fmt.Errorf("reconcile active runs: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count reconciled runs: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit active run reconciliation: %w", err)
	}
	return affected, nil
}

// MarkRunAnnotationsReverted records whether an annotation rollback completed
// fully or had legacy annotations that could not be restored safely.
func (s *StatusStore) MarkRunAnnotationsReverted(runID, revertStatus string) error {
	if revertStatus != "completed" && revertStatus != "partial" {
		return fmt.Errorf("annotation revert status must be completed or partial")
	}
	result, err := s.db.Exec(
		"UPDATE agent_runs SET annotations_reverted_at = ?, annotation_revert_status = ? WHERE run_id = ?",
		time.Now().UTC().Format(time.RFC3339), revertStatus, runID,
	)
	if err != nil {
		return fmt.Errorf("failed to mark annotations reverted: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return fmt.Errorf("run not found: %s", runID)
	}
	return nil
}

// AddStep adds a step to a run
func (s *StatusStore) AddStep(runID string, stepIndex int, stepName, stepType string) error {
	result, err := s.db.Exec(
		`INSERT INTO agent_steps (run_id, step_index, step_name, step_type, status)
		 SELECT ?, ?, ?, ?, 'pending'
		 FROM agent_runs
		 WHERE run_id = ? AND status IN ('pending', 'running')`,
		runID, stepIndex, stepName, stepType, runID,
	)
	if err != nil {
		return fmt.Errorf("failed to add step: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count added steps: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("run not found or no longer active: %s", runID)
	}
	return nil
}

// UpdateStepStatus updates the status of a step
func (s *StatusStore) UpdateStepStatus(runID string, stepIndex int, status, errorMsg string) error {
	now := time.Now().Format(time.RFC3339)

	var err error
	if status == "running" {
		_, err = s.db.Exec(
			`UPDATE agent_steps
			 SET status = ?, started_at = ?
			 WHERE run_id = ? AND step_index = ? AND status IN ('pending', 'running')`,
			status, now, runID, stepIndex,
		)
	} else if status == "completed" || status == "partial" || status == "failed" || status == "cancelled" {
		_, err = s.db.Exec(
			`UPDATE agent_steps
			 SET status = ?, completed_at = ?, error_message = ?
			 WHERE run_id = ? AND step_index = ? AND status IN ('pending', 'running')`,
			status, now, errorMsg, runID, stepIndex,
		)
	} else {
		_, err = s.db.Exec(
			`UPDATE agent_steps
			 SET status = ?, error_message = ?
			 WHERE run_id = ? AND step_index = ? AND status IN ('pending', 'running')`,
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
			http_requests = ?,
			input_tokens = ?,
			output_tokens = ?,
			total_tokens = ?,
			mcp_calls = ?,
			todos_processed = ?,
			todos_skipped = ?,
			todos_failed = ?,
			steps_taken = ?,
			max_depth_reached = ?,
			updated_at = ?
		WHERE run_id = ?`,
		stats.EventsAnalyzed,
		stats.TagsApplied,
		stats.CommentsAdded,
		stats.BookmarksSet,
		stats.LLMCalls,
		stats.HTTPRequests,
		stats.InputTokens,
		stats.OutputTokens,
		stats.TotalTokens,
		stats.MCPCalls,
		stats.TodosProcessed,
		stats.TodosSkipped,
		stats.TodosFailed,
		stats.StepsTaken,
		stats.MaxDepthReached,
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
	var startedAt, completedAt, errorMsg, annotationsRevertedAt sql.NullString
	var stats AgentStats
	var limits AgentRunLimits

	err := s.db.QueryRow(
		`SELECT r.id, r.run_id, r.scenario_id, r.scenario_name, r.scenario_path,
			r.llm_provider, r.llm_model, r.status,
			r.started_at, r.completed_at, r.error_message, r.dry_run,
			r.annotations_reverted_at, r.annotation_revert_status,
			r.max_runtime_seconds, r.max_llm_calls, r.max_actions, r.max_steps, r.max_depth,
			COALESCE(s.events_analyzed, 0), COALESCE(s.tags_applied, 0),
			COALESCE(s.comments_added, 0), COALESCE(s.bookmarks_set, 0),
			COALESCE(s.llm_calls, 0), COALESCE(s.http_requests, 0),
			COALESCE(s.input_tokens, 0), COALESCE(s.output_tokens, 0),
			COALESCE(s.total_tokens, 0), COALESCE(s.mcp_calls, 0),
			COALESCE(s.todos_processed, 0), COALESCE(s.todos_skipped, 0),
			COALESCE(s.todos_failed, 0), COALESCE(s.steps_taken, 0),
			COALESCE(s.max_depth_reached, 0)
		FROM agent_runs r
		LEFT JOIN agent_stats s ON r.run_id = s.run_id
		WHERE r.run_id = ?`,
		runID,
	).Scan(
		&run.ID, &run.RunID, &run.ScenarioID, &run.ScenarioName, &run.ScenarioPath,
		&run.LLMProvider, &run.LLMModel, &run.Status,
		&startedAt, &completedAt, &errorMsg, &run.DryRun,
		&annotationsRevertedAt, &run.AnnotationRevertStatus,
		&limits.MaxRuntimeSeconds, &limits.MaxLLMCalls, &limits.MaxActions, &limits.MaxSteps, &limits.MaxDepth,
		&stats.EventsAnalyzed, &stats.TagsApplied, &stats.CommentsAdded, &stats.BookmarksSet,
		&stats.LLMCalls, &stats.HTTPRequests, &stats.InputTokens, &stats.OutputTokens, &stats.TotalTokens,
		&stats.MCPCalls, &stats.TodosProcessed, &stats.TodosSkipped, &stats.TodosFailed,
		&stats.StepsTaken, &stats.MaxDepthReached,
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
	if annotationsRevertedAt.Valid {
		revertedAt := parseTimeString(annotationsRevertedAt.String)
		run.AnnotationsRevertedAt = &revertedAt
	}
	if hasLimits(limits) {
		run.Limits = &limits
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
		query = `SELECT r.id, r.run_id, r.scenario_id, r.scenario_name, r.scenario_path,
				r.llm_provider, r.llm_model, r.status,
				r.started_at, r.completed_at, r.error_message, r.dry_run,
				r.annotations_reverted_at, r.annotation_revert_status,
				r.max_runtime_seconds, r.max_llm_calls, r.max_actions, r.max_steps, r.max_depth,
			COALESCE(s.events_analyzed, 0), COALESCE(s.tags_applied, 0),
			COALESCE(s.comments_added, 0), COALESCE(s.bookmarks_set, 0),
			COALESCE(s.llm_calls, 0), COALESCE(s.http_requests, 0),
			COALESCE(s.input_tokens, 0), COALESCE(s.output_tokens, 0),
			COALESCE(s.total_tokens, 0), COALESCE(s.mcp_calls, 0),
			COALESCE(s.todos_processed, 0), COALESCE(s.todos_skipped, 0),
			COALESCE(s.todos_failed, 0), COALESCE(s.steps_taken, 0),
			COALESCE(s.max_depth_reached, 0)
		FROM agent_runs r
		LEFT JOIN agent_stats s ON r.run_id = s.run_id
		WHERE r.status = ? ORDER BY r.started_at DESC LIMIT ?`
		args = []interface{}{statusFilter, limit}
	} else {
		query = `SELECT r.id, r.run_id, r.scenario_id, r.scenario_name, r.scenario_path,
				r.llm_provider, r.llm_model, r.status,
				r.started_at, r.completed_at, r.error_message, r.dry_run,
				r.annotations_reverted_at, r.annotation_revert_status,
				r.max_runtime_seconds, r.max_llm_calls, r.max_actions, r.max_steps, r.max_depth,
			COALESCE(s.events_analyzed, 0), COALESCE(s.tags_applied, 0),
			COALESCE(s.comments_added, 0), COALESCE(s.bookmarks_set, 0),
			COALESCE(s.llm_calls, 0), COALESCE(s.http_requests, 0),
			COALESCE(s.input_tokens, 0), COALESCE(s.output_tokens, 0),
			COALESCE(s.total_tokens, 0), COALESCE(s.mcp_calls, 0),
			COALESCE(s.todos_processed, 0), COALESCE(s.todos_skipped, 0),
			COALESCE(s.todos_failed, 0), COALESCE(s.steps_taken, 0),
			COALESCE(s.max_depth_reached, 0)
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
		var startedAt, completedAt, errorMsg, annotationsRevertedAt sql.NullString
		var stats AgentStats
		var limits AgentRunLimits

		err := rows.Scan(
			&run.ID, &run.RunID, &run.ScenarioID, &run.ScenarioName, &run.ScenarioPath,
			&run.LLMProvider, &run.LLMModel, &run.Status,
			&startedAt, &completedAt, &errorMsg, &run.DryRun,
			&annotationsRevertedAt, &run.AnnotationRevertStatus,
			&limits.MaxRuntimeSeconds, &limits.MaxLLMCalls, &limits.MaxActions, &limits.MaxSteps, &limits.MaxDepth,
			&stats.EventsAnalyzed, &stats.TagsApplied, &stats.CommentsAdded, &stats.BookmarksSet,
			&stats.LLMCalls, &stats.HTTPRequests, &stats.InputTokens, &stats.OutputTokens, &stats.TotalTokens,
			&stats.MCPCalls, &stats.TodosProcessed, &stats.TodosSkipped, &stats.TodosFailed,
			&stats.StepsTaken, &stats.MaxDepthReached,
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
		if annotationsRevertedAt.Valid {
			revertedAt := parseTimeString(annotationsRevertedAt.String)
			run.AnnotationsRevertedAt = &revertedAt
		}
		if hasLimits(limits) {
			run.Limits = &limits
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
		`SELECT id, run_id, events_analyzed, tags_applied, comments_added,
			bookmarks_set, llm_calls, http_requests, input_tokens, output_tokens,
			total_tokens, mcp_calls, todos_processed, todos_skipped, todos_failed,
			steps_taken, max_depth_reached,
			updated_at
		FROM agent_stats WHERE run_id = ?`,
		runID,
	).Scan(
		&stats.ID, &stats.RunID, &stats.EventsAnalyzed, &stats.TagsApplied,
		&stats.CommentsAdded, &stats.BookmarksSet, &stats.LLMCalls,
		&stats.HTTPRequests, &stats.InputTokens, &stats.OutputTokens, &stats.TotalTokens,
		&stats.MCPCalls,
		&stats.TodosProcessed, &stats.TodosSkipped, &stats.TodosFailed,
		&stats.StepsTaken, &stats.MaxDepthReached, &updatedAt,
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
		stats.HTTPRequests > 0 || stats.InputTokens > 0 || stats.OutputTokens > 0 ||
		stats.TotalTokens > 0 ||
		stats.MCPCalls > 0 || stats.TodosProcessed > 0 || stats.TodosSkipped > 0 ||
		stats.TodosFailed > 0 || stats.StepsTaken > 0 || stats.MaxDepthReached > 0
}

func hasLimits(limits AgentRunLimits) bool {
	return limits.MaxRuntimeSeconds > 0 || limits.MaxLLMCalls > 0 ||
		limits.MaxActions > 0 || limits.MaxSteps > 0 || limits.MaxDepth > 0
}

func traceMetadataJSON(metadata map[string]any) (any, error) {
	if len(metadata) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return nil, fmt.Errorf("marshal trace metadata: %w", err)
	}
	return string(encoded), nil
}

func insertInvestigationTrace(tx *sql.Tx, runID string, entry InvestigationTraceEntry) error {
	metadataJSON, err := traceMetadataJSON(entry.Metadata)
	if err != nil {
		return err
	}
	timestamp := entry.Timestamp
	if timestamp.IsZero() {
		timestamp = time.Now().UTC()
	}
	resultCount := any(nil)
	if entry.ResultCount != nil {
		resultCount = *entry.ResultCount
	}
	_, err = tx.Exec(`
		INSERT INTO agent_investigation_trace (
			run_id, sequence, timestamp, phase, kind, summary, details,
			event_id, todo_id, tool_name, query, result_count, decision, metadata_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id, sequence) DO UPDATE SET
			timestamp = excluded.timestamp,
			phase = excluded.phase,
			kind = excluded.kind,
			summary = excluded.summary,
			details = excluded.details,
			event_id = excluded.event_id,
			todo_id = excluded.todo_id,
			tool_name = excluded.tool_name,
			query = excluded.query,
			result_count = excluded.result_count,
			decision = excluded.decision,
			metadata_json = excluded.metadata_json`,
		runID, entry.Sequence, timestamp.UTC().Format(time.RFC3339Nano),
		entry.Phase, entry.Kind, entry.Summary, entry.Details, entry.EventID,
		entry.TodoID, entry.ToolName, entry.Query, resultCount, entry.Decision, metadataJSON,
	)
	if err != nil {
		return fmt.Errorf("persist investigation trace entry %d: %w", entry.Sequence, err)
	}
	return nil
}

// SaveInvestigationTrace persists a complete structured trace. Sequence
// numbers may be supplied by callers; zero values are assigned in slice order.
// Re-saving a sequence is idempotent and updates that entry.
func (s *StatusStore) SaveInvestigationTrace(runID string, entries []InvestigationTraceEntry) error {
	if runID == "" {
		return fmt.Errorf("run_id is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for index, entry := range entries {
		if entry.Sequence <= 0 {
			entry.Sequence = int64(index + 1)
		}
		if err := insertInvestigationTrace(tx, runID, entry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AppendInvestigationTrace appends one structured trace entry and returns its
// assigned sequence number.
func (s *StatusStore) AppendInvestigationTrace(runID string, entry InvestigationTraceEntry) (int64, error) {
	if runID == "" {
		return 0, fmt.Errorf("run_id is required")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if entry.Sequence <= 0 {
		if err := tx.QueryRow(
			"SELECT COALESCE(MAX(sequence), 0) + 1 FROM agent_investigation_trace WHERE run_id = ?",
			runID,
		).Scan(&entry.Sequence); err != nil {
			return 0, fmt.Errorf("allocate investigation trace sequence: %w", err)
		}
	}
	if err := insertInvestigationTrace(tx, runID, entry); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return entry.Sequence, nil
}

// GetInvestigationTrace returns the most recent entries in chronological
// order. It remains available after the worker has left memory.
func (s *StatusStore) GetInvestigationTrace(runID string, limit int) ([]InvestigationTraceEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 5000 {
		limit = 5000
	}
	rows, err := s.db.Query(`
		SELECT id, run_id, sequence, timestamp, phase, kind, summary, details,
		       event_id, todo_id, tool_name, query, result_count, decision, metadata_json
		FROM (
			SELECT id, run_id, sequence, timestamp, phase, kind, summary, details,
			       event_id, todo_id, tool_name, query, result_count, decision, metadata_json
			FROM agent_investigation_trace
			WHERE run_id = ?
			ORDER BY sequence DESC
			LIMIT ?
		)
		ORDER BY sequence ASC`, runID, limit)
	if err != nil {
		return nil, fmt.Errorf("get investigation trace: %w", err)
	}
	defer rows.Close()

	entries := make([]InvestigationTraceEntry, 0)
	for rows.Next() {
		var entry InvestigationTraceEntry
		var timestamp string
		var details, eventID, todoID, toolName, query, decision, metadataJSON sql.NullString
		var resultCount sql.NullInt64
		if err := rows.Scan(
			&entry.ID, &entry.RunID, &entry.Sequence, &timestamp, &entry.Phase,
			&entry.Kind, &entry.Summary, &details, &eventID, &todoID, &toolName,
			&query, &resultCount, &decision, &metadataJSON,
		); err != nil {
			return nil, fmt.Errorf("scan investigation trace: %w", err)
		}
		entry.Timestamp = parseTimeString(timestamp)
		entry.Details = details.String
		entry.EventID = eventID.String
		entry.TodoID = todoID.String
		entry.ToolName = toolName.String
		entry.Query = query.String
		entry.Decision = decision.String
		if resultCount.Valid {
			value := int(resultCount.Int64)
			entry.ResultCount = &value
		}
		if metadataJSON.Valid && metadataJSON.String != "" {
			if err := json.Unmarshal([]byte(metadataJSON.String), &entry.Metadata); err != nil {
				return nil, fmt.Errorf("parse investigation trace metadata: %w", err)
			}
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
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
