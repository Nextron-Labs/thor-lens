package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ReservedCaseDispositionTag = "case:not-relevant"

	CaseDispositionActive    = "active"
	CaseDispositionDismissed = "dismissed"
	// CaseDispositionConfirmed is an analyst's verdict that the event is
	// malicious or suspicious; its reason is the verdict.
	CaseDispositionConfirmed = "confirmed"

	CaseConfirmationMalicious  = "malicious"
	CaseConfirmationSuspicious = "suspicious"

	CaseDispositionReasonNotRelevant               = "not_relevant"
	CaseDispositionReasonFalsePositive             = "false_positive"
	CaseDispositionReasonBenignExpected            = "benign_expected"
	CaseDispositionReasonDuplicate                 = "duplicate"
	CaseDispositionReasonOutOfScope                = "out_of_scope"
	CaseDispositionReasonIncorrectAIInterpretation = "incorrect_ai_interpretation"
	CaseDispositionReasonOther                     = "other"

	// caseDecisionCommentPrefix starts the human comment that records each
	// decision. The Case lanes do not count such a comment as an analyst
	// annotation: the decision itself places the event.
	caseDecisionCommentPrefix = "Human decision: "

	// maxCaseDispositionNoteCharacters limits a dismissal note, counted in
	// characters (Unicode code points) after trimming blanks. The Case View's
	// note field allows as many UTF-16 code units, which are never fewer.
	maxCaseDispositionNoteCharacters = 2_000
)

var (
	ErrInvalidCaseDispositionReason = errors.New("invalid case disposition reason")
	ErrInvalidCaseDispositionNote   = fmt.Errorf("case disposition note must not exceed %d characters", maxCaseDispositionNoteCharacters)
	ErrReservedCaseDispositionTag   = errors.New("case:not-relevant is managed by the case disposition action")
	ErrHumanDispositionBlocksAgent  = errors.New("human case disposition blocks agent annotations")
)

var caseConfirmationLabels = map[string]string{
	CaseConfirmationMalicious:  "malicious",
	CaseConfirmationSuspicious: "suspicious",
}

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

// Label names a current decision the way the Case view does, for example
// "Confirmed malicious" or "Dismissed · False positive", and is empty when
// there is none.
func (disposition *CaseDisposition) Label() string {
	if disposition == nil {
		return ""
	}
	switch disposition.Status {
	case CaseDispositionConfirmed:
		return "Confirmed " + caseConfirmationLabels[disposition.Reason]
	case CaseDispositionDismissed:
		return "Dismissed · " + caseDispositionReasonLabels[disposition.Reason]
	}
	return ""
}

// CaseDispositionHistory records every effective confirm, dismiss or restore
// action.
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

// migrateCaseDispositions is the case disposition part of schema migration 1
// (migrateUnversionedAnnotations); like it, it is never edited.
func migrateCaseDispositions(tx *sql.Tx) error {
	_, err := tx.Exec(`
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
		return fmt.Errorf("create case disposition tables: %w", err)
	}
	// Upgrade databases that already received the first disposition schema.
	// Existing rows did not distinguish a legacy analyst tag from the mirror
	// tag, so they safely default to removing the mirror on restore.
	return addColumnIfMissing(tx, "case_dispositions", "preserve_tag_on_restore", "BOOLEAN NOT NULL DEFAULT 0")
}

// migrateCaseVerdicts is migration 2: it adds the confirmed status. SQLite
// cannot change a CHECK constraint in place, so both disposition tables are
// rebuilt with their rows, history IDs included.
func migrateCaseVerdicts(tx *sql.Tx) error {
	const statusCheck = `CHECK(status IN ('active', 'dismissed', 'confirmed'))`
	for _, statement := range []string{
		"ALTER TABLE case_dispositions RENAME TO case_dispositions_v1",
		"ALTER TABLE case_disposition_history RENAME TO case_disposition_history_v1",
		`CREATE TABLE case_dispositions (
			event_id TEXT PRIMARY KEY,
			status TEXT NOT NULL ` + statusCheck + `,
			reason TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT 'human' CHECK(category = 'human'),
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			preserve_tag_on_restore BOOLEAN NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE case_disposition_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT NOT NULL,
			status TEXT NOT NULL ` + statusCheck + `,
			reason TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT 'human' CHECK(category = 'human'),
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`INSERT INTO case_dispositions (
			event_id, status, reason, note, category, created_at, updated_at, preserve_tag_on_restore
		)
		SELECT event_id, status, reason, note, category, created_at, updated_at, preserve_tag_on_restore
		FROM case_dispositions_v1`,
		`INSERT INTO case_disposition_history (id, event_id, status, reason, note, category, created_at)
		SELECT id, event_id, status, reason, note, category, created_at
		FROM case_disposition_history_v1`,
		// Dropping the old tables drops their indexes, whose names the new
		// tables reuse.
		"DROP TABLE case_dispositions_v1",
		"DROP TABLE case_disposition_history_v1",
		"CREATE INDEX idx_case_dispositions_status ON case_dispositions(status, event_id)",
		"CREATE INDEX idx_case_disposition_history_event ON case_disposition_history(event_id, id)",
	} {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("add the confirmed case disposition: %w", err)
		}
	}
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
// tag, and appends a human-readable audit comment. It replaces a confirmation.
// Repeating an identical decision is idempotent.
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
	if utf8.RuneCountInString(note) > maxCaseDispositionNoteCharacters {
		return nil, ErrInvalidCaseDispositionNote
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
	comment := fmt.Sprintf("Marked as %q for this case.", reasonLabel)
	if err := recordCaseDecisionTx(
		tx, eventID, CaseDispositionDismissed, normalizedReason, note, preserveTagOnRestore, comment,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetCaseDisposition(eventID)
}

// ConfirmCaseEvent atomically records an analyst's verdict that the event is
// malicious or suspicious and appends a human-readable audit comment. It
// replaces a dismissal and removes its mirror tag as RestoreCaseEvent does.
// Repeating an identical decision is idempotent.
func (s *AnnotationsStore) ConfirmCaseEvent(eventID, verdict, note string) (*CaseDisposition, error) {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return nil, fmt.Errorf("event ID is required")
	}
	verdict = strings.ToLower(strings.TrimSpace(verdict))
	verdictLabel, ok := caseConfirmationLabels[verdict]
	if !ok {
		return nil, fmt.Errorf("%w: a confirmation must be malicious or suspicious", ErrInvalidCaseDispositionReason)
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > maxCaseDispositionNoteCharacters {
		return nil, ErrInvalidCaseDispositionNote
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
	if current != nil && current.Status == CaseDispositionConfirmed && current.Reason == verdict && current.Note == note {
		return current, nil
	}
	if err := removeDismissalTagTx(tx, current); err != nil {
		return nil, err
	}
	comment := "Confirmed as " + verdictLabel + " for this case."
	if err := recordCaseDecisionTx(tx, eventID, CaseDispositionConfirmed, verdict, note, false, comment); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetCaseDisposition(eventID)
}

// RestoreCaseEvent atomically ends a dismissal or a confirmation, removes the
// dismissal's reserved mirror tag, and appends a human audit comment. It never
// removes the prior AI or human annotations that explain why the event entered
// the case.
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

	if err := removeDismissalTagTx(tx, current); err != nil {
		return nil, err
	}
	comment := "Restored to this case."
	if current.Status == CaseDispositionConfirmed {
		comment = "Withdrew the confirmation for this case."
	}
	if err := recordCaseDecisionTx(tx, eventID, CaseDispositionActive, "", "", false, comment); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetCaseDisposition(eventID)
}

// recordCaseDecisionTx writes the current decision, its history row and the
// human comment that records it, which starts with caseDecisionCommentPrefix.
func recordCaseDecisionTx(
	tx *sql.Tx,
	eventID, status, reason, note string,
	preserveTagOnRestore bool,
	comment string,
) error {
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
		eventID, status, reason, note, AnnotationCategoryHuman, preserveTagOnRestore,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO case_disposition_history (event_id, status, reason, note, category)
		VALUES (?, ?, ?, ?, ?)`,
		eventID, status, reason, note, AnnotationCategoryHuman,
	); err != nil {
		return err
	}
	comment = caseDecisionCommentPrefix + comment
	if note != "" {
		comment += " Note: " + note
	}
	_, err := tx.Exec(
		"INSERT INTO comments (event_id, comment, category) VALUES (?, ?, ?)",
		eventID, comment, AnnotationCategoryHuman,
	)
	return err
}

// removeDismissalTagTx removes the reserved tag that mirrors a dismissal, unless
// an analyst had applied it before the dismissal.
func removeDismissalTagTx(tx *sql.Tx, current *CaseDisposition) error {
	if current == nil || current.Status != CaseDispositionDismissed || current.PreserveTagOnRestore {
		return nil
	}
	_, err := tx.Exec(
		"DELETE FROM tags WHERE event_id = ? AND tag = ? COLLATE NOCASE AND category = ?",
		current.EventID, ReservedCaseDispositionTag, AnnotationCategoryHuman,
	)
	return err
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

// GetCaseDispositionsBatch returns what GetCaseDisposition returns for each
// requested event that has a recorded disposition, keyed by event ID; an event
// without one has no entry.
func (s *AnnotationsStore) GetCaseDispositionsBatch(eventIDs []string) (map[string]*CaseDisposition, error) {
	unique := make([]string, 0, len(eventIDs))
	seen := make(map[string]struct{}, len(eventIDs))
	for _, eventID := range eventIDs {
		if _, duplicate := seen[eventID]; !duplicate && eventID != "" {
			seen[eventID] = struct{}{}
			unique = append(unique, eventID)
		}
	}
	dispositions := make(map[string]*CaseDisposition)
	err := forEachChunk(unique, func(chunk []string) error {
		placeholders, args := annotationIDArgs(chunk)
		rows, err := s.db.Query(`
			SELECT event_id, status, reason, note, category, created_at, updated_at, preserve_tag_on_restore
			FROM case_dispositions WHERE event_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			disposition, err := scanCaseDisposition(rows)
			if err != nil {
				return err
			}
			dispositions[disposition.EventID] = disposition
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return dispositions, nil
}

// GetCaseDispositions returns one consistent snapshot of every recorded
// disposition: the events an analyst currently dismisses or confirms, and as
// active those whose decision was withdrawn. Callers can use the same map for
// membership decisions and response metadata.
func (s *AnnotationsStore) GetCaseDispositions() (map[string]*CaseDisposition, error) {
	rows, err := s.db.Query(`
		SELECT event_id, status, reason, note, category, created_at, updated_at, preserve_tag_on_restore
		FROM case_dispositions ORDER BY event_id`,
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
