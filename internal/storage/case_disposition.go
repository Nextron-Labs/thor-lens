package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	ReservedCaseDispositionTag = "case:not-relevant"

	CaseDispositionActive    = "active"
	CaseDispositionDismissed = "dismissed"

	CaseDispositionReasonNotRelevant               = "not_relevant"
	CaseDispositionReasonFalsePositive             = "false_positive"
	CaseDispositionReasonBenignExpected            = "benign_expected"
	CaseDispositionReasonDuplicate                 = "duplicate"
	CaseDispositionReasonOutOfScope                = "out_of_scope"
	CaseDispositionReasonIncorrectAIInterpretation = "incorrect_ai_interpretation"
	CaseDispositionReasonOther                     = "other"
)

var (
	ErrInvalidCaseDispositionReason = errors.New("invalid case disposition reason")
	ErrReservedCaseDispositionTag   = errors.New("case:not-relevant is managed by the case disposition action")
	ErrHumanDispositionBlocksAgent  = errors.New("human case disposition blocks agent annotations")
)

var caseDispositionReasonLabels = map[string]string{
	CaseDispositionReasonNotRelevant:               "Not relevant",
	CaseDispositionReasonFalsePositive:             "False positive",
	CaseDispositionReasonBenignExpected:            "Benign / expected",
	CaseDispositionReasonDuplicate:                 "Duplicate",
	CaseDispositionReasonOutOfScope:                "Out of scope",
	CaseDispositionReasonIncorrectAIInterpretation: "Incorrect AI interpretation",
	CaseDispositionReasonOther:                     "Other",
}

// CaseDisposition is the current human decision controlling whether an event
// appears in the active Case View and its default exports.
type CaseDisposition struct {
	EventID              string    `json:"event_id"`
	Status               string    `json:"disposition"`
	Reason               string    `json:"reason,omitempty"`
	Note                 string    `json:"note,omitempty"`
	Category             string    `json:"category"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
	PreserveTagOnRestore bool      `json:"-"`
}

// CaseDispositionHistory records every effective dismiss or restore action.
// Rows are append-only; CaseDisposition contains the materialized current state.
type CaseDispositionHistory struct {
	ID        int64     `json:"id"`
	EventID   string    `json:"event_id"`
	Status    string    `json:"status"`
	Reason    string    `json:"reason,omitempty"`
	Note      string    `json:"note,omitempty"`
	Category  string    `json:"category"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *AnnotationsStore) migrateCaseDispositions() error {
	_, err := s.db.Exec(`
		CREATE TABLE IF NOT EXISTS case_dispositions (
			event_id TEXT PRIMARY KEY,
			status TEXT NOT NULL CHECK(status IN ('active', 'dismissed')),
			reason TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT 'human' CHECK(category = 'human'),
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			preserve_tag_on_restore BOOLEAN NOT NULL DEFAULT 0
		);
		CREATE INDEX IF NOT EXISTS idx_case_dispositions_status
			ON case_dispositions(status, event_id);

		CREATE TABLE IF NOT EXISTS case_disposition_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT NOT NULL,
			status TEXT NOT NULL CHECK(status IN ('active', 'dismissed')),
			reason TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT 'human' CHECK(category = 'human'),
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_case_disposition_history_event
			ON case_disposition_history(event_id, id);
	`)
	if err != nil {
		return err
	}
	// Upgrade databases that already received the first disposition schema.
	// Existing rows did not distinguish a legacy analyst tag from the mirror
	// tag, so they safely default to removing the mirror on restore.
	_, _ = s.db.Exec("ALTER TABLE case_dispositions ADD COLUMN preserve_tag_on_restore BOOLEAN NOT NULL DEFAULT 0")
	return nil
}

func isReservedCaseDispositionTag(tag string) bool {
	return strings.EqualFold(strings.TrimSpace(tag), ReservedCaseDispositionTag)
}

func normalizeCaseDispositionReason(reason string) (string, string, error) {
	reason = strings.ToLower(strings.TrimSpace(reason))
	label, ok := caseDispositionReasonLabels[reason]
	if !ok {
		return "", "", fmt.Errorf(
			"%w: must be one of not_relevant, incorrect_ai_interpretation, false_positive, benign_expected, duplicate, out_of_scope, other",
			ErrInvalidCaseDispositionReason,
		)
	}
	return reason, label, nil
}

func scanCaseDisposition(scanner interface{ Scan(...any) error }) (*CaseDisposition, error) {
	var disposition CaseDisposition
	var createdAt, updatedAt string
	if err := scanner.Scan(
		&disposition.EventID,
		&disposition.Status,
		&disposition.Reason,
		&disposition.Note,
		&disposition.Category,
		&createdAt,
		&updatedAt,
		&disposition.PreserveTagOnRestore,
	); err != nil {
		return nil, err
	}
	parsed, err := parseSQLiteTimestamp(createdAt)
	if err != nil {
		return nil, fmt.Errorf("parse case disposition timestamp: %w", err)
	}
	disposition.CreatedAt = parsed
	parsed, err = parseSQLiteTimestamp(updatedAt)
	if err != nil {
		return nil, fmt.Errorf("parse case disposition timestamp: %w", err)
	}
	disposition.UpdatedAt = parsed
	return &disposition, nil
}

// DismissCaseEvent atomically records the human decision, mirrors its reserved
// tag, and appends a human-readable audit comment. Repeating an identical
// decision is idempotent.
func (s *AnnotationsStore) DismissCaseEvent(eventID, reason, note string) (*CaseDisposition, error) {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return nil, fmt.Errorf("event ID is required")
	}
	normalizedReason, reasonLabel, err := normalizeCaseDispositionReason(reason)
	if err != nil {
		return nil, err
	}
	note = strings.TrimSpace(note)
	if len(note) > 2_000 {
		return nil, fmt.Errorf("case disposition note must not exceed 2000 characters")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	current, err := getCaseDispositionTx(tx, eventID)
	if err != nil {
		return nil, err
	}
	if current != nil && current.Status == CaseDispositionDismissed && current.Reason == normalizedReason && current.Note == note {
		return current, nil
	}
	preserveTagOnRestore := current != nil && current.PreserveTagOnRestore
	if current == nil || current.Status != CaseDispositionDismissed {
		if err := tx.QueryRow(`
			SELECT EXISTS(
				SELECT 1 FROM tags
				WHERE event_id = ? AND tag = ? COLLATE NOCASE AND category = ?
			)`, eventID, ReservedCaseDispositionTag, AnnotationCategoryHuman,
		).Scan(&preserveTagOnRestore); err != nil {
			return nil, err
		}
	}

	if _, err := tx.Exec(`
		INSERT INTO case_dispositions (
			event_id, status, reason, note, category, updated_at, preserve_tag_on_restore
		)
		VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP, ?)
		ON CONFLICT(event_id) DO UPDATE SET
			status = excluded.status,
			reason = excluded.reason,
			note = excluded.note,
			category = excluded.category,
			preserve_tag_on_restore = excluded.preserve_tag_on_restore,
			updated_at = CURRENT_TIMESTAMP`,
		eventID, CaseDispositionDismissed, normalizedReason, note, AnnotationCategoryHuman, preserveTagOnRestore,
	); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`
		INSERT INTO case_disposition_history (event_id, status, reason, note, category)
		VALUES (?, ?, ?, ?, ?)`,
		eventID, CaseDispositionDismissed, normalizedReason, note, AnnotationCategoryHuman,
	); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`
		INSERT INTO tags (event_id, tag, category)
		SELECT ?, ?, ?
		WHERE NOT EXISTS (
			SELECT 1 FROM tags
			WHERE event_id = ? AND tag = ? COLLATE NOCASE AND category = ?
		)
		ON CONFLICT(event_id, tag, category) DO NOTHING`,
		eventID, ReservedCaseDispositionTag, AnnotationCategoryHuman,
		eventID, ReservedCaseDispositionTag, AnnotationCategoryHuman,
	); err != nil {
		return nil, err
	}
	comment := fmt.Sprintf("Human decision: Marked as %q for this case.", reasonLabel)
	if note != "" {
		comment += " Note: " + note
	}
	if _, err := tx.Exec(
		"INSERT INTO comments (event_id, comment, category) VALUES (?, ?, ?)",
		eventID, comment, AnnotationCategoryHuman,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetCaseDisposition(eventID)
}

// RestoreCaseEvent atomically reactivates a dismissed event, removes the
// reserved mirror tag, and appends a human audit comment. It never removes the
// prior AI or human annotations that explain why the event entered the case.
func (s *AnnotationsStore) RestoreCaseEvent(eventID string) (*CaseDisposition, error) {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return nil, fmt.Errorf("event ID is required")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	current, err := getCaseDispositionTx(tx, eventID)
	if err != nil {
		return nil, err
	}
	if current == nil || current.Status == CaseDispositionActive {
		if current != nil {
			return current, nil
		}
		return &CaseDisposition{
			EventID:  eventID,
			Status:   CaseDispositionActive,
			Category: AnnotationCategoryHuman,
		}, nil
	}

	if _, err := tx.Exec(`
		UPDATE case_dispositions
		SET status = ?, reason = '', note = '', category = ?,
			preserve_tag_on_restore = 0, updated_at = CURRENT_TIMESTAMP
		WHERE event_id = ?`,
		CaseDispositionActive, AnnotationCategoryHuman, eventID,
	); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`
		INSERT INTO case_disposition_history (event_id, status, reason, note, category)
		VALUES (?, ?, '', '', ?)`,
		eventID, CaseDispositionActive, AnnotationCategoryHuman,
	); err != nil {
		return nil, err
	}
	if !current.PreserveTagOnRestore {
		if _, err := tx.Exec(
			"DELETE FROM tags WHERE event_id = ? AND tag = ? COLLATE NOCASE AND category = ?",
			eventID, ReservedCaseDispositionTag, AnnotationCategoryHuman,
		); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(
		"INSERT INTO comments (event_id, comment, category) VALUES (?, ?, ?)",
		eventID, "Human decision: Restored to this case.", AnnotationCategoryHuman,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetCaseDisposition(eventID)
}

func getCaseDispositionTx(tx *sql.Tx, eventID string) (*CaseDisposition, error) {
	disposition, err := scanCaseDisposition(tx.QueryRow(`
		SELECT event_id, status, reason, note, category, created_at, updated_at, preserve_tag_on_restore
		FROM case_dispositions WHERE event_id = ?`, eventID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return disposition, err
}

// ensureAgentMutationAllowedTx is called from the same write transaction as
// an agent annotation. Because annotation databases use immediate write
// transactions, a concurrent human dismissal cannot slip between this check
// and the mutation.
func ensureAgentMutationAllowedTx(tx *sql.Tx, eventID string) error {
	disposition, err := getCaseDispositionTx(tx, eventID)
	if err != nil {
		return err
	}
	if disposition != nil && disposition.Status == CaseDispositionDismissed {
		return fmt.Errorf(
			"%w: event %s is dismissed as %s",
			ErrHumanDispositionBlocksAgent,
			eventID,
			disposition.Reason,
		)
	}
	return nil
}

// GetCaseDisposition returns the materialized current decision or nil when no
// human disposition has ever been recorded for the event.
func (s *AnnotationsStore) GetCaseDisposition(eventID string) (*CaseDisposition, error) {
	disposition, err := scanCaseDisposition(s.db.QueryRow(`
		SELECT event_id, status, reason, note, category, created_at, updated_at, preserve_tag_on_restore
		FROM case_dispositions WHERE event_id = ?`, eventID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return disposition, err
}

// GetCaseDispositionsBatch returns current decisions for the requested events.
func (s *AnnotationsStore) GetCaseDispositionsBatch(eventIDs []string) (map[string]*CaseDisposition, error) {
	result := make(map[string]*CaseDisposition)
	unique := make([]string, 0, len(eventIDs))
	seen := make(map[string]struct{}, len(eventIDs))
	for _, eventID := range eventIDs {
		eventID = strings.TrimSpace(eventID)
		if eventID == "" {
			continue
		}
		if _, exists := seen[eventID]; exists {
			continue
		}
		seen[eventID] = struct{}{}
		unique = append(unique, eventID)
	}
	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, len(chunk))
		for i := range chunk {
			args[i] = chunk[i]
		}
		rows, err := s.db.Query(`
			SELECT event_id, status, reason, note, category, created_at, updated_at, preserve_tag_on_restore
			FROM case_dispositions WHERE event_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			disposition, err := scanCaseDisposition(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			result[disposition.EventID] = disposition
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// GetDismissedCaseDispositions returns one consistent snapshot of every event
// currently excluded from the active Case View. Callers can use the same map
// for membership decisions and response metadata.
func (s *AnnotationsStore) GetDismissedCaseDispositions() (map[string]*CaseDisposition, error) {
	rows, err := s.db.Query(`
		SELECT event_id, status, reason, note, category, created_at, updated_at, preserve_tag_on_restore
		FROM case_dispositions WHERE status = ? ORDER BY event_id`,
		CaseDispositionDismissed,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	dispositions := make(map[string]*CaseDisposition)
	for rows.Next() {
		disposition, err := scanCaseDisposition(rows)
		if err != nil {
			return nil, err
		}
		dispositions[disposition.EventID] = disposition
	}
	return dispositions, rows.Err()
}

// GetCaseDispositionHistory returns the immutable decision log for an event.
func (s *AnnotationsStore) GetCaseDispositionHistory(eventID string) ([]CaseDispositionHistory, error) {
	rows, err := s.db.Query(`
		SELECT id, event_id, status, reason, note, category, created_at
		FROM case_disposition_history WHERE event_id = ? ORDER BY id`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []CaseDispositionHistory
	for rows.Next() {
		var entry CaseDispositionHistory
		var createdAt string
		if err := rows.Scan(
			&entry.ID, &entry.EventID, &entry.Status, &entry.Reason,
			&entry.Note, &entry.Category, &createdAt,
		); err != nil {
			return nil, err
		}
		entry.CreatedAt, err = parseSQLiteTimestamp(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse case disposition history timestamp: %w", err)
		}
		history = append(history, entry)
	}
	return history, rows.Err()
}
