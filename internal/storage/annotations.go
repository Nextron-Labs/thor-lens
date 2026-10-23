package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// AnnotationProvenance identifies the agent investigation that produced an
// annotation and explains how the annotated event relates to its seed. Human
// annotations intentionally have no provenance record.
type AnnotationProvenance struct {
	RunID            string         `json:"run_id"`
	ScenarioID       string         `json:"scenario_id"`
	SeedEventID      string         `json:"seed_event_id,omitempty"`
	ParentEventID    string         `json:"parent_event_id,omitempty"`
	Relationship     string         `json:"relationship,omitempty"`
	RelationType     string         `json:"relation_type,omitempty"`
	EvidenceEventIDs []string       `json:"evidence_event_ids,omitempty"`
	CandidateFamily  string         `json:"candidate_family,omitempty"`
	Severity         string         `json:"severity,omitempty"`
	Disposition      string         `json:"disposition,omitempty"`
	GateVersion      string         `json:"gate_version,omitempty"`
	Reason           string         `json:"reason,omitempty"`
	Metadata         map[string]any `json:"metadata,omitempty"`
}

// AnnotationProvenanceRecord is an append-only attribution record for an
// agent-created annotation. Value is the tag, comment, or bookmark label.
// RevertedAt is set when the run's changes were undone or when the tag or
// bookmark was removed directly; the run no longer claims the annotation then.
type AnnotationProvenanceRecord struct {
	ID              int64                `json:"id"`
	AnnotationType  string               `json:"annotation_type"`
	AnnotationRowID *int64               `json:"annotation_row_id,omitempty"`
	EventID         string               `json:"event_id"`
	Value           string               `json:"value"`
	Category        string               `json:"category"`
	Provenance      AnnotationProvenance `json:"provenance"`
	CreatedAt       time.Time            `json:"created_at"`
	RevertedAt      *time.Time           `json:"reverted_at,omitempty"`
}

// AgentAnnotationRevertResult summarizes the agent-authored state changes made
// while undoing one run. Shared annotations are retained until the last
// contributing run is reverted, while assessments retain their audit rows.
type AgentAnnotationRevertResult struct {
	RunID               string `json:"run_id"`
	AssessmentsReverted int    `json:"assessments_reverted"`
	TagsRemoved         int    `json:"tags_removed"`
	TagsPreserved       int    `json:"tags_preserved"`
	CommentsRemoved     int    `json:"comments_removed"`
	BookmarksRemoved    int    `json:"bookmarks_removed"`
	BookmarksRestored   int    `json:"bookmarks_restored"`
	BookmarksPreserved  int    `json:"bookmarks_preserved"`
	Skipped             int    `json:"skipped"`
}

type annotationMutation struct {
	recorded       bool
	created        bool
	previousExists bool
	previousValue  *string
	// payloadDigest identifies the comment or bundle that wrote an agent
	// comment (agentCommentPayloadDigest); it is empty for other records.
	payloadDigest string
}

// ErrAgentAnnotationConflict is returned when a run that already has an active
// comment on an event sends a different comment or annotation bundle for it.
// A run comments on an event at most once: its earlier comment stands and
// nothing is written.
var ErrAgentAnnotationConflict = errors.New("this run already commented on the event with a different comment or bundle")

// AnnotationProvenanceFilter limits attribution queries. Empty fields match
// all values; Limit defaults to 1000 and is capped at 10,000.
type AnnotationProvenanceFilter struct {
	RunID          string
	ScenarioID     string
	SeedEventID    string
	EventID        string
	AnnotationType string
	CurrentOnly    bool
	Limit          int
}

// Tag represents a tag with its category and, for agent tags, the most recent
// attribution. Complete attribution history is available through
// GetAnnotationProvenance.
type Tag struct {
	Name       string                `json:"name"`
	Category   string                `json:"category"`
	Provenance *AnnotationProvenance `json:"provenance,omitempty"`
}

const (
	AnnotationCategoryHuman     = "human"
	AnnotationCategoryAgent     = "agent"
	AnnotationGateScoreShadowV1 = "score-shadow-v1"
)

// Comment represents a comment on an event
type Comment struct {
	ID         int64                 `json:"id"`
	EventID    string                `json:"event_id"`
	Comment    string                `json:"comment"`
	Category   string                `json:"category"`
	CreatedAt  time.Time             `json:"created_at"`
	Provenance *AnnotationProvenance `json:"provenance,omitempty"`
}

// Bookmark represents a bookmark and its most recent agent attribution.
type Bookmark struct {
	EventID    string                `json:"event_id"`
	Label      string                `json:"label"`
	Category   string                `json:"category"`
	CreatedAt  time.Time             `json:"created_at"`
	Provenance *AnnotationProvenance `json:"provenance,omitempty"`
}

// Selection represents a named set of events
type Selection struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// EventAnnotations holds merged annotation data for an event
type EventAnnotations struct {
	Tags               []Tag
	Bookmarked         bool
	BookmarkCategories []string
	Bookmarks          []Bookmark
	CommentCount       int
	Comments           []Comment
}

// ExclusionFilter represents a pattern to exclude from search results
type ExclusionFilter struct {
	ID         int64     `json:"id"`
	Pattern    string    `json:"pattern"`
	FilterType string    `json:"filter_type"` // "entity" or "path"
	CreatedAt  time.Time `json:"created_at"`
}

// AnnotationsStore manages the SQLite sidecar for mutable annotations
type AnnotationsStore struct {
	db *sql.DB
}

// sqliteDSN returns the go-sqlite3 DSN that opens the database file dbPath with
// the given connection parameters. go-sqlite3 splits the DSN at the first '?',
// so a '?' inside the path (a case folder named "q?a") would cut the file name
// short and open a different, shared file. Only such paths are passed as a
// file: URI with an escaped path; every other path keeps the plain form.
// internal/agents/status/store.go carries an identical copy.
func sqliteDSN(dbPath, params string) string {
	if !strings.Contains(dbPath, "?") {
		return dbPath + "?" + params
	}
	return "file:" + (&url.URL{Path: filepath.ToSlash(dbPath)}).EscapedPath() + "?" + params
}

// NewAnnotationsStore opens or creates the annotations SQLite database
func NewAnnotationsStore(caseDir string) (*AnnotationsStore, error) {
	dbPath := filepath.Join(caseDir, "annotations.sqlite")
	// Disposition changes read current state before atomically writing the
	// decision, mirror tag, and audit comment. IMMEDIATE transactions acquire
	// the write reservation up front, preventing WAL read snapshots from later
	// failing to upgrade with SQLITE_BUSY_SNAPSHOT under concurrent writers.
	db, err := sql.Open("sqlite3", sqliteDSN(dbPath, "_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate"))
	if err != nil {
		return nil, err
	}

	store := &AnnotationsStore{db: db}
	if err := store.migrate(); err != nil {
		db.Close()
		return nil, err
	}

	return store, nil
}

// migrate creates the schema if it doesn't exist
func (s *AnnotationsStore) migrate() error {
	schema := `
		CREATE TABLE IF NOT EXISTS tags (
			event_id TEXT NOT NULL,
			tag TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT 'human',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (event_id, tag, category)
		);

		CREATE TABLE IF NOT EXISTS comments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT NOT NULL,
			comment TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT 'human',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_comments_event_id ON comments(event_id);

		CREATE TABLE IF NOT EXISTS bookmarks (
			event_id TEXT NOT NULL,
			label TEXT,
			category TEXT NOT NULL DEFAULT 'human',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (event_id, category)
		);

		CREATE TABLE IF NOT EXISTS selections (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS selection_events (
			selection_id INTEGER NOT NULL,
			event_id TEXT NOT NULL,
			PRIMARY KEY (selection_id, event_id),
			FOREIGN KEY (selection_id) REFERENCES selections(id) ON DELETE CASCADE
		);

		CREATE TABLE IF NOT EXISTS exclusion_filters (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			pattern TEXT NOT NULL UNIQUE,
			filter_type TEXT NOT NULL DEFAULT 'entity',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS annotation_provenance (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			annotation_type TEXT NOT NULL CHECK(annotation_type IN ('tag', 'comment', 'bookmark')),
			annotation_row_id INTEGER,
			event_id TEXT NOT NULL,
			value TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT 'agent',
			run_id TEXT NOT NULL,
			scenario_id TEXT NOT NULL,
			seed_event_id TEXT,
			relationship TEXT,
			reason TEXT,
			metadata_json TEXT,
			mutation_recorded BOOLEAN NOT NULL DEFAULT 0,
			mutation_created BOOLEAN NOT NULL DEFAULT 0,
			previous_exists BOOLEAN NOT NULL DEFAULT 0,
			previous_value TEXT,
			reverted_at TEXT,
			payload_digest TEXT,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_annotation_provenance_event
			ON annotation_provenance(event_id, annotation_type);
		CREATE INDEX IF NOT EXISTS idx_annotation_provenance_run
			ON annotation_provenance(run_id, id);
		CREATE INDEX IF NOT EXISTS idx_annotation_provenance_scenario
			ON annotation_provenance(scenario_id, id);
		CREATE INDEX IF NOT EXISTS idx_annotation_provenance_seed
			ON annotation_provenance(seed_event_id, id);
		-- Resolves the active provenance of one comment. annotation_row_id leads on
		-- purpose: with annotation_type first, SQLite (which has no statistics here)
		-- would also choose this index for the run-scoped revert queries.
		CREATE INDEX IF NOT EXISTS idx_annotation_provenance_row
			ON annotation_provenance(annotation_row_id, annotation_type, id);
	`

	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}

	// The category backfill below rewrites rows by heuristic, so it is only valid
	// for databases that predate annotation categories. Probe for them before the
	// ALTER statements add the missing columns.
	legacyCategories, err := s.annotationCategoriesMissing()
	if err != nil {
		return err
	}

	// Add provenance columns to databases created by older versions.
	_, _ = s.db.Exec("ALTER TABLE tags ADD COLUMN category TEXT DEFAULT 'human'")
	_, _ = s.db.Exec("ALTER TABLE comments ADD COLUMN category TEXT DEFAULT 'human'")
	_, _ = s.db.Exec("ALTER TABLE bookmarks ADD COLUMN category TEXT DEFAULT 'human'")
	_, _ = s.db.Exec("ALTER TABLE annotation_provenance ADD COLUMN mutation_recorded BOOLEAN NOT NULL DEFAULT 0")
	_, _ = s.db.Exec("ALTER TABLE annotation_provenance ADD COLUMN mutation_created BOOLEAN NOT NULL DEFAULT 0")
	_, _ = s.db.Exec("ALTER TABLE annotation_provenance ADD COLUMN previous_exists BOOLEAN NOT NULL DEFAULT 0")
	_, _ = s.db.Exec("ALTER TABLE annotation_provenance ADD COLUMN previous_value TEXT")
	_, _ = s.db.Exec("ALTER TABLE annotation_provenance ADD COLUMN reverted_at TEXT")
	_, _ = s.db.Exec("ALTER TABLE annotation_provenance ADD COLUMN payload_digest TEXT")

	if legacyCategories {
		_, _ = s.db.Exec("UPDATE tags SET category = 'human' WHERE category IS NULL OR category = ''")
		_, _ = s.db.Exec("UPDATE tags SET category = 'agent' WHERE category <> 'human'")
		_, _ = s.db.Exec("UPDATE comments SET category = 'human' WHERE category IS NULL OR category = ''")
		_, _ = s.db.Exec("UPDATE comments SET category = 'agent' WHERE comment LIKE '[AI agent] %'")
		_, _ = s.db.Exec("UPDATE comments SET category = 'agent' WHERE category <> 'human'")
		_, _ = s.db.Exec("UPDATE bookmarks SET category = 'human' WHERE category IS NULL OR category = ''")
		_, _ = s.db.Exec("UPDATE bookmarks SET category = 'agent' WHERE category <> 'human'")
		// Older bookmark rows had no provenance. Agent actions write their bookmark,
		// comment, and tags together, so recover those rows only when all three
		// timestamps match within a narrow window.
		_, _ = s.db.Exec(`
			UPDATE bookmarks
			SET category = 'agent'
			WHERE category = 'human'
			  AND EXISTS (
				SELECT 1 FROM comments
				WHERE comments.event_id = bookmarks.event_id
				  AND comments.category = 'agent'
				  AND ABS(strftime('%s', comments.created_at) - strftime('%s', bookmarks.created_at)) <= 10
			  )
			  AND EXISTS (
				SELECT 1 FROM tags
				WHERE tags.event_id = bookmarks.event_id
				  AND tags.category = 'agent'
				  AND ABS(strftime('%s', tags.created_at) - strftime('%s', bookmarks.created_at)) <= 10
			  )
		`)
	}

	if err := s.migrateTagPrimaryKey(); err != nil {
		return err
	}
	if err := s.migrateBookmarkPrimaryKey(); err != nil {
		return err
	}

	_, err = s.db.Exec(`
		CREATE INDEX IF NOT EXISTS idx_tags_category ON tags(category);
		CREATE INDEX IF NOT EXISTS idx_comments_category ON comments(category);
		CREATE INDEX IF NOT EXISTS idx_bookmarks_category ON bookmarks(category);
	`)
	if err != nil {
		return err
	}
	if err := s.migrateCaseDispositions(); err != nil {
		return err
	}
	if err := s.migrateAIAssessments(); err != nil {
		return err
	}
	return s.closeStaleAgentProvenance()
}

// removedAnnotationProvenance matches the open provenance records of agent tags
// and bookmarks that no longer exist. A bookmark record stays open while the
// bookmark exists, even after a later run relabelled it: reverting that later
// run falls back to the earlier label.
const removedAnnotationProvenance = `reverted_at IS NULL AND (
	(annotation_type = 'tag' AND NOT EXISTS (
		SELECT 1 FROM tags t
		WHERE t.event_id = annotation_provenance.event_id
		  AND t.tag = annotation_provenance.value
		  AND t.category = annotation_provenance.category
	)) OR
	(annotation_type = 'bookmark' AND NOT EXISTS (
		SELECT 1 FROM bookmarks b
		WHERE b.event_id = annotation_provenance.event_id
		  AND b.category = annotation_provenance.category
	))
)`

// recreatedAnnotationProvenance matches open tag and bookmark records followed
// by a record that created the annotation again. The tag or bookmark did not
// exist at that point, so the older record belongs to one removed in between.
const recreatedAnnotationProvenance = `reverted_at IS NULL AND annotation_type IN ('tag', 'bookmark') AND EXISTS (
	SELECT 1 FROM annotation_provenance later
	WHERE later.annotation_type = annotation_provenance.annotation_type
	  AND later.event_id = annotation_provenance.event_id
	  AND later.category = annotation_provenance.category
	  AND (later.annotation_type = 'bookmark' OR later.value = annotation_provenance.value)
	  AND later.id > annotation_provenance.id
	  AND later.mutation_recorded = 1 AND later.mutation_created = 1
)`

// closeRemovedAnnotationProvenanceTx ends the provenance of agent annotations
// of one type that were just removed, limited to one event unless eventID is
// empty. Removing a tag or bookmark ends every run's claim on it; an open
// record would make a later revert keep the tag for that run or restore the
// removed bookmark label.
func closeRemovedAnnotationProvenanceTx(tx *sql.Tx, annotationType, eventID string) error {
	query := "UPDATE annotation_provenance SET reverted_at = ? WHERE annotation_type = ? AND " + removedAnnotationProvenance
	args := []any{time.Now().UTC().Format(time.RFC3339), annotationType}
	if eventID != "" {
		query += " AND event_id = ?"
		args = append(args, eventID)
	}
	if _, err := tx.Exec(query, args...); err != nil {
		return fmt.Errorf("close removed annotation provenance: %w", err)
	}
	return nil
}

// closeStaleAgentProvenance ends the provenance records that older versions
// left open when an agent tag or bookmark was removed directly. Removals now
// close them in the same transaction, so after the first opening of such a
// database this only reads.
func (s *AnnotationsStore) closeStaleAgentProvenance() error {
	stale := "(" + removedAnnotationProvenance + ") OR (" + recreatedAnnotationProvenance + ")"
	var found bool
	if err := s.db.QueryRow(
		"SELECT EXISTS(SELECT 1 FROM annotation_provenance WHERE " + stale + ")",
	).Scan(&found); err != nil {
		return fmt.Errorf("find stale annotation provenance: %w", err)
	}
	if !found {
		return nil
	}
	if _, err := s.db.Exec(
		"UPDATE annotation_provenance SET reverted_at = ? WHERE "+stale,
		time.Now().UTC().Format(time.RFC3339),
	); err != nil {
		return fmt.Errorf("close stale annotation provenance: %w", err)
	}
	return nil
}

// annotationCategoriesMissing reports whether any annotation table still lacks
// the category column, which identifies a database created before annotation
// categories. It must run before the ALTER TABLE statements that add the column.
func (s *AnnotationsStore) annotationCategoriesMissing() (bool, error) {
	for _, table := range []string{"tags", "comments", "bookmarks"} {
		var columns int
		if err := s.db.QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = 'category'", table,
		).Scan(&columns); err != nil {
			return false, fmt.Errorf("inspect %s columns: %w", table, err)
		}
		if columns == 0 {
			return true, nil
		}
	}
	return false, nil
}

// migrateTagPrimaryKey allows the same tag text to coexist as a human and an
// agent annotation. Databases created before annotation categories used
// (event_id, tag), which made INSERT OR REPLACE silently change ownership.
func (s *AnnotationsStore) migrateTagPrimaryKey() error {
	rows, err := s.db.Query("PRAGMA table_info(tags)")
	if err != nil {
		return err
	}
	defer rows.Close()

	primaryKey := make(map[int]string)
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return err
		}
		if pk > 0 {
			primaryKey[pk] = name
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if primaryKey[1] == "event_id" && primaryKey[2] == "tag" && primaryKey[3] == "category" {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	statements := []string{
		"ALTER TABLE tags RENAME TO tags_legacy",
		`CREATE TABLE tags (
			event_id TEXT NOT NULL,
			tag TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT 'human',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (event_id, tag, category)
		)`,
		`INSERT OR REPLACE INTO tags (event_id, tag, category, created_at)
		 SELECT event_id, tag,
		        CASE WHEN category = 'human' THEN 'human' ELSE 'agent' END,
		        created_at
		 FROM tags_legacy`,
		"DROP TABLE tags_legacy",
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// migrateBookmarkPrimaryKey allows one human and one agent bookmark per event.
func (s *AnnotationsStore) migrateBookmarkPrimaryKey() error {
	rows, err := s.db.Query("PRAGMA table_info(bookmarks)")
	if err != nil {
		return err
	}
	defer rows.Close()

	primaryKey := make(map[int]string)
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return err
		}
		if pk > 0 {
			primaryKey[pk] = name
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if primaryKey[1] == "event_id" && primaryKey[2] == "category" {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	statements := []string{
		"ALTER TABLE bookmarks RENAME TO bookmarks_legacy",
		`CREATE TABLE bookmarks (
			event_id TEXT NOT NULL,
			label TEXT,
			category TEXT NOT NULL DEFAULT 'human',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (event_id, category)
		)`,
		`INSERT OR REPLACE INTO bookmarks (event_id, label, category, created_at)
		 SELECT event_id, label,
		        CASE WHEN category = 'human' THEN 'human' ELSE 'agent' END,
		        created_at
		 FROM bookmarks_legacy`,
		"DROP TABLE bookmarks_legacy",
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func normalizeAnnotationCategory(category string) (string, error) {
	category = strings.TrimSpace(category)
	if category == "" || category == AnnotationCategoryHuman {
		return AnnotationCategoryHuman, nil
	}
	if category == AnnotationCategoryAgent || strings.HasPrefix(category, AnnotationCategoryAgent+":") {
		return AnnotationCategoryAgent, nil
	}
	return "", fmt.Errorf("annotation category must be human or agent")
}

func validateAgentProvenance(provenance AnnotationProvenance) error {
	if strings.TrimSpace(provenance.RunID) == "" {
		return fmt.Errorf("agent annotation provenance requires run_id")
	}
	if strings.TrimSpace(provenance.ScenarioID) == "" {
		return fmt.Errorf("agent annotation provenance requires scenario_id")
	}
	if gateVersion := strings.TrimSpace(provenance.GateVersion); gateVersion != "" && gateVersion != AnnotationGateScoreShadowV1 {
		return fmt.Errorf("unsupported annotation gate version %q", gateVersion)
	}
	return nil
}

func rejectIndividualScoreShadowMutation(provenance AnnotationProvenance) error {
	if strings.TrimSpace(provenance.GateVersion) == AnnotationGateScoreShadowV1 {
		return fmt.Errorf("%s annotations must use the atomic agent annotation bundle", AnnotationGateScoreShadowV1)
	}
	return nil
}

const (
	provenanceMetadataParentEventID    = "parent_event_id"
	provenanceMetadataRelationType     = "relation_type"
	provenanceMetadataEvidenceEventIDs = "evidence_event_ids"
	provenanceMetadataCandidateFamily  = "candidate_family"
	provenanceMetadataSeverity         = "severity"
	provenanceMetadataDisposition      = "disposition"
	provenanceMetadataGateVersion      = "gate_version"
)

func validateScoreShadowProvenance(eventID string, provenance AnnotationProvenance) error {
	if err := validateAgentProvenance(provenance); err != nil {
		return err
	}
	if strings.TrimSpace(provenance.GateVersion) != AnnotationGateScoreShadowV1 {
		return fmt.Errorf("agent annotation bundle requires gate_version %q", AnnotationGateScoreShadowV1)
	}
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return fmt.Errorf("agent annotation bundle requires event_id")
	}
	seedEventID := strings.TrimSpace(provenance.SeedEventID)
	if seedEventID == "" {
		return fmt.Errorf("%s provenance requires seed_event_id", AnnotationGateScoreShadowV1)
	}
	if seedEventID == eventID {
		return fmt.Errorf("%s provenance requires a non-seed child event", AnnotationGateScoreShadowV1)
	}
	parentEventID := strings.TrimSpace(provenance.ParentEventID)
	if parentEventID == "" {
		return fmt.Errorf("%s provenance requires parent_event_id", AnnotationGateScoreShadowV1)
	}
	if parentEventID == eventID {
		return fmt.Errorf("%s provenance parent_event_id must differ from the child event", AnnotationGateScoreShadowV1)
	}
	if strings.TrimSpace(provenance.Relationship) == "" {
		return fmt.Errorf("%s provenance requires a factual relationship", AnnotationGateScoreShadowV1)
	}
	relationType := normalizeProvenanceEnum(provenance.RelationType)
	if relationType == "" {
		return fmt.Errorf("%s provenance requires relation_type", AnnotationGateScoreShadowV1)
	}
	switch relationType {
	case "direct_reference", "same_object", "same_source_log", "shared_artifact_path", "same_entity", "tool_artifact":
		// Only relation types established by the deterministic engine are safe
		// enough to cross the annotation boundary. Search, family, temporal, and
		// model-proposed relationships remain useful context but are not proof.
	default:
		return fmt.Errorf("%s provenance relation_type %q is not mutation-safe", AnnotationGateScoreShadowV1, provenance.RelationType)
	}
	if strings.TrimSpace(provenance.CandidateFamily) == "" {
		return fmt.Errorf("%s provenance requires candidate_family", AnnotationGateScoreShadowV1)
	}
	switch normalizeProvenanceEnum(provenance.Severity) {
	case "medium", "high", "critical":
	default:
		return fmt.Errorf("%s provenance severity must be medium, high, or critical", AnnotationGateScoreShadowV1)
	}
	switch normalizeProvenanceEnum(provenance.Disposition) {
	case "malicious", "suspicious":
	default:
		return fmt.Errorf("%s provenance disposition must be malicious or suspicious", AnnotationGateScoreShadowV1)
	}
	if strings.TrimSpace(provenance.Reason) == "" {
		return fmt.Errorf("%s provenance requires reason", AnnotationGateScoreShadowV1)
	}

	evidenceEventIDs, err := normalizeProvenanceEventIDs(provenance.EvidenceEventIDs)
	if err != nil {
		return fmt.Errorf("%s provenance: %w", AnnotationGateScoreShadowV1, err)
	}
	evidence := make(map[string]struct{}, len(evidenceEventIDs))
	for _, evidenceEventID := range evidenceEventIDs {
		evidence[evidenceEventID] = struct{}{}
	}
	for name, requiredEventID := range map[string]string{
		"child event_id":  eventID,
		"seed_event_id":   seedEventID,
		"parent_event_id": parentEventID,
	} {
		if _, present := evidence[requiredEventID]; !present {
			return fmt.Errorf("%s provenance evidence_event_ids must include %s %q", AnnotationGateScoreShadowV1, name, requiredEventID)
		}
	}
	return nil
}

func normalizeProvenanceEnum(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.NewReplacer("-", "_", " ", "_").Replace(value)
	return strings.Join(strings.FieldsFunc(value, func(r rune) bool { return r == '_' }), "_")
}

func normalizeProvenanceEventIDs(eventIDs []string) ([]string, error) {
	if len(eventIDs) == 0 {
		return nil, fmt.Errorf("evidence_event_ids must not be empty")
	}
	result := make([]string, 0, len(eventIDs))
	seen := make(map[string]struct{}, len(eventIDs))
	for _, eventID := range eventIDs {
		eventID = strings.TrimSpace(eventID)
		if eventID == "" {
			return nil, fmt.Errorf("evidence_event_ids must not contain empty values")
		}
		if _, duplicate := seen[eventID]; duplicate {
			continue
		}
		seen[eventID] = struct{}{}
		result = append(result, eventID)
	}
	return result, nil
}

func provenanceMetadataJSON(provenance AnnotationProvenance) (*string, error) {
	metadata := make(map[string]any, len(provenance.Metadata)+7)
	for key, value := range provenance.Metadata {
		metadata[key] = value
	}
	for key, value := range map[string]string{
		provenanceMetadataParentEventID:   strings.TrimSpace(provenance.ParentEventID),
		provenanceMetadataRelationType:    strings.TrimSpace(provenance.RelationType),
		provenanceMetadataCandidateFamily: strings.TrimSpace(provenance.CandidateFamily),
		provenanceMetadataSeverity:        strings.TrimSpace(provenance.Severity),
		provenanceMetadataDisposition:     strings.TrimSpace(provenance.Disposition),
		provenanceMetadataGateVersion:     strings.TrimSpace(provenance.GateVersion),
	} {
		if value != "" {
			metadata[key] = value
		}
	}
	if len(provenance.EvidenceEventIDs) > 0 {
		evidenceEventIDs, err := normalizeProvenanceEventIDs(provenance.EvidenceEventIDs)
		if err != nil {
			return nil, err
		}
		metadata[provenanceMetadataEvidenceEventIDs] = evidenceEventIDs
	}
	if len(metadata) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return nil, fmt.Errorf("marshal annotation provenance metadata: %w", err)
	}
	value := string(encoded)
	return &value, nil
}

func insertAnnotationProvenance(
	tx *sql.Tx,
	annotationType string,
	annotationRowID *int64,
	eventID, value, category string,
	provenance AnnotationProvenance,
	mutation annotationMutation,
) error {
	if category != AnnotationCategoryAgent {
		return fmt.Errorf("annotation provenance is only valid for agent annotations")
	}
	if err := validateAgentProvenance(provenance); err != nil {
		return err
	}
	if strings.TrimSpace(provenance.GateVersion) == AnnotationGateScoreShadowV1 {
		if err := validateScoreShadowProvenance(eventID, provenance); err != nil {
			return err
		}
	}
	metadataJSON, err := provenanceMetadataJSON(provenance)
	if err != nil {
		return err
	}
	var payloadDigest *string
	if mutation.payloadDigest != "" {
		payloadDigest = &mutation.payloadDigest
	}
	_, err = tx.Exec(`
		INSERT INTO annotation_provenance (
			annotation_type, annotation_row_id, event_id, value, category,
			run_id, scenario_id, seed_event_id, relationship, reason, metadata_json,
			mutation_recorded, mutation_created, previous_exists, previous_value,
			payload_digest
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		annotationType, annotationRowID, eventID, value, category,
		strings.TrimSpace(provenance.RunID), strings.TrimSpace(provenance.ScenarioID),
		strings.TrimSpace(provenance.SeedEventID), strings.TrimSpace(provenance.Relationship),
		strings.TrimSpace(provenance.Reason), metadataJSON, mutation.recorded,
		mutation.created, mutation.previousExists, mutation.previousValue,
		payloadDigest,
	)
	if err != nil {
		return fmt.Errorf("record annotation provenance: %w", err)
	}
	return nil
}

func scanAnnotationProvenance(
	runID, scenarioID string,
	seedEventID, relationship, reason, metadataJSON sql.NullString,
) (*AnnotationProvenance, error) {
	if runID == "" || scenarioID == "" {
		return nil, nil
	}
	provenance := &AnnotationProvenance{
		RunID:        runID,
		ScenarioID:   scenarioID,
		SeedEventID:  seedEventID.String,
		Relationship: relationship.String,
		Reason:       reason.String,
	}
	if metadataJSON.Valid && strings.TrimSpace(metadataJSON.String) != "" {
		if err := json.Unmarshal([]byte(metadataJSON.String), &provenance.Metadata); err != nil {
			return nil, fmt.Errorf("parse annotation provenance metadata: %w", err)
		}
		provenance.ParentEventID = provenanceMetadataString(provenance.Metadata, provenanceMetadataParentEventID)
		provenance.RelationType = provenanceMetadataString(provenance.Metadata, provenanceMetadataRelationType)
		provenance.EvidenceEventIDs = provenanceMetadataStringSlice(provenance.Metadata, provenanceMetadataEvidenceEventIDs)
		provenance.CandidateFamily = provenanceMetadataString(provenance.Metadata, provenanceMetadataCandidateFamily)
		provenance.Severity = provenanceMetadataString(provenance.Metadata, provenanceMetadataSeverity)
		provenance.Disposition = provenanceMetadataString(provenance.Metadata, provenanceMetadataDisposition)
		provenance.GateVersion = provenanceMetadataString(provenance.Metadata, provenanceMetadataGateVersion)
	}
	return provenance, nil
}

func provenanceMetadataString(metadata map[string]any, key string) string {
	value, _ := metadata[key].(string)
	return strings.TrimSpace(value)
}

func provenanceMetadataStringSlice(metadata map[string]any, key string) []string {
	value, present := metadata[key]
	if !present {
		return nil
	}
	var values []string
	switch typed := value.(type) {
	case []string:
		values = append(values, typed...)
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok {
				values = append(values, text)
			}
		}
	}
	if len(values) == 0 {
		return nil
	}
	normalized, err := normalizeProvenanceEventIDs(values)
	if err != nil {
		return nil
	}
	return normalized
}

func parseSQLiteTimestamp(value string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return parsed, nil
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if parsed, err := time.ParseInLocation(layout, value, time.UTC); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("unsupported SQLite timestamp %q", value)
}

// Tag operations

// GetTags returns all tags for an event
func (s *AnnotationsStore) GetTags(eventID string) ([]Tag, error) {
	rows, err := s.db.Query(`
		SELECT t.tag, t.category,
		       p.run_id, p.scenario_id, p.seed_event_id, p.relationship, p.reason, p.metadata_json
		FROM tags t
		LEFT JOIN annotation_provenance p ON p.id = (
			SELECT latest.id
			FROM annotation_provenance latest
			WHERE latest.annotation_type = 'tag'
			  AND latest.event_id = t.event_id
			  AND latest.value = t.tag
			  AND latest.category = t.category
			  AND latest.reverted_at IS NULL
			ORDER BY latest.id DESC
			LIMIT 1
		)
		WHERE t.event_id = ?
		ORDER BY t.tag`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tags []Tag
	for rows.Next() {
		var tag Tag
		var runID, scenarioID, seedEventID, relationship, reason, metadataJSON sql.NullString
		if err := rows.Scan(
			&tag.Name, &tag.Category,
			&runID, &scenarioID, &seedEventID, &relationship, &reason, &metadataJSON,
		); err != nil {
			return nil, err
		}
		// Default to "human" if category is empty
		if tag.Category == "" {
			tag.Category = "human"
		}
		tag.Provenance, err = scanAnnotationProvenance(
			runID.String, scenarioID.String, seedEventID, relationship, reason, metadataJSON,
		)
		if err != nil {
			return nil, err
		}
		tags = append(tags, tag)
	}
	return tags, rows.Err()
}

// AddTag adds a tag to an event with optional category
func (s *AnnotationsStore) AddTag(eventID, tag, category string) error {
	_, err := s.AddTagIfMissing(eventID, tag, category)
	return err
}

// AddTagIfMissing adds a tag like AddTag and reports whether it did. It
// returns false when the event already carries the tag in that category.
func (s *AnnotationsStore) AddTagIfMissing(eventID, tag, category string) (bool, error) {
	if isReservedCaseDispositionTag(tag) {
		return false, ErrReservedCaseDispositionTag
	}
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return false, err
	}
	if category != AnnotationCategoryAgent {
		result, err := s.db.Exec(
			`INSERT INTO tags (event_id, tag, category) VALUES (?, ?, ?)
			 ON CONFLICT(event_id, tag, category) DO NOTHING`,
			eventID, tag, category,
		)
		if err != nil {
			return false, err
		}
		inserted, err := result.RowsAffected()
		return inserted > 0, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := ensureAgentMutationAllowedTx(tx, eventID); err != nil {
		return false, err
	}
	result, err := tx.Exec(
		`INSERT INTO tags (event_id, tag, category) VALUES (?, ?, ?)
		 ON CONFLICT(event_id, tag, category) DO NOTHING`,
		eventID, tag, category,
	)
	if err != nil {
		return false, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return inserted > 0, nil
}

// AddTagWithProvenance adds an agent tag and records append-only run and
// scenario attribution. The existing AddTag method remains unchanged for
// human and legacy callers.
func (s *AnnotationsStore) AddTagWithProvenance(eventID, tag string, provenance AnnotationProvenance) error {
	if isReservedCaseDispositionTag(tag) {
		return ErrReservedCaseDispositionTag
	}
	if err := validateAgentProvenance(provenance); err != nil {
		return err
	}
	if err := rejectIndividualScoreShadowMutation(provenance); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureAgentMutationAllowedTx(tx, eventID); err != nil {
		return err
	}

	result, err := tx.Exec(
		`INSERT INTO tags (event_id, tag, category) VALUES (?, ?, ?)
		 ON CONFLICT(event_id, tag, category) DO NOTHING`,
		eventID, tag, AnnotationCategoryAgent,
	)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if err := insertAnnotationProvenance(
		tx, "tag", nil, eventID, tag, AnnotationCategoryAgent, provenance,
		annotationMutation{recorded: true, created: rowsAffected > 0},
	); err != nil {
		return err
	}
	return tx.Commit()
}

// ApplyAgentAnnotationBundle applies a bundle like
// ApplyAgentAnnotationBundleIfMissing without reporting whether it did.
func (s *AnnotationsStore) ApplyAgentAnnotationBundle(
	eventID string,
	tags []string,
	comment string,
	bookmark bool,
	bookmarkLabel string,
	provenance AnnotationProvenance,
) error {
	_, err := s.ApplyAgentAnnotationBundleIfMissing(eventID, tags, comment, bookmark, bookmarkLabel, provenance)
	return err
}

// ApplyAgentAnnotationBundleIfMissing records a score-shadow tag/comment pair
// and an optional bookmark in one transaction. It is deliberately stricter
// than the legacy single-annotation methods: every bundle must carry complete
// score-shadow-v1 provenance, and no partial annotation survives a failure.
//
// A run comments on an event at most once. When the run already applied the
// same bundle to the event (a repeated delivery), nothing changes and the
// result is false. When the run already commented on the event with anything
// else, nothing is written and the error is ErrAgentAnnotationConflict.
func (s *AnnotationsStore) ApplyAgentAnnotationBundleIfMissing(
	eventID string,
	tags []string,
	comment string,
	bookmark bool,
	bookmarkLabel string,
	provenance AnnotationProvenance,
) (bool, error) {
	normalizedTags, err := normalizeAgentAnnotationBundleTags(tags)
	if err != nil {
		return false, err
	}
	comment = strings.TrimSpace(comment)
	if comment == "" {
		return false, fmt.Errorf("agent annotation bundle requires a non-empty comment")
	}
	bookmarkLabel = strings.TrimSpace(bookmarkLabel)
	evidenceEventIDs, err := normalizeProvenanceEventIDs(provenance.EvidenceEventIDs)
	if err != nil {
		return false, fmt.Errorf("agent annotation bundle: %w", err)
	}
	provenance.EvidenceEventIDs = evidenceEventIDs
	if err := validateScoreShadowProvenance(eventID, provenance); err != nil {
		return false, err
	}
	payloadDigest := agentCommentPayloadDigest(comment, normalizedTags, bookmark, bookmarkLabel, provenance)

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := ensureAgentMutationAllowedTx(tx, eventID); err != nil {
		return false, err
	}
	// Bundle application is atomic. A comment from this run with the same
	// payload digest proves the complete bundle committed on an earlier
	// delivery, so a retry is a no-op rather than another comment.
	alreadyApplied, err := activeAgentCommentForRunTx(tx, eventID, provenance.RunID, payloadDigest)
	if err != nil || alreadyApplied {
		return false, err
	}

	for _, tag := range normalizedTags {
		result, err := tx.Exec(
			`INSERT INTO tags (event_id, tag, category) VALUES (?, ?, ?)
			 ON CONFLICT(event_id, tag, category) DO NOTHING`,
			eventID, tag, AnnotationCategoryAgent,
		)
		if err != nil {
			return false, err
		}
		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		if err := insertAnnotationProvenance(
			tx, "tag", nil, eventID, tag, AnnotationCategoryAgent, provenance,
			annotationMutation{recorded: true, created: rowsAffected > 0},
		); err != nil {
			return false, err
		}
	}

	result, err := tx.Exec(
		"INSERT INTO comments (event_id, comment, category) VALUES (?, ?, ?)",
		eventID, comment, AnnotationCategoryAgent,
	)
	if err != nil {
		return false, err
	}
	commentID, err := result.LastInsertId()
	if err != nil {
		return false, err
	}
	if err := insertAnnotationProvenance(
		tx, "comment", &commentID, eventID, comment, AnnotationCategoryAgent, provenance,
		annotationMutation{recorded: true, created: true, payloadDigest: payloadDigest},
	); err != nil {
		return false, err
	}

	if bookmark {
		previousLabel, previousExists, err := bookmarkStateTx(tx, eventID, AnnotationCategoryAgent)
		if err != nil {
			return false, err
		}
		if _, err := tx.Exec(
			`INSERT INTO bookmarks (event_id, label, category) VALUES (?, ?, ?)
			 ON CONFLICT(event_id, category) DO UPDATE SET label = excluded.label`,
			eventID, bookmarkLabel, AnnotationCategoryAgent,
		); err != nil {
			return false, err
		}
		if err := insertAnnotationProvenance(
			tx, "bookmark", nil, eventID, bookmarkLabel, AnnotationCategoryAgent, provenance,
			annotationMutation{
				recorded:       true,
				created:        !previousExists,
				previousExists: previousExists,
				previousValue:  previousLabel,
			},
		); err != nil {
			return false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func normalizeAgentAnnotationBundleTags(tags []string) ([]string, error) {
	if len(tags) == 0 {
		return nil, fmt.Errorf("agent annotation bundle requires at least one tag")
	}
	result := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return nil, fmt.Errorf("agent annotation bundle tags must not contain empty values")
		}
		if isReservedCaseDispositionTag(tag) {
			return nil, ErrReservedCaseDispositionTag
		}
		if _, duplicate := seen[tag]; duplicate {
			continue
		}
		seen[tag] = struct{}{}
		result = append(result, tag)
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("agent annotation bundle requires at least one tag")
	}
	return result, nil
}

// DeleteTag removes a human tag from an event. Agent callers must use
// DeleteTagWithCategory so an identical human tag is never removed by an
// automated action.
func (s *AnnotationsStore) DeleteTag(eventID, tag string) error {
	return s.DeleteTagWithCategory(eventID, tag, AnnotationCategoryHuman)
}

// DeleteTagWithCategory removes only the tag owned by the given category.
func (s *AnnotationsStore) DeleteTagWithCategory(eventID, tag, category string) error {
	_, err := s.DeleteTagWithCategoryIfPresent(eventID, tag, category)
	return err
}

// DeleteTagWithCategoryIfPresent removes a tag like DeleteTagWithCategory and
// reports whether it did. It returns false when the event carries no such tag
// in that category.
func (s *AnnotationsStore) DeleteTagWithCategoryIfPresent(eventID, tag, category string) (bool, error) {
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	reserved := isReservedCaseDispositionTag(tag)
	result, err := tx.Exec(`
		DELETE FROM tags
		WHERE event_id = ? AND category = ?
		  AND (
			(? = 1 AND tag = ? COLLATE NOCASE)
			OR (? = 0 AND tag = ?)
		  )
		  AND NOT (
			? = 1 AND EXISTS (
				SELECT 1 FROM case_dispositions d
				WHERE d.event_id = tags.event_id AND d.status = ?
			)
		  )`,
		eventID, category,
		reserved, tag, reserved, tag,
		reserved, CaseDispositionDismissed,
	)
	if err != nil {
		return false, err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if category == AnnotationCategoryAgent {
		if err := closeRemovedAnnotationProvenanceTx(tx, "tag", eventID); err != nil {
			return false, err
		}
	}
	if reserved && rowsAffected == 0 {
		var dismissed bool
		if err := tx.QueryRow(`
			SELECT EXISTS(
				SELECT 1 FROM case_dispositions WHERE event_id = ? AND status = ?
			)`, eventID, CaseDispositionDismissed,
		).Scan(&dismissed); err != nil {
			return false, err
		}
		if dismissed {
			return false, ErrReservedCaseDispositionTag
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return rowsAffected > 0, nil
}

// GetAllTagsWithCounts returns all unique tags with the number of events that
// carry each one. A tag applied by both a human and an agent to the same event
// counts once, matching the events GetEventIDsByTags returns for it.
func (s *AnnotationsStore) GetAllTagsWithCounts() (map[string]int64, error) {
	rows, err := s.db.Query("SELECT tag, COUNT(DISTINCT event_id) FROM tags GROUP BY tag")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]int64)
	for rows.Next() {
		var tag string
		var count int64
		if err := rows.Scan(&tag, &count); err != nil {
			return nil, err
		}
		counts[tag] = count
	}
	return counts, rows.Err()
}

// DeleteAllTagsWithCategory removes all tags owned by one category.
func (s *AnnotationsStore) DeleteAllTagsWithCategory(category string) error {
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		DELETE FROM tags
		WHERE category = ?
		  AND (
			tag <> ? COLLATE NOCASE
			OR NOT EXISTS (
				SELECT 1 FROM case_dispositions d
				WHERE d.event_id = tags.event_id AND d.status = ?
			)
		  )`,
		category,
		ReservedCaseDispositionTag,
		CaseDispositionDismissed,
	); err != nil {
		return err
	}
	if category == AnnotationCategoryAgent {
		if err := closeRemovedAnnotationProvenanceTx(tx, "tag", ""); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Comment operations

// GetComments returns all comments for an event
func (s *AnnotationsStore) GetComments(eventID string) ([]Comment, error) {
	rows, err := s.db.Query(
		`SELECT c.id, c.event_id, c.comment, c.category, c.created_at,
		        p.run_id, p.scenario_id, p.seed_event_id, p.relationship, p.reason, p.metadata_json
		 FROM comments c
		 LEFT JOIN annotation_provenance p ON p.id = (
			 SELECT latest.id
			 FROM annotation_provenance latest
			 WHERE latest.annotation_type = 'comment'
			   AND latest.annotation_row_id = c.id
			   AND latest.reverted_at IS NULL
			 ORDER BY latest.id DESC
			 LIMIT 1
		 )
		 WHERE c.event_id = ?
		 ORDER BY c.created_at, c.id`,
		eventID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var comments []Comment
	for rows.Next() {
		var c Comment
		var createdAt string
		var runID, scenarioID, seedEventID, relationship, reason, metadataJSON sql.NullString
		if err := rows.Scan(
			&c.ID, &c.EventID, &c.Comment, &c.Category, &createdAt,
			&runID, &scenarioID, &seedEventID, &relationship, &reason, &metadataJSON,
		); err != nil {
			return nil, err
		}
		c.CreatedAt, err = parseSQLiteTimestamp(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse comment timestamp: %w", err)
		}
		c.Provenance, err = scanAnnotationProvenance(
			runID.String, scenarioID.String, seedEventID, relationship, reason, metadataJSON,
		)
		if err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	return comments, rows.Err()
}

// AddComment adds a comment to an event
func (s *AnnotationsStore) AddComment(eventID, comment string) error {
	return s.AddCommentWithCategory(eventID, comment, AnnotationCategoryHuman)
}

// AddCommentWithCategory adds a comment with explicit provenance.
func (s *AnnotationsStore) AddCommentWithCategory(eventID, comment, category string) error {
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return err
	}
	if category != AnnotationCategoryAgent {
		_, err = s.db.Exec(
			"INSERT INTO comments (event_id, comment, category) VALUES (?, ?, ?)",
			eventID, comment, category,
		)
		return err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureAgentMutationAllowedTx(tx, eventID); err != nil {
		return err
	}
	if _, err = tx.Exec(
		"INSERT INTO comments (event_id, comment, category) VALUES (?, ?, ?)",
		eventID, comment, category,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// AddCommentWithProvenance adds an agent comment like
// AddCommentWithProvenanceIfMissing without reporting whether it did.
func (s *AnnotationsStore) AddCommentWithProvenance(eventID, comment string, provenance AnnotationProvenance) error {
	_, err := s.AddCommentWithProvenanceIfMissing(eventID, comment, provenance)
	return err
}

// AddCommentWithProvenanceIfMissing adds an agent comment and records its run,
// scenario, seed, and relationship attribution atomically. A run comments on
// an event at most once: it returns false when the run already added the same
// comment with the same seed and parent (a repeated delivery), and
// ErrAgentAnnotationConflict without writing anything when the run already
// commented on the event with anything else.
func (s *AnnotationsStore) AddCommentWithProvenanceIfMissing(eventID, comment string, provenance AnnotationProvenance) (bool, error) {
	if err := validateAgentProvenance(provenance); err != nil {
		return false, err
	}
	if err := rejectIndividualScoreShadowMutation(provenance); err != nil {
		return false, err
	}
	payloadDigest := agentCommentPayloadDigest(comment, nil, false, "", provenance)
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if err := ensureAgentMutationAllowedTx(tx, eventID); err != nil {
		return false, err
	}
	alreadyApplied, err := activeAgentCommentForRunTx(tx, eventID, provenance.RunID, payloadDigest)
	if err != nil || alreadyApplied {
		return false, err
	}

	result, err := tx.Exec(
		"INSERT INTO comments (event_id, comment, category) VALUES (?, ?, ?)",
		eventID, comment, AnnotationCategoryAgent,
	)
	if err != nil {
		return false, err
	}
	commentID, err := result.LastInsertId()
	if err != nil {
		return false, err
	}
	if err := insertAnnotationProvenance(
		tx, "comment", &commentID, eventID, comment, AnnotationCategoryAgent, provenance,
		annotationMutation{recorded: true, created: true, payloadDigest: payloadDigest},
	); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// activeAgentCommentForRunTx checks the run's active agent comments on the
// event before the run comments on it. It returns true when one of them was
// written by the payload with this digest, and ErrAgentAnnotationConflict when
// the run commented with anything else. Comments recorded before payload
// digests existed match no payload.
func activeAgentCommentForRunTx(tx *sql.Tx, eventID, runID, payloadDigest string) (bool, error) {
	var comments, samePayload int
	err := tx.QueryRow(`
		SELECT COUNT(*), COUNT(CASE WHEN p.payload_digest = ? THEN 1 END)
		FROM annotation_provenance p
		JOIN comments c ON c.id = p.annotation_row_id
		WHERE p.annotation_type = 'comment'
		  AND p.event_id = ?
		  AND p.run_id = ?
		  AND p.reverted_at IS NULL
		  AND c.category = ?`,
		payloadDigest, eventID, strings.TrimSpace(runID), AnnotationCategoryAgent,
	).Scan(&comments, &samePayload)
	if err != nil {
		return false, fmt.Errorf("check existing agent comment: %w", err)
	}
	if samePayload > 0 {
		return true, nil
	}
	if comments > 0 {
		return false, fmt.Errorf("%w (run %q, event %q)", ErrAgentAnnotationConflict, strings.TrimSpace(runID), eventID)
	}
	return false, nil
}

// agentCommentPayloadDigest identifies what an agent comment or annotation
// bundle asks for: its comment, tags, bookmark, and seed and parent events.
// Blanks around values, tag order, and duplicate tags do not change it. The
// digest is stored with the comment's provenance and compared with later
// deliveries, so its encoding must stay stable across versions.
func agentCommentPayloadDigest(comment string, tags []string, bookmark bool, bookmarkLabel string, provenance AnnotationProvenance) string {
	sortedTags := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if _, duplicate := seen[tag]; !duplicate {
			seen[tag] = struct{}{}
			sortedTags = append(sortedTags, tag)
		}
	}
	sort.Strings(sortedTags)
	if !bookmark {
		bookmarkLabel = ""
	}
	// Marshalling strings and a boolean cannot fail.
	encoded, _ := json.Marshal(struct {
		Comment       string   `json:"comment"`
		Tags          []string `json:"tags"`
		Bookmark      bool     `json:"bookmark"`
		BookmarkLabel string   `json:"bookmark_label"`
		SeedEventID   string   `json:"seed_event_id"`
		ParentEventID string   `json:"parent_event_id"`
	}{
		Comment:       strings.TrimSpace(comment),
		Tags:          sortedTags,
		Bookmark:      bookmark,
		BookmarkLabel: strings.TrimSpace(bookmarkLabel),
		SeedEventID:   strings.TrimSpace(provenance.SeedEventID),
		ParentEventID: strings.TrimSpace(provenance.ParentEventID),
	})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// Bookmark operations

// SetBookmark bookmarks an event
func (s *AnnotationsStore) SetBookmark(eventID, label string) error {
	return s.SetBookmarkWithCategory(eventID, label, AnnotationCategoryHuman)
}

// SetBookmarkWithCategory bookmarks an event with explicit provenance.
func (s *AnnotationsStore) SetBookmarkWithCategory(eventID, label, category string) error {
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return err
	}
	if category != AnnotationCategoryAgent {
		_, err = s.db.Exec(
			`INSERT INTO bookmarks (event_id, label, category) VALUES (?, ?, ?)
			 ON CONFLICT(event_id, category) DO UPDATE SET label = excluded.label`,
			eventID, label, category,
		)
		return err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureAgentMutationAllowedTx(tx, eventID); err != nil {
		return err
	}
	if _, err = tx.Exec(
		`INSERT INTO bookmarks (event_id, label, category) VALUES (?, ?, ?)
		 ON CONFLICT(event_id, category) DO UPDATE SET label = excluded.label`,
		eventID, label, category,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// SetBookmarkWithProvenance sets an agent bookmark and records append-only
// attribution for the run that selected it.
func (s *AnnotationsStore) SetBookmarkWithProvenance(eventID, label string, provenance AnnotationProvenance) error {
	if err := validateAgentProvenance(provenance); err != nil {
		return err
	}
	if err := rejectIndividualScoreShadowMutation(provenance); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureAgentMutationAllowedTx(tx, eventID); err != nil {
		return err
	}

	previousLabel, previousExists, err := bookmarkStateTx(tx, eventID, AnnotationCategoryAgent)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(
		`INSERT INTO bookmarks (event_id, label, category) VALUES (?, ?, ?)
		 ON CONFLICT(event_id, category) DO UPDATE SET label = excluded.label`,
		eventID, label, AnnotationCategoryAgent,
	); err != nil {
		return err
	}
	if err := insertAnnotationProvenance(
		tx, "bookmark", nil, eventID, label, AnnotationCategoryAgent, provenance,
		annotationMutation{
			recorded:       true,
			created:        !previousExists,
			previousExists: previousExists,
			previousValue:  previousLabel,
		},
	); err != nil {
		return err
	}
	return tx.Commit()
}

func bookmarkStateTx(tx *sql.Tx, eventID, category string) (*string, bool, error) {
	var label string
	err := tx.QueryRow(
		"SELECT COALESCE(label, '') FROM bookmarks WHERE event_id = ? AND category = ?",
		eventID, category,
	).Scan(&label)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &label, true, nil
}

// GetBookmarks returns the human and agent bookmark records for an event.
// For agent bookmarks, Provenance contains the most recent attribution;
// callers needing every contributing run should use GetAnnotationProvenance.
func (s *AnnotationsStore) GetBookmarks(eventID string) ([]Bookmark, error) {
	rows, err := s.db.Query(`
		SELECT b.event_id, COALESCE(b.label, ''), b.category, b.created_at,
		       p.run_id, p.scenario_id, p.seed_event_id, p.relationship, p.reason, p.metadata_json
		FROM bookmarks b
		LEFT JOIN annotation_provenance p ON p.id = (
			SELECT latest.id
			FROM annotation_provenance latest
			WHERE latest.annotation_type = 'bookmark'
			  AND latest.event_id = b.event_id
			  AND latest.category = b.category
			  AND latest.value = COALESCE(b.label, '')
			  AND latest.reverted_at IS NULL
			ORDER BY latest.id DESC
			LIMIT 1
		)
		WHERE b.event_id = ?
		ORDER BY b.category`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	bookmarks := make([]Bookmark, 0, 2)
	for rows.Next() {
		var bookmark Bookmark
		var createdAt string
		var runID, scenarioID, seedEventID, relationship, reason, metadataJSON sql.NullString
		if err := rows.Scan(
			&bookmark.EventID, &bookmark.Label, &bookmark.Category, &createdAt,
			&runID, &scenarioID, &seedEventID, &relationship, &reason, &metadataJSON,
		); err != nil {
			return nil, err
		}
		bookmark.CreatedAt, err = parseSQLiteTimestamp(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse bookmark timestamp: %w", err)
		}
		bookmark.Provenance, err = scanAnnotationProvenance(
			runID.String, scenarioID.String, seedEventID, relationship, reason, metadataJSON,
		)
		if err != nil {
			return nil, err
		}
		bookmarks = append(bookmarks, bookmark)
	}
	return bookmarks, rows.Err()
}

// DeleteBookmark removes a bookmark
func (s *AnnotationsStore) DeleteBookmark(eventID string) error {
	return s.DeleteBookmarkWithCategory(eventID, AnnotationCategoryHuman)
}

// DeleteBookmarkWithCategory removes a bookmark with the given provenance.
func (s *AnnotationsStore) DeleteBookmarkWithCategory(eventID, category string) error {
	_, err := s.DeleteBookmarkWithCategoryIfPresent(eventID, category)
	return err
}

// DeleteBookmarkWithCategoryIfPresent removes a bookmark like
// DeleteBookmarkWithCategory and reports whether it did. It returns false when
// the event has no bookmark in that category.
func (s *AnnotationsStore) DeleteBookmarkWithCategoryIfPresent(eventID, category string) (bool, error) {
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.Exec("DELETE FROM bookmarks WHERE event_id = ? AND category = ?", eventID, category)
	if err != nil {
		return false, err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if category == AnnotationCategoryAgent {
		if err := closeRemovedAnnotationProvenanceTx(tx, "bookmark", eventID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return deleted > 0, nil
}

// GetEventAnnotations returns merged annotation data for an event
func (s *AnnotationsStore) GetEventAnnotations(eventID string) (*EventAnnotations, error) {
	annotations := &EventAnnotations{}

	// Get tags
	tags, err := s.GetTags(eventID)
	if err != nil {
		return nil, err
	}
	annotations.Tags = tags

	// Load bookmarks and retain the legacy merged fields.
	bookmarks, err := s.GetBookmarks(eventID)
	if err != nil {
		return nil, err
	}
	annotations.Bookmarks = bookmarks
	annotations.Bookmarked = len(bookmarks) > 0
	for _, bookmark := range bookmarks {
		annotations.BookmarkCategories = append(annotations.BookmarkCategories, bookmark.Category)
	}

	// Count comments
	var count int
	err = s.db.QueryRow(
		"SELECT COUNT(*) FROM comments WHERE event_id = ?",
		eventID,
	).Scan(&count)
	if err != nil {
		return nil, err
	}
	annotations.CommentCount = count

	return annotations, nil
}

// GetEventAnnotationsBatch returns annotations for every requested event using batched queries.
func (s *AnnotationsStore) GetEventAnnotationsBatch(eventIDs []string) (map[string]*EventAnnotations, error) {
	result := make(map[string]*EventAnnotations, len(eventIDs))
	unique := make([]string, 0, len(eventIDs))
	for _, eventID := range eventIDs {
		if eventID == "" {
			continue
		}
		if _, exists := result[eventID]; exists {
			continue
		}
		result[eventID] = &EventAnnotations{Tags: []Tag{}}
		unique = append(unique, eventID)
	}

	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]interface{}, len(chunk))
		for i, eventID := range chunk {
			args[i] = eventID
		}

		tagRows, err := s.db.Query("SELECT event_id, tag, category FROM tags WHERE event_id IN ("+placeholders+")", args...)
		if err != nil {
			return nil, err
		}
		for tagRows.Next() {
			var eventID string
			var tag Tag
			if err := tagRows.Scan(&eventID, &tag.Name, &tag.Category); err != nil {
				tagRows.Close()
				return nil, err
			}
			if tag.Category == "" {
				tag.Category = "human"
			}
			result[eventID].Tags = append(result[eventID].Tags, tag)
		}
		if err := tagRows.Err(); err != nil {
			tagRows.Close()
			return nil, err
		}
		if err := tagRows.Close(); err != nil {
			return nil, err
		}

		bookmarkRows, err := s.db.Query("SELECT event_id, category FROM bookmarks WHERE event_id IN ("+placeholders+")", args...)
		if err != nil {
			return nil, err
		}
		for bookmarkRows.Next() {
			var eventID string
			var category string
			if err := bookmarkRows.Scan(&eventID, &category); err != nil {
				bookmarkRows.Close()
				return nil, err
			}
			result[eventID].Bookmarked = true
			result[eventID].BookmarkCategories = append(result[eventID].BookmarkCategories, category)
		}
		if err := bookmarkRows.Err(); err != nil {
			bookmarkRows.Close()
			return nil, err
		}
		if err := bookmarkRows.Close(); err != nil {
			return nil, err
		}

		commentRows, err := s.db.Query("SELECT event_id, COUNT(*) FROM comments WHERE event_id IN ("+placeholders+") GROUP BY event_id", args...)
		if err != nil {
			return nil, err
		}
		for commentRows.Next() {
			var eventID string
			var count int
			if err := commentRows.Scan(&eventID, &count); err != nil {
				commentRows.Close()
				return nil, err
			}
			result[eventID].CommentCount = count
		}
		if err := commentRows.Err(); err != nil {
			commentRows.Close()
			return nil, err
		}
		if err := commentRows.Close(); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// GetEventAnnotationsFullBatch returns the annotation content needed by the
// case view. The normal event list deliberately uses GetEventAnnotationsBatch
// so it does not transfer every comment and bookmark label for table rows.
func (s *AnnotationsStore) GetEventAnnotationsFullBatch(eventIDs []string) (map[string]*EventAnnotations, error) {
	result, err := s.GetEventAnnotationsBatch(eventIDs)
	if err != nil {
		return nil, err
	}

	unique := make([]string, 0, len(result))
	for eventID := range result {
		unique = append(unique, eventID)
	}

	const chunkSize = 500
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]
		placeholders := strings.TrimRight(strings.Repeat("?,", len(chunk)), ",")
		args := make([]interface{}, len(chunk))
		for i, eventID := range chunk {
			args[i] = eventID
		}

		bookmarkRows, err := s.db.Query(
			"SELECT event_id, COALESCE(label, ''), category, created_at FROM bookmarks WHERE event_id IN ("+placeholders+") ORDER BY created_at, category",
			args...,
		)
		if err != nil {
			return nil, err
		}
		for bookmarkRows.Next() {
			var bookmark Bookmark
			var createdAt string
			if err := bookmarkRows.Scan(
				&bookmark.EventID, &bookmark.Label, &bookmark.Category, &createdAt,
			); err != nil {
				bookmarkRows.Close()
				return nil, err
			}
			bookmark.CreatedAt, err = parseSQLiteTimestamp(createdAt)
			if err != nil {
				bookmarkRows.Close()
				return nil, fmt.Errorf("parse bookmark timestamp: %w", err)
			}
			result[bookmark.EventID].Bookmarks = append(
				result[bookmark.EventID].Bookmarks,
				bookmark,
			)
		}
		if err := bookmarkRows.Err(); err != nil {
			bookmarkRows.Close()
			return nil, err
		}
		if err := bookmarkRows.Close(); err != nil {
			return nil, err
		}

		commentRows, err := s.db.Query(
			`SELECT c.id, c.event_id, c.comment, c.category, c.created_at,
			        p.run_id, p.scenario_id, p.seed_event_id, p.relationship, p.reason, p.metadata_json
			 FROM comments c
			 LEFT JOIN annotation_provenance p ON p.id = (
				 SELECT latest.id
				 FROM annotation_provenance latest
				 WHERE latest.annotation_type = 'comment'
				   AND latest.annotation_row_id = c.id
				   AND latest.reverted_at IS NULL
				 ORDER BY latest.id DESC
				 LIMIT 1
			 )
			 WHERE c.event_id IN (`+placeholders+`)
			 ORDER BY c.created_at, c.id`,
			args...,
		)
		if err != nil {
			return nil, err
		}
		for commentRows.Next() {
			var comment Comment
			var createdAt string
			var runID, scenarioID, seedEventID, relationship, reason, metadataJSON sql.NullString
			if err := commentRows.Scan(
				&comment.ID, &comment.EventID, &comment.Comment, &comment.Category, &createdAt,
				&runID, &scenarioID, &seedEventID, &relationship, &reason, &metadataJSON,
			); err != nil {
				commentRows.Close()
				return nil, err
			}
			comment.CreatedAt, err = parseSQLiteTimestamp(createdAt)
			if err != nil {
				commentRows.Close()
				return nil, fmt.Errorf("parse comment timestamp: %w", err)
			}
			comment.Provenance, err = scanAnnotationProvenance(
				runID.String, scenarioID.String, seedEventID, relationship, reason, metadataJSON,
			)
			if err != nil {
				commentRows.Close()
				return nil, err
			}
			result[comment.EventID].Comments = append(
				result[comment.EventID].Comments,
				comment,
			)
		}
		if err := commentRows.Err(); err != nil {
			commentRows.Close()
			return nil, err
		}
		if err := commentRows.Close(); err != nil {
			return nil, err
		}
	}

	return result, nil
}

func (s *AnnotationsStore) SelectionExists(selectionID int64) (bool, error) {
	var exists bool
	err := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM selections WHERE id = ?)", selectionID).Scan(&exists)
	return exists, err
}

// Selection operations

// ListSelections returns all selections
func (s *AnnotationsStore) ListSelections() ([]Selection, error) {
	rows, err := s.db.Query("SELECT id, name, created_at FROM selections ORDER BY created_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var selections []Selection
	for rows.Next() {
		var sel Selection
		var createdAt string
		if err := rows.Scan(&sel.ID, &sel.Name, &createdAt); err != nil {
			return nil, err
		}
		sel.CreatedAt, err = parseSQLiteTimestamp(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse selection timestamp: %w", err)
		}
		selections = append(selections, sel)
	}
	return selections, rows.Err()
}

// CreateSelection creates a new selection
func (s *AnnotationsStore) CreateSelection(name string) (int64, error) {
	result, err := s.db.Exec("INSERT INTO selections (name) VALUES (?)", name)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// GetSelectionEvents returns all event IDs in a selection
func (s *AnnotationsStore) GetSelectionEvents(selectionID int64) ([]string, error) {
	rows, err := s.db.Query(
		"SELECT event_id FROM selection_events WHERE selection_id = ?",
		selectionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var eventIDs []string
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			return nil, err
		}
		eventIDs = append(eventIDs, eventID)
	}
	return eventIDs, rows.Err()
}

// AddToSelection adds an event to a selection
func (s *AnnotationsStore) AddToSelection(selectionID int64, eventID string) error {
	_, err := s.AddToSelectionIfMissing(selectionID, eventID)
	return err
}

// AddToSelectionIfMissing adds an event to a selection like AddToSelection and
// reports whether it did. It returns false when the event is already a member.
func (s *AnnotationsStore) AddToSelectionIfMissing(selectionID int64, eventID string) (bool, error) {
	result, err := s.db.Exec(
		"INSERT OR IGNORE INTO selection_events (selection_id, event_id) VALUES (?, ?)",
		selectionID, eventID,
	)
	if err != nil {
		return false, err
	}
	inserted, err := result.RowsAffected()
	return inserted > 0, err
}

// RemoveFromSelection removes an event from a selection
func (s *AnnotationsStore) RemoveFromSelection(selectionID int64, eventID string) error {
	_, err := s.RemoveFromSelectionIfPresent(selectionID, eventID)
	return err
}

// RemoveFromSelectionIfPresent removes an event from a selection like
// RemoveFromSelection and reports whether it did. It returns false when the
// event is not a member.
func (s *AnnotationsStore) RemoveFromSelectionIfPresent(selectionID int64, eventID string) (bool, error) {
	result, err := s.db.Exec(
		"DELETE FROM selection_events WHERE selection_id = ? AND event_id = ?",
		selectionID, eventID,
	)
	if err != nil {
		return false, err
	}
	deleted, err := result.RowsAffected()
	return deleted > 0, err
}

// GetEventIDsByTags returns event IDs that have the specified tags
// tagLogic can be "or" (any of the tags) or "and" (all of the tags)
// Blank and repeated tags are ignored.
func (s *AnnotationsStore) GetEventIDsByTags(tags []string, tagLogic string) ([]string, error) {
	tags = distinctNonBlankTags(tags)
	if len(tags) == 0 {
		return nil, nil
	}

	var query string
	args := make([]interface{}, len(tags))
	for i, tag := range tags {
		args[i] = tag
	}

	if tagLogic == "and" {
		// AND logic: event must have ALL specified tags
		// Find events that have exactly N matching tags (where N is the number of requested tags)
		placeholders := ""
		for i := range tags {
			if i > 0 {
				placeholders += ","
			}
			placeholders += "?"
		}
		query = `
			SELECT event_id 
			FROM tags 
			WHERE tag IN (` + placeholders + `)
			GROUP BY event_id 
			HAVING COUNT(DISTINCT tag) = ?
		`
		args = append(args, len(tags))
	} else {
		// OR logic: event must have ANY of the specified tags
		placeholders := ""
		for i := range tags {
			if i > 0 {
				placeholders += ","
			}
			placeholders += "?"
		}
		query = `
			SELECT DISTINCT event_id 
			FROM tags 
			WHERE tag IN (` + placeholders + `)
		`
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var eventIDs []string
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			return nil, err
		}
		eventIDs = append(eventIDs, eventID)
	}
	return eventIDs, rows.Err()
}

// distinctNonBlankTags drops blank and repeated entries from a tag filter.
// Without this the AND query, which requires COUNT(DISTINCT tag) to equal the
// number of tags, can never match a filter that repeats a tag or carries a
// blank entry. Tags are compared exactly, as stored, so a tag saved with
// surrounding spaces stays findable.
func distinctNonBlankTags(tags []string) []string {
	distinct := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		if strings.TrimSpace(tag) == "" {
			continue
		}
		if _, duplicate := seen[tag]; duplicate {
			continue
		}
		seen[tag] = struct{}{}
		distinct = append(distinct, tag)
	}
	return distinct
}

func (s *AnnotationsStore) getEventIDsByAnnotationCategories(table string, categories []string) ([]string, error) {
	query := "SELECT DISTINCT event_id FROM " + table
	args := make([]interface{}, 0, len(categories))
	if len(categories) > 0 {
		placeholders := make([]string, 0, len(categories))
		seen := make(map[string]bool, len(categories))
		for _, category := range categories {
			normalized, err := normalizeAnnotationCategory(category)
			if err != nil {
				return nil, err
			}
			if seen[normalized] {
				continue
			}
			seen[normalized] = true
			placeholders = append(placeholders, "?")
			args = append(args, normalized)
		}
		query += " WHERE category IN (" + strings.Join(placeholders, ",") + ")"
	}

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var eventIDs []string
	for rows.Next() {
		var eventID string
		if err := rows.Scan(&eventID); err != nil {
			return nil, err
		}
		eventIDs = append(eventIDs, eventID)
	}
	return eventIDs, rows.Err()
}

// GetBookmarkedEventIDs returns all bookmarked event IDs.
func (s *AnnotationsStore) GetBookmarkedEventIDs() ([]string, error) {
	return s.GetBookmarkedEventIDsByCategories(nil)
}

// GetBookmarkedEventIDsByCategories returns bookmarked event IDs matching either category.
func (s *AnnotationsStore) GetBookmarkedEventIDsByCategories(categories []string) ([]string, error) {
	return s.getEventIDsByAnnotationCategories("bookmarks", categories)
}

// GetTaggedEventIDs returns all event IDs that have at least one tag.
func (s *AnnotationsStore) GetTaggedEventIDs() ([]string, error) {
	return s.GetTaggedEventIDsByCategories(nil)
}

// GetTaggedEventIDsByCategories returns tagged event IDs matching either category.
func (s *AnnotationsStore) GetTaggedEventIDsByCategories(categories []string) ([]string, error) {
	return s.getEventIDsByAnnotationCategories("tags", categories)
}

// GetCommentedEventIDs returns all event IDs that have at least one comment.
func (s *AnnotationsStore) GetCommentedEventIDs() ([]string, error) {
	return s.GetCommentedEventIDsByCategories(nil)
}

// GetCommentedEventIDsByCategories returns commented event IDs matching either category.
func (s *AnnotationsStore) GetCommentedEventIDsByCategories(categories []string) ([]string, error) {
	return s.getEventIDsByAnnotationCategories("comments", categories)
}

// RevertAgentAnnotations removes the current case annotations attributable to
// one run and marks that run's assessments reverted while retaining audit
// history. Tags shared with another active run remain visible, and bookmarks
// fall back to the latest non-reverted agent value. Removing an agent tag or
// bookmark directly ends every run's claim on it, so no revert restores it.
// A tag or bookmark whose records cannot tell whether a run created it is
// counted as skipped and left as it is, together with the run's claim on it.
func (s *AnnotationsStore) RevertAgentAnnotations(runID string) (AgentAnnotationRevertResult, error) {
	runID = strings.TrimSpace(runID)
	result := AgentAnnotationRevertResult{RunID: runID}
	if runID == "" {
		return result, fmt.Errorf("run_id is required")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	type annotationKey struct {
		eventID  string
		value    string
		category string
	}

	tagRows, err := tx.Query(`
		SELECT DISTINCT event_id, value, category
		FROM annotation_provenance
		WHERE run_id = ? AND annotation_type = 'tag' AND reverted_at IS NULL`, runID)
	if err != nil {
		return result, err
	}
	tagKeys := make([]annotationKey, 0)
	for tagRows.Next() {
		var key annotationKey
		if err := tagRows.Scan(&key.eventID, &key.value, &key.category); err != nil {
			tagRows.Close()
			return result, err
		}
		tagKeys = append(tagKeys, key)
	}
	if err := tagRows.Err(); err != nil {
		tagRows.Close()
		return result, err
	}
	if err := tagRows.Close(); err != nil {
		return result, err
	}

	skippedTagKeys := make([]annotationKey, 0)
	for _, key := range tagKeys {
		var otherActive bool
		if err := tx.QueryRow(`
			SELECT EXISTS(
				SELECT 1 FROM annotation_provenance
				WHERE annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ?
				  AND run_id <> ? AND reverted_at IS NULL
			)`, key.eventID, key.value, key.category, runID).Scan(&otherActive); err != nil {
			return result, err
		}
		if otherActive {
			result.TagsPreserved++
			continue
		}

		var mutationRecorded, provenanceCreated bool
		if err := tx.QueryRow(`
			SELECT COALESCE(MAX(mutation_recorded), 0),
			       COALESCE(MAX(CASE WHEN mutation_recorded = 1 AND mutation_created = 1 THEN 1 ELSE 0 END), 0)
			FROM annotation_provenance
			WHERE annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ?`,
			key.eventID, key.value, key.category,
		).Scan(&mutationRecorded, &provenanceCreated); err != nil {
			return result, err
		}
		if !provenanceCreated {
			result.TagsPreserved++
			if !mutationRecorded {
				result.Skipped++
				skippedTagKeys = append(skippedTagKeys, key)
			}
			continue
		}
		deleteResult, err := tx.Exec(
			"DELETE FROM tags WHERE event_id = ? AND tag = ? AND category = ?",
			key.eventID, key.value, key.category,
		)
		if err != nil {
			return result, err
		}
		removed, err := deleteResult.RowsAffected()
		if err != nil {
			return result, err
		}
		result.TagsRemoved += int(removed)
	}

	commentRows, err := tx.Query(`
		SELECT DISTINCT annotation_row_id
		FROM annotation_provenance
		WHERE run_id = ? AND annotation_type = 'comment'
		  AND annotation_row_id IS NOT NULL AND reverted_at IS NULL`, runID)
	if err != nil {
		return result, err
	}
	commentIDs := make([]int64, 0)
	for commentRows.Next() {
		var commentID int64
		if err := commentRows.Scan(&commentID); err != nil {
			commentRows.Close()
			return result, err
		}
		commentIDs = append(commentIDs, commentID)
	}
	if err := commentRows.Err(); err != nil {
		commentRows.Close()
		return result, err
	}
	if err := commentRows.Close(); err != nil {
		return result, err
	}
	for _, commentID := range commentIDs {
		deleteResult, err := tx.Exec(
			"DELETE FROM comments WHERE id = ? AND category = ?",
			commentID, AnnotationCategoryAgent,
		)
		if err != nil {
			return result, err
		}
		removed, err := deleteResult.RowsAffected()
		if err != nil {
			return result, err
		}
		result.CommentsRemoved += int(removed)
	}

	bookmarkRows, err := tx.Query(`
		SELECT DISTINCT event_id, category
		FROM annotation_provenance
		WHERE run_id = ? AND annotation_type = 'bookmark' AND reverted_at IS NULL`, runID)
	if err != nil {
		return result, err
	}
	bookmarkKeys := make([]annotationKey, 0)
	skippedBookmarkKeys := make([]annotationKey, 0)
	for bookmarkRows.Next() {
		var key annotationKey
		if err := bookmarkRows.Scan(&key.eventID, &key.category); err != nil {
			bookmarkRows.Close()
			return result, err
		}
		bookmarkKeys = append(bookmarkKeys, key)
	}
	if err := bookmarkRows.Err(); err != nil {
		bookmarkRows.Close()
		return result, err
	}
	if err := bookmarkRows.Close(); err != nil {
		return result, err
	}

	for _, key := range bookmarkKeys {
		var currentValue string
		if err := tx.QueryRow(
			"SELECT COALESCE(label, '') FROM bookmarks WHERE event_id = ? AND category = ?",
			key.eventID, key.category,
		).Scan(&currentValue); err != nil {
			if err == sql.ErrNoRows {
				continue
			}
			return result, err
		}

		var latestRunID, latestValue string
		if err := tx.QueryRow(`
			SELECT run_id, value FROM annotation_provenance
			WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
			  AND reverted_at IS NULL
			ORDER BY id DESC LIMIT 1`, key.eventID, key.category,
		).Scan(&latestRunID, &latestValue); err != nil {
			if err == sql.ErrNoRows {
				result.BookmarksPreserved++
				continue
			}
			return result, err
		}
		if latestRunID != runID || currentValue != latestValue {
			result.BookmarksPreserved++
			continue
		}

		var fallbackValue string
		fallbackErr := tx.QueryRow(`
			SELECT value FROM annotation_provenance
			WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
			  AND run_id <> ? AND reverted_at IS NULL
			ORDER BY id DESC LIMIT 1`, key.eventID, key.category, runID,
		).Scan(&fallbackValue)
		if fallbackErr == nil {
			if _, err := tx.Exec(
				"UPDATE bookmarks SET label = ? WHERE event_id = ? AND category = ?",
				fallbackValue, key.eventID, key.category,
			); err != nil {
				return result, err
			}
			result.BookmarksRestored++
			continue
		}
		if fallbackErr != sql.ErrNoRows {
			return result, fallbackErr
		}

		// The baseline is the state before the first recorded change since a
		// record last created the bookmark. Older records describe a bookmark
		// that was removed before it was created again.
		var previousExists bool
		var previousValue sql.NullString
		baselineErr := tx.QueryRow(`
			SELECT previous_exists, previous_value
			FROM annotation_provenance
			WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
			  AND mutation_recorded = 1
			  AND id >= COALESCE((
				SELECT MAX(id) FROM annotation_provenance
				WHERE annotation_type = 'bookmark' AND event_id = ? AND category = ?
				  AND mutation_recorded = 1 AND mutation_created = 1
			  ), 0)
			ORDER BY id ASC LIMIT 1`, key.eventID, key.category, key.eventID, key.category,
		).Scan(&previousExists, &previousValue)
		if baselineErr == sql.ErrNoRows {
			result.BookmarksPreserved++
			result.Skipped++
			skippedBookmarkKeys = append(skippedBookmarkKeys, key)
			continue
		}
		if baselineErr != nil {
			return result, baselineErr
		}
		if previousExists {
			if _, err := tx.Exec(
				"UPDATE bookmarks SET label = ? WHERE event_id = ? AND category = ?",
				previousValue.String, key.eventID, key.category,
			); err != nil {
				return result, err
			}
			result.BookmarksRestored++
		} else {
			deleteResult, err := tx.Exec(
				"DELETE FROM bookmarks WHERE event_id = ? AND category = ?",
				key.eventID, key.category,
			)
			if err != nil {
				return result, err
			}
			removed, err := deleteResult.RowsAffected()
			if err != nil {
				return result, err
			}
			result.BookmarksRemoved += int(removed)
		}
	}

	revertedAt := time.Now().UTC().Format(time.RFC3339)
	assessmentResult, err := tx.Exec(
		"UPDATE ai_assessments SET reverted_at = ? WHERE run_id = ? AND reverted_at IS NULL",
		revertedAt, runID,
	)
	if err != nil {
		return result, err
	}
	assessmentsReverted, err := assessmentResult.RowsAffected()
	if err != nil {
		return result, err
	}
	result.AssessmentsReverted = int(assessmentsReverted)

	if _, err := tx.Exec(
		"UPDATE annotation_provenance SET reverted_at = ? WHERE run_id = ? AND reverted_at IS NULL",
		revertedAt, runID,
	); err != nil {
		return result, err
	}
	// A skipped tag or bookmark is left as it is, including the run's claim.
	for _, key := range skippedTagKeys {
		if _, err := tx.Exec(`
			UPDATE annotation_provenance SET reverted_at = NULL
			WHERE run_id = ? AND annotation_type = 'tag' AND event_id = ? AND value = ? AND category = ?`,
			runID, key.eventID, key.value, key.category,
		); err != nil {
			return result, err
		}
	}
	for _, key := range skippedBookmarkKeys {
		if _, err := tx.Exec(`
			UPDATE annotation_provenance SET reverted_at = NULL
			WHERE run_id = ? AND annotation_type = 'bookmark' AND event_id = ? AND category = ?`,
			runID, key.eventID, key.category,
		); err != nil {
			return result, err
		}
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}

// GetAnnotationProvenance returns append-only agent attribution records. This
// is the authoritative read path when multiple runs or scenarios annotate the
// same logical tag or bookmark. Empty filter fields match all records.
func (s *AnnotationsStore) GetAnnotationProvenance(filter AnnotationProvenanceFilter) ([]AnnotationProvenanceRecord, error) {
	query := `
		SELECT p.id, p.annotation_type, p.annotation_row_id, p.event_id, p.value, p.category,
		       p.run_id, p.scenario_id, p.seed_event_id, p.relationship, p.reason, p.metadata_json,
		       p.created_at, p.reverted_at
		FROM annotation_provenance p`
	conditions := make([]string, 0, 6)
	args := make([]any, 0, 6)
	if filter.RunID != "" {
		conditions = append(conditions, "p.run_id = ?")
		args = append(args, filter.RunID)
	}
	if filter.ScenarioID != "" {
		conditions = append(conditions, "p.scenario_id = ?")
		args = append(args, filter.ScenarioID)
	}
	if filter.SeedEventID != "" {
		conditions = append(conditions, "p.seed_event_id = ?")
		args = append(args, filter.SeedEventID)
	}
	if filter.EventID != "" {
		conditions = append(conditions, "p.event_id = ?")
		args = append(args, filter.EventID)
	}
	if filter.AnnotationType != "" {
		switch filter.AnnotationType {
		case "tag", "comment", "bookmark":
		default:
			return nil, fmt.Errorf("annotation type must be tag, comment, or bookmark")
		}
		conditions = append(conditions, "p.annotation_type = ?")
		args = append(args, filter.AnnotationType)
	}
	if filter.CurrentOnly {
		conditions = append(conditions, `p.reverted_at IS NULL AND (
			(p.annotation_type = 'tag' AND EXISTS (
				SELECT 1 FROM tags t
				WHERE t.event_id = p.event_id AND t.tag = p.value AND t.category = p.category
			)) OR
			(p.annotation_type = 'comment' AND EXISTS (
				SELECT 1 FROM comments c
				WHERE c.id = p.annotation_row_id AND c.event_id = p.event_id
				  AND c.comment = p.value AND c.category = p.category
			)) OR
			(p.annotation_type = 'bookmark' AND EXISTS (
				SELECT 1 FROM bookmarks b
				WHERE b.event_id = p.event_id AND b.category = p.category
				  AND COALESCE(b.label, '') = p.value
			))
		)`)
	}
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 1000
	}
	if limit > 10000 {
		limit = 10000
	}
	query += " ORDER BY p.id ASC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	records := make([]AnnotationProvenanceRecord, 0)
	for rows.Next() {
		var record AnnotationProvenanceRecord
		var annotationRowID sql.NullInt64
		var runID, scenarioID string
		var seedEventID, relationship, reason, metadataJSON sql.NullString
		var createdAt string
		var revertedAt sql.NullString
		if err := rows.Scan(
			&record.ID, &record.AnnotationType, &annotationRowID, &record.EventID,
			&record.Value, &record.Category, &runID, &scenarioID, &seedEventID,
			&relationship, &reason, &metadataJSON, &createdAt, &revertedAt,
		); err != nil {
			return nil, err
		}
		if annotationRowID.Valid {
			value := annotationRowID.Int64
			record.AnnotationRowID = &value
		}
		provenance, err := scanAnnotationProvenance(
			runID, scenarioID, seedEventID, relationship, reason, metadataJSON,
		)
		if err != nil {
			return nil, err
		}
		if provenance == nil {
			return nil, fmt.Errorf("annotation provenance record %d has incomplete attribution", record.ID)
		}
		record.Provenance = *provenance
		record.CreatedAt, err = parseSQLiteTimestamp(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse annotation provenance timestamp: %w", err)
		}
		if revertedAt.Valid {
			reverted, err := parseSQLiteTimestamp(revertedAt.String)
			if err != nil {
				return nil, fmt.Errorf("parse reverted annotation provenance timestamp: %w", err)
			}
			record.RevertedAt = &reverted
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// Exclusion filter operations

// GetExclusionFilters returns all exclusion filters
func (s *AnnotationsStore) GetExclusionFilters() ([]ExclusionFilter, error) {
	rows, err := s.db.Query(
		"SELECT id, pattern, filter_type, created_at FROM exclusion_filters ORDER BY created_at DESC",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var filters []ExclusionFilter
	for rows.Next() {
		var f ExclusionFilter
		var createdAt string
		if err := rows.Scan(&f.ID, &f.Pattern, &f.FilterType, &createdAt); err != nil {
			return nil, err
		}
		f.CreatedAt, err = parseSQLiteTimestamp(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse exclusion filter timestamp: %w", err)
		}
		filters = append(filters, f)
	}
	return filters, rows.Err()
}

// AddExclusionFilter adds a new exclusion filter pattern and returns its ID. A
// pattern that is already saved is left unchanged and its existing ID returned;
// the boolean reports whether this call created the filter.
func (s *AnnotationsStore) AddExclusionFilter(pattern, filterType string) (int64, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(
		`INSERT INTO exclusion_filters (pattern, filter_type) VALUES (?, ?)
		 ON CONFLICT(pattern) DO NOTHING`,
		pattern, filterType,
	)
	if err != nil {
		return 0, false, err
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	// An ignored insert reports the connection's previous insert as its row ID,
	// so look the saved filter up by its unique pattern instead.
	var id int64
	if err := tx.QueryRow(
		"SELECT id FROM exclusion_filters WHERE pattern = ?", pattern,
	).Scan(&id); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return id, inserted > 0, nil
}

// RemoveExclusionFilter removes an exclusion filter by ID
func (s *AnnotationsStore) RemoveExclusionFilter(id int64) error {
	_, err := s.RemoveExclusionFilterIfPresent(id)
	return err
}

// RemoveExclusionFilterIfPresent removes an exclusion filter like
// RemoveExclusionFilter and reports whether it did. It returns false when no
// filter has that ID.
func (s *AnnotationsStore) RemoveExclusionFilterIfPresent(id int64) (bool, error) {
	result, err := s.db.Exec("DELETE FROM exclusion_filters WHERE id = ?", id)
	if err != nil {
		return false, err
	}
	deleted, err := result.RowsAffected()
	return deleted > 0, err
}

// GetExclusionPatterns returns just the patterns (for use in queries)
func (s *AnnotationsStore) GetExclusionPatterns() ([]string, error) {
	rows, err := s.db.Query("SELECT pattern FROM exclusion_filters")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var patterns []string
	for rows.Next() {
		var pattern string
		if err := rows.Scan(&pattern); err != nil {
			return nil, err
		}
		patterns = append(patterns, pattern)
	}
	return patterns, rows.Err()
}

// Close closes the database connection
func (s *AnnotationsStore) Close() error {
	return s.db.Close()
}
