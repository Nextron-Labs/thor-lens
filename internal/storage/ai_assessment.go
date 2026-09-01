package storage

import (
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

const (
	AIAssessmentVerdictMalicious  = "malicious"
	AIAssessmentVerdictSuspicious = "suspicious"
	AIAssessmentVerdictBenign     = "benign"
	AIAssessmentVerdictUnknown    = "unknown"

	AIAssessmentSchemaVersion = 1
)

const aiAssessmentTimestampLayout = "2006-01-02T15:04:05.000000000Z07:00"

// AIAssessment is an agent's structured conclusion about one event. A run can
// revise its own row idempotently, while a new run always creates a new history
// row. EvidenceEventIDs retain the concrete events supporting the conclusion.
type AIAssessment struct {
	ID               int64      `json:"id"`
	EventID          string     `json:"event_id"`
	RunID            string     `json:"run_id"`
	ScenarioID       string     `json:"scenario_id"`
	ScenarioVersion  string     `json:"scenario_version,omitempty"`
	Verdict          string     `json:"verdict"`
	Confidence       float64    `json:"confidence"`
	Summary          string     `json:"summary"`
	EvidenceEventIDs []string   `json:"evidence_event_ids,omitempty"`
	Provider         string     `json:"provider,omitempty"`
	Model            string     `json:"model,omitempty"`
	WorkerVersion    string     `json:"worker_version,omitempty"`
	SchemaVersion    int        `json:"schema_version"`
	DryRun           bool       `json:"dry_run,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"assessed_at"`
	RevertedAt       *time.Time `json:"reverted_at,omitempty"`
}

// AIAssessmentWriteOutcome describes whether a persisted assessment changes
// the analyst-facing decision state for an event. Rewording a summary or a
// second worker reaching the same verdict is corroboration, not a new
// narrative. The confidence boundary intentionally matches the Case view's
// review/action threshold.
type AIAssessmentWriteOutcome struct {
	Recorded           bool
	SameRunRevision    bool
	FirstAssessment    bool
	MaterialChange     bool
	PreviousVerdict    string
	PreviousConfidence float64
}

type effectiveAssessmentState struct {
	RunID      string
	ScenarioID string
	Verdict    string
	Confidence float64
}

func aiAssessmentDecisionKey(verdict string, confidence float64) string {
	confidenceClass := "review"
	if confidence >= 0.7 {
		confidenceClass = "decisive"
	}
	return verdict + ":" + confidenceClass
}

func (s *AnnotationsStore) migrateAIAssessments() error {
	_, err := s.db.Exec(`
		CREATE TABLE IF NOT EXISTS ai_assessments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT NOT NULL,
			run_id TEXT NOT NULL,
			scenario_id TEXT NOT NULL,
			scenario_version TEXT NOT NULL DEFAULT '',
			verdict TEXT NOT NULL CHECK(verdict IN ('malicious', 'suspicious', 'benign', 'unknown')),
			confidence REAL NOT NULL CHECK(confidence >= 0.0 AND confidence <= 1.0),
			summary TEXT NOT NULL CHECK(TRIM(summary) <> ''),
			provider TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			worker_version TEXT NOT NULL DEFAULT '',
			schema_version INTEGER NOT NULL,
			dry_run BOOLEAN NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			reverted_at TEXT,
			UNIQUE(event_id, run_id)
		);
		CREATE INDEX IF NOT EXISTS idx_ai_assessments_effective
			ON ai_assessments(event_id, scenario_id, dry_run, reverted_at, updated_at, id);
		CREATE INDEX IF NOT EXISTS idx_ai_assessments_run
			ON ai_assessments(run_id, reverted_at, id);

		CREATE TABLE IF NOT EXISTS ai_assessment_evidence (
			assessment_id INTEGER NOT NULL,
			event_id TEXT NOT NULL,
			position INTEGER NOT NULL,
			PRIMARY KEY (assessment_id, event_id),
			FOREIGN KEY (assessment_id) REFERENCES ai_assessments(id) ON DELETE CASCADE
		);
		CREATE INDEX IF NOT EXISTS idx_ai_assessment_evidence_event
			ON ai_assessment_evidence(event_id, assessment_id);
	`)
	return err
}

func normalizeAIAssessment(assessment AIAssessment) (AIAssessment, error) {
	assessment.EventID = strings.TrimSpace(assessment.EventID)
	assessment.RunID = strings.TrimSpace(assessment.RunID)
	assessment.ScenarioID = strings.TrimSpace(assessment.ScenarioID)
	assessment.ScenarioVersion = strings.TrimSpace(assessment.ScenarioVersion)
	assessment.Verdict = strings.TrimSpace(assessment.Verdict)
	assessment.Summary = strings.TrimSpace(assessment.Summary)
	assessment.Provider = strings.TrimSpace(assessment.Provider)
	assessment.Model = strings.TrimSpace(assessment.Model)
	assessment.WorkerVersion = strings.TrimSpace(assessment.WorkerVersion)

	if assessment.EventID == "" {
		return AIAssessment{}, fmt.Errorf("AI assessment event_id is required")
	}
	if assessment.RunID == "" {
		return AIAssessment{}, fmt.Errorf("AI assessment run_id is required")
	}
	if assessment.ScenarioID == "" {
		return AIAssessment{}, fmt.Errorf("AI assessment scenario_id is required")
	}
	switch assessment.Verdict {
	case AIAssessmentVerdictMalicious,
		AIAssessmentVerdictSuspicious,
		AIAssessmentVerdictBenign,
		AIAssessmentVerdictUnknown:
	default:
		return AIAssessment{}, fmt.Errorf(
			"AI assessment verdict must be malicious, suspicious, benign, or unknown",
		)
	}
	if math.IsNaN(assessment.Confidence) || math.IsInf(assessment.Confidence, 0) ||
		assessment.Confidence < 0 || assessment.Confidence > 1 {
		return AIAssessment{}, fmt.Errorf("AI assessment confidence must be finite and between 0 and 1")
	}
	if assessment.Summary == "" {
		return AIAssessment{}, fmt.Errorf("AI assessment summary is required")
	}
	if assessment.SchemaVersion == 0 {
		assessment.SchemaVersion = AIAssessmentSchemaVersion
	}
	if assessment.SchemaVersion < 1 {
		return AIAssessment{}, fmt.Errorf("AI assessment schema_version must be positive")
	}

	evidenceEventIDs := make([]string, 0, len(assessment.EvidenceEventIDs))
	seen := make(map[string]struct{}, len(assessment.EvidenceEventIDs))
	for _, eventID := range assessment.EvidenceEventIDs {
		eventID = strings.TrimSpace(eventID)
		if eventID == "" {
			return AIAssessment{}, fmt.Errorf("AI assessment evidence_event_ids must not contain empty values")
		}
		if _, duplicate := seen[eventID]; duplicate {
			continue
		}
		seen[eventID] = struct{}{}
		evidenceEventIDs = append(evidenceEventIDs, eventID)
	}
	assessment.EvidenceEventIDs = evidenceEventIDs
	return assessment, nil
}

// UpsertAIAssessment persists one structured conclusion. Callers that need to
// decide whether a new analyst-facing narrative is warranted should use
// UpsertAIAssessmentWithOutcome.
func (s *AnnotationsStore) UpsertAIAssessment(assessment AIAssessment) (*AIAssessment, error) {
	stored, _, err := s.UpsertAIAssessmentWithOutcome(assessment)
	return stored, err
}

// UpsertAIAssessmentWithOutcome persists one structured conclusion and
// transactionally compares it with the pre-write effective assessments for
// the event. Repeated writes for the same event and run update that row and its
// evidence atomically. A human dismissal blocks the write just like every
// other agent-authored mutation.
func (s *AnnotationsStore) UpsertAIAssessmentWithOutcome(
	assessment AIAssessment,
) (*AIAssessment, AIAssessmentWriteOutcome, error) {
	normalized, err := normalizeAIAssessment(assessment)
	if err != nil {
		return nil, AIAssessmentWriteOutcome{}, err
	}
	assessedAt := normalized.UpdatedAt
	if assessedAt.IsZero() {
		assessedAt = time.Now().UTC()
	} else {
		assessedAt = assessedAt.UTC()
	}
	timestamp := assessedAt.Format(aiAssessmentTimestampLayout)

	tx, err := s.db.Begin()
	if err != nil {
		return nil, AIAssessmentWriteOutcome{}, err
	}
	defer tx.Rollback()
	if err := ensureAgentMutationAllowedTx(tx, normalized.EventID); err != nil {
		return nil, AIAssessmentWriteOutcome{}, err
	}

	previousStates, err := effectiveAIAssessmentStatesTx(tx, normalized.EventID)
	if err != nil {
		return nil, AIAssessmentWriteOutcome{}, fmt.Errorf("load prior effective AI assessments: %w", err)
	}
	outcome := classifyAIAssessmentWrite(previousStates, normalized)
	if normalized.DryRun {
		outcome.MaterialChange = false
	}

	writeResult, err := tx.Exec(`
		INSERT INTO ai_assessments (
			event_id, run_id, scenario_id, scenario_version, verdict, confidence,
			summary, provider, model, worker_version, schema_version, dry_run,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(event_id, run_id) DO UPDATE SET
			scenario_id = excluded.scenario_id,
			scenario_version = excluded.scenario_version,
			verdict = excluded.verdict,
			confidence = excluded.confidence,
			summary = excluded.summary,
			provider = excluded.provider,
			model = excluded.model,
			worker_version = excluded.worker_version,
			schema_version = excluded.schema_version,
			dry_run = excluded.dry_run,
			updated_at = excluded.updated_at
		WHERE excluded.updated_at >= ai_assessments.updated_at`,
		normalized.EventID,
		normalized.RunID,
		normalized.ScenarioID,
		normalized.ScenarioVersion,
		normalized.Verdict,
		normalized.Confidence,
		normalized.Summary,
		normalized.Provider,
		normalized.Model,
		normalized.WorkerVersion,
		normalized.SchemaVersion,
		normalized.DryRun,
		timestamp,
		timestamp,
	)
	if err != nil {
		return nil, AIAssessmentWriteOutcome{}, fmt.Errorf("upsert AI assessment: %w", err)
	}
	rowsAffected, err := writeResult.RowsAffected()
	if err != nil {
		return nil, AIAssessmentWriteOutcome{}, fmt.Errorf("inspect AI assessment upsert: %w", err)
	}

	stored, err := scanAIAssessment(tx.QueryRow(`
		SELECT id, event_id, run_id, scenario_id, scenario_version, verdict,
		       confidence, summary, provider, model, worker_version, schema_version,
		       dry_run, created_at, updated_at, reverted_at
		FROM ai_assessments WHERE event_id = ? AND run_id = ?`,
		normalized.EventID, normalized.RunID,
	))
	if err != nil {
		return nil, AIAssessmentWriteOutcome{}, fmt.Errorf("load upserted AI assessment: %w", err)
	}
	if rowsAffected > 0 {
		outcome.Recorded = true
		if _, err := tx.Exec(
			"DELETE FROM ai_assessment_evidence WHERE assessment_id = ?",
			stored.ID,
		); err != nil {
			return nil, AIAssessmentWriteOutcome{}, fmt.Errorf("replace AI assessment evidence: %w", err)
		}
		for position, eventID := range normalized.EvidenceEventIDs {
			if _, err := tx.Exec(`
				INSERT INTO ai_assessment_evidence (assessment_id, event_id, position)
				VALUES (?, ?, ?)`, stored.ID, eventID, position,
			); err != nil {
				return nil, AIAssessmentWriteOutcome{}, fmt.Errorf("record AI assessment evidence: %w", err)
			}
		}
		stored.EvidenceEventIDs = normalized.EvidenceEventIDs
	} else {
		// A delayed retry must not replace a newer conclusion or its evidence.
		outcome.MaterialChange = false
		if err := loadAIAssessmentEvidenceTx(tx, stored); err != nil {
			return nil, AIAssessmentWriteOutcome{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, AIAssessmentWriteOutcome{}, err
	}
	return stored, outcome, nil
}

func loadAIAssessmentEvidenceTx(tx *sql.Tx, assessment *AIAssessment) error {
	assessment.EvidenceEventIDs = nil
	rows, err := tx.Query(`
		SELECT event_id
		FROM ai_assessment_evidence
		WHERE assessment_id = ?
		ORDER BY position`, assessment.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			return err
		}
		assessment.EvidenceEventIDs = append(assessment.EvidenceEventIDs, eventID)
	}
	return rows.Err()
}

func effectiveAIAssessmentStatesTx(tx *sql.Tx, eventID string) ([]effectiveAssessmentState, error) {
	rows, err := tx.Query(`
		SELECT a.run_id, a.scenario_id, a.verdict, a.confidence
		FROM ai_assessments a
		WHERE a.event_id = ?
		  AND a.reverted_at IS NULL
		  AND a.dry_run = 0
		  AND a.id = (
			SELECT latest.id
			FROM ai_assessments latest
			WHERE latest.event_id = a.event_id
			  AND latest.scenario_id = a.scenario_id
			  AND latest.reverted_at IS NULL
			  AND latest.dry_run = 0
			ORDER BY latest.updated_at DESC, latest.id DESC
			LIMIT 1
		  )
		ORDER BY a.scenario_id`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := make([]effectiveAssessmentState, 0)
	for rows.Next() {
		var state effectiveAssessmentState
		if err := rows.Scan(&state.RunID, &state.ScenarioID, &state.Verdict, &state.Confidence); err != nil {
			return nil, err
		}
		states = append(states, state)
	}
	return states, rows.Err()
}

func classifyAIAssessmentWrite(
	previous []effectiveAssessmentState,
	next AIAssessment,
) AIAssessmentWriteOutcome {
	outcome := AIAssessmentWriteOutcome{FirstAssessment: len(previous) == 0}
	nextKey := aiAssessmentDecisionKey(next.Verdict, next.Confidence)
	decisionAlreadyRepresented := false
	for _, state := range previous {
		if aiAssessmentDecisionKey(state.Verdict, state.Confidence) == nextKey {
			decisionAlreadyRepresented = true
		}
		if state.ScenarioID != next.ScenarioID {
			continue
		}
		outcome.SameRunRevision = state.RunID == next.RunID
		outcome.PreviousVerdict = state.Verdict
		outcome.PreviousConfidence = state.Confidence
		outcome.MaterialChange = aiAssessmentDecisionKey(state.Verdict, state.Confidence) != nextKey
		return outcome
	}
	// A second scenario agreeing with an existing decision is corroboration.
	// A previously unseen decision is a genuine new conclusion or conflict.
	outcome.MaterialChange = !decisionAlreadyRepresented
	return outcome
}

func scanAIAssessment(scanner interface{ Scan(...any) error }) (*AIAssessment, error) {
	var assessment AIAssessment
	var createdAt, updatedAt string
	var revertedAt sql.NullString
	if err := scanner.Scan(
		&assessment.ID,
		&assessment.EventID,
		&assessment.RunID,
		&assessment.ScenarioID,
		&assessment.ScenarioVersion,
		&assessment.Verdict,
		&assessment.Confidence,
		&assessment.Summary,
		&assessment.Provider,
		&assessment.Model,
		&assessment.WorkerVersion,
		&assessment.SchemaVersion,
		&assessment.DryRun,
		&createdAt,
		&updatedAt,
		&revertedAt,
	); err != nil {
		return nil, err
	}
	parsed, err := parseSQLiteTimestamp(createdAt)
	if err != nil {
		return nil, fmt.Errorf("parse AI assessment created_at: %w", err)
	}
	assessment.CreatedAt = parsed
	parsed, err = parseSQLiteTimestamp(updatedAt)
	if err != nil {
		return nil, fmt.Errorf("parse AI assessment assessed_at: %w", err)
	}
	assessment.UpdatedAt = parsed
	if revertedAt.Valid {
		parsed, err = parseSQLiteTimestamp(revertedAt.String)
		if err != nil {
			return nil, fmt.Errorf("parse AI assessment reverted_at: %w", err)
		}
		assessment.RevertedAt = &parsed
	}
	return &assessment, nil
}

// GetEffectiveAIAssessmentsBatch returns the newest active, non-dry-run
// assessment for each requested event and scenario. A single event can have an
// effective conclusion from more than one scenario.
func (s *AnnotationsStore) GetEffectiveAIAssessmentsBatch(eventIDs []string) (map[string][]AIAssessment, error) {
	result := make(map[string][]AIAssessment)
	unique := make([]string, 0, len(eventIDs))
	seen := make(map[string]struct{}, len(eventIDs))
	for _, eventID := range eventIDs {
		eventID = strings.TrimSpace(eventID)
		if eventID == "" {
			continue
		}
		if _, duplicate := seen[eventID]; duplicate {
			continue
		}
		seen[eventID] = struct{}{}
		unique = append(unique, eventID)
	}
	if len(unique) == 0 {
		return result, nil
	}

	assessments := make([]*AIAssessment, 0)
	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for index := range chunk {
			args[index] = chunk[index]
		}
		rows, err := s.db.Query(`
			SELECT a.id, a.event_id, a.run_id, a.scenario_id, a.scenario_version,
			       a.verdict, a.confidence, a.summary, a.provider, a.model,
			       a.worker_version, a.schema_version, a.dry_run,
			       a.created_at, a.updated_at, a.reverted_at
			FROM ai_assessments a
			WHERE a.event_id IN (`+placeholders+`)
			  AND a.reverted_at IS NULL
			  AND a.dry_run = 0
			  AND a.id = (
				SELECT latest.id
				FROM ai_assessments latest
				WHERE latest.event_id = a.event_id
				  AND latest.scenario_id = a.scenario_id
				  AND latest.reverted_at IS NULL
				  AND latest.dry_run = 0
				ORDER BY latest.updated_at DESC, latest.id DESC
				LIMIT 1
			  )
			ORDER BY a.event_id, a.scenario_id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			assessment, err := scanAIAssessment(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			assessments = append(assessments, assessment)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	if err := s.loadAIAssessmentEvidence(assessments); err != nil {
		return nil, err
	}
	for _, assessment := range assessments {
		result[assessment.EventID] = append(result[assessment.EventID], *assessment)
	}
	for eventID := range result {
		sort.Slice(result[eventID], func(i, j int) bool {
			return result[eventID][i].ScenarioID < result[eventID][j].ScenarioID
		})
	}
	return result, nil
}

func (s *AnnotationsStore) loadAIAssessmentEvidence(assessments []*AIAssessment) error {
	byID := make(map[int64]*AIAssessment, len(assessments))
	ids := make([]int64, 0, len(assessments))
	for _, assessment := range assessments {
		if assessment == nil {
			continue
		}
		assessment.EvidenceEventIDs = nil
		byID[assessment.ID] = assessment
		ids = append(ids, assessment.ID)
	}
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		end := min(start+chunkSize, len(ids))
		chunk := ids[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for index := range chunk {
			args[index] = chunk[index]
		}
		rows, err := s.db.Query(`
			SELECT assessment_id, event_id
			FROM ai_assessment_evidence
			WHERE assessment_id IN (`+placeholders+`)
			ORDER BY assessment_id, position`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var assessmentID int64
			var eventID string
			if err := rows.Scan(&assessmentID, &eventID); err != nil {
				rows.Close()
				return err
			}
			if assessment := byID[assessmentID]; assessment != nil {
				assessment.EvidenceEventIDs = append(assessment.EvidenceEventIDs, eventID)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	return nil
}

// GetAIAssessedEventIDs returns event IDs with at least one active,
// non-dry-run assessment.
func (s *AnnotationsStore) GetAIAssessedEventIDs() ([]string, error) {
	rows, err := s.db.Query(`
		SELECT DISTINCT event_id
		FROM ai_assessments
		WHERE reverted_at IS NULL AND dry_run = 0
		ORDER BY event_id`)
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
	return result, rows.Err()
}
