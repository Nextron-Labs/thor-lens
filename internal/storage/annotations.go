package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog/log"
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
// all values; Limit defaults to 1000 and is capped at 10,000. Records come in
// ID order, so passing the last ID returned as AfterID reads the next ones.
type AnnotationProvenanceFilter struct {
	RunID          string
	ScenarioID     string
	SeedEventID    string
	EventID        string
	AnnotationType string
	CurrentOnly    bool
	AfterID        int64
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
	ID      int64  `json:"id"`
	Pattern string `json:"pattern"`
	// FilterType is "entity" or "path": whether the web UI took the pattern
	// from an event's entity or from its folder. Both types match the same
	// way.
	FilterType string    `json:"filter_type"`
	CreatedAt  time.Time `json:"created_at"`
	// Origin is ExclusionOriginAnalyst, ExclusionOriginAgent, or
	// ExclusionOriginUnknown for a filter saved before THOR Lens recorded
	// who saved it, which counts as the analyst's.
	Origin string `json:"origin"`
	// Client is ExclusionClientWeb or the name the MCP client gave; it is
	// empty when that is not known. RunID and ScenarioID are the run
	// provenance an agent gave.
	Client     string `json:"client,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	ScenarioID string `json:"scenario_id,omitempty"`
}

// Who saved an exclusion filter, and where the analyst saved it.
const (
	ExclusionOriginAnalyst = "analyst"
	ExclusionOriginAgent   = "agent"
	ExclusionOriginUnknown = "unknown"
	ExclusionClientWeb     = "web"
)

// ExclusionFilterOrigin records who saves an exclusion filter: Origin is
// ExclusionOriginAnalyst or ExclusionOriginAgent, and only an agent gives a
// run, with both RunID and ScenarioID.
type ExclusionFilterOrigin struct {
	Origin     string
	Client     string
	RunID      string
	ScenarioID string
}

// ExclusionFilterOwnerError refuses an agent's removal of an exclusion filter
// that the analyst saved, or whose origin was not recorded (Origin is then
// ExclusionOriginUnknown).
type ExclusionFilterOwnerError struct {
	ID     int64
	Origin string
}

func (e *ExclusionFilterOwnerError) Error() string {
	if e.Origin == ExclusionOriginUnknown {
		return fmt.Sprintf("exclusion filter %d counts as the analyst's: it was saved before THOR Lens recorded who saves a filter, so its origin was not recorded", e.ID)
	}
	return fmt.Sprintf("exclusion filter %d was saved by the analyst", e.ID)
}

// AnnotationsStore manages the SQLite sidecar for mutable annotations
type AnnotationsStore struct {
	db *sql.DB
	// staleSchemaVersion is the schema version of a database on read-only
	// storage that this build could not upgrade, and 0 when the database has
	// this build's schema. A read that needs a column added after it checks
	// schemaAtLeast.
	staleSchemaVersion int
}

// schemaAtLeast reports whether the database has the schema of version, so
// that a read may name the columns that version added. Only a database on
// read-only storage can be older than this build (see
// oldestReadableAnnotationVersion).
func (s *AnnotationsStore) schemaAtLeast(version int) bool {
	return s.staleSchemaVersion == 0 || s.staleSchemaVersion >= version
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
	// synchronous=FULL syncs the write-ahead log at every commit, so that a
	// saved annotation survives a crash of the operating system or a power
	// loss; go-sqlite3's default for WAL, NORMAL, syncs only at checkpoints.
	// It costs about 0.06 ms per write on an SSD.
	db, err := sql.Open("sqlite3", sqliteDSN(dbPath, "_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate&_synchronous=FULL"))
	if err != nil {
		return nil, err
	}

	store := &AnnotationsStore{db: db}
	if err := store.migrate(caseDir); err != nil {
		db.Close()
		return nil, err
	}

	return store, nil
}

// annotationMigrations upgrade the annotations database one schema version at
// a time: annotationMigrations[v] takes a database from PRAGMA user_version v
// to v+1. Pending migrations run in one transaction that also records the new
// version, so a failed upgrade leaves the database as it was. Every schema
// change appends a migration; a migration that has shipped is never edited,
// because analysts' databases already ran it.
var annotationMigrations = []func(*sql.Tx) error{
	migrateUnversionedAnnotations,            // to version 1
	migrateCaseVerdicts,                      // to version 2
	migrateExclusionOriginAndCommentDeletion, // to version 3
	migrateTagMerges,                         // to version 4
	migrateMutedReasons,                      // to version 5
	migrateMutedReasonHosts,                  // to version 6
}

// oldestReadableAnnotationVersion is the oldest schema version this build
// reads when it cannot upgrade the database because the case is on read-only
// storage. Version 2 only lets the disposition tables take the confirmed
// status, which matters to writes alone, and SQLite refuses every write to
// such a database anyway. Version 3 adds columns that reads name: the origin
// of exclusion filters and the deletion time of comments. A read of them
// checks schemaAtLeast(3) and, on an older database, reads every filter as
// one whose origin was not recorded and every comment as live, which is all
// such a database can hold. Version 4 adds the tag_merges table, which only a
// tag merge and its Undo use, and SQLite refuses both on such a database.
// Version 5 adds the muted reasons and the case settings; a read of them
// checks schemaAtLeast(5), and an older database has neither. Version 6 gives
// a muted reason a host; a read of it checks schemaAtLeast(6) and, on a
// version 5 database, reads every reason as muted in the whole case.
//
// A build older than a database's version refuses it
// (annotationSchemaTooNewError) instead of writing to it.
const oldestReadableAnnotationVersion = 1

// migrate brings the database to the schema version of this build. Opening a
// current database reads its schema version and runs closeStaleAgentProvenance,
// which writes only when an older release left stale provenance. Upgrading a
// database that holds tables first keeps a copy of it in caseDir, for a return
// to the older build; without the copy the upgrade fails and changes nothing.
func (s *AnnotationsStore) migrate(caseDir string) error {
	version, err := readAnnotationSchemaVersion(s.db)
	if err != nil {
		return err
	}
	if version == len(annotationMigrations) {
		return closeStaleAgentProvenance(s.db)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("upgrade annotations schema: %w", err)
	}
	defer tx.Rollback()
	// Another process may have upgraded the database while this one waited
	// for the write lock.
	version, err = readAnnotationSchemaVersion(tx)
	if err != nil {
		return err
	}
	from, backup := version, ""
	if version < len(annotationMigrations) {
		existing, err := hasTables(tx)
		if err != nil {
			return fmt.Errorf("upgrade annotations schema: %w", err)
		}
		for ; version < len(annotationMigrations); version++ {
			if err := annotationMigrations[version](tx); err != nil {
				if isReadOnlyDatabase(err) && version >= oldestReadableAnnotationVersion {
					_ = tx.Rollback()
					// The migrations before this one ran without writing, so
					// the database has the schema of this version.
					s.staleSchemaVersion = version
					log.Warn().Int("schema_version", version).
						Msg("Opened a read-only annotations.sqlite without upgrading its schema; the next writable opening upgrades it")
					return closeStaleAgentProvenance(s.db)
				}
				return fmt.Errorf("upgrade annotations schema to version %d: %w", version+1, err)
			}
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
			if !isReadOnlyDatabase(err) {
				return fmt.Errorf("record annotations schema version %d: %w", version, err)
			}
			// SQLite refuses every write to a read-only file or folder, so the
			// migrations that just ran changed nothing: the database already has
			// this schema and only cannot record its version. Keep a case on
			// read-only storage viewable; the next writable opening records it.
			// A lock timeout does not count: it fails the Begin, before the
			// migrations could show that nothing needs changing.
			_ = tx.Rollback()
			log.Warn().Int("schema_version", version).
				Msg("Opened a read-only annotations.sqlite without recording its schema version; the next writable opening records it")
			return closeStaleAgentProvenance(s.db)
		}
		if existing {
			if backup, err = backupAnnotationsBeforeUpgrade(s.db, caseDir, from); err != nil {
				return fmt.Errorf("back up annotations.sqlite before the upgrade of its schema: %w", err)
			}
		}
	}
	committed := false
	defer func() {
		if backup != "" && !committed {
			_ = os.Remove(backup) // the database is as it was
		}
	}()
	if err := closeStaleAgentProvenance(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("upgrade annotations schema: %w", err)
	}
	committed = true
	if backup != "" {
		log.Info().Int("from_version", from).Int("to_version", version).Str("backup", backup).
			Msg("Upgraded annotations.sqlite; older THOR Lens versions refuse this case now, the backup keeps the file as it was")
	}
	return nil
}

// readAnnotationSchemaVersion reads the schema version of the database and
// refuses one this build cannot open. A newer build may have changed the
// schema in ways this one does not know, so writing to its database could
// lose or corrupt data.
func readAnnotationSchemaVersion(db sqlExecutor) (int, error) {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("read annotations schema version: %w", err)
	}
	if version < 0 || version > len(annotationMigrations) {
		return 0, &annotationSchemaTooNewError{version: version, supported: len(annotationMigrations)}
	}
	return version, nil
}

// annotationSchemaTooNewError refuses a database with a schema this build does
// not know. Its text tells the analyst what to do (see FailureReason).
type annotationSchemaTooNewError struct {
	version, supported int
}

func (e *annotationSchemaTooNewError) Error() string {
	return fmt.Sprintf(
		"annotations.sqlite has schema version %d, but this THOR Lens build supports versions 0 to %d: open the case with the newer THOR Lens build that wrote it",
		e.version, e.supported,
	)
}

// isReadOnlyDatabase reports whether err is SQLite refusing to write a
// database it can only read.
func isReadOnlyDatabase(err error) bool {
	var sqliteErr sqlite3.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code == sqlite3.ErrReadonly
}

// sqlExecutor is the part of *sql.DB and *sql.Tx the schema checks use.
type sqlExecutor interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

// The version 1 tables an upgrade rebuilds to change their primary key. Like
// every part of a shipped migration, they are never edited.
const (
	tagsTableV1 = `tags (
			event_id TEXT NOT NULL,
			tag TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT 'human',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (event_id, tag, category)
		)`
	bookmarksTableV1 = `bookmarks (
			event_id TEXT NOT NULL,
			label TEXT,
			category TEXT NOT NULL DEFAULT 'human',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (event_id, category)
		)`
)

// annotationTablesV1 creates the version 1 tables and indexes that are missing.
const annotationTablesV1 = `
		CREATE TABLE IF NOT EXISTS ` + tagsTableV1 + `;

		CREATE TABLE IF NOT EXISTS comments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT NOT NULL,
			comment TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT 'human',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_comments_event_id ON comments(event_id);

		CREATE TABLE IF NOT EXISTS ` + bookmarksTableV1 + `;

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

// legacyCategoryBackfill classifies the rows of a database created before
// annotation categories. It decides by heuristic, so it runs only for such a
// database and never again once the columns exist.
var legacyCategoryBackfill = []string{
	"UPDATE tags SET category = 'human' WHERE category IS NULL OR category = ''",
	"UPDATE tags SET category = 'agent' WHERE category <> 'human'",
	"UPDATE comments SET category = 'human' WHERE category IS NULL OR category = ''",
	"UPDATE comments SET category = 'agent' WHERE comment LIKE '[AI agent] %'",
	"UPDATE comments SET category = 'agent' WHERE category <> 'human'",
	"UPDATE bookmarks SET category = 'human' WHERE category IS NULL OR category = ''",
	"UPDATE bookmarks SET category = 'agent' WHERE category <> 'human'",
	// Older bookmark rows had no provenance. Agent actions write their bookmark,
	// comment, and tags together, so recover those rows only when all three
	// timestamps match within a narrow window.
	`UPDATE bookmarks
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
		  )`,
}

// migrateUnversionedAnnotations is migration 1. It creates the schema of a new
// database and upgrades a database written before the schema had a version.
// Those releases repeated an idempotent upgrade on every opening, and an
// interrupted one could leave any part of it done, so their databases are
// recognized by probing each table once instead of by matching whole shapes:
// the migration adds only the columns, keys and indexes that are missing and
// runs the category backfill only for a database without categories. For a
// database that already has the version 1 schema, the version is all that
// changes.
func migrateUnversionedAnnotations(tx *sql.Tx) error {
	if _, err := tx.Exec(annotationTablesV1); err != nil {
		return fmt.Errorf("create annotation tables: %w", err)
	}

	// Probe for categories before the missing columns are added.
	legacyCategories, err := annotationCategoriesMissing(tx)
	if err != nil {
		return err
	}
	for _, column := range []struct{ table, name, definition string }{
		{"tags", "category", "TEXT DEFAULT 'human'"},
		{"comments", "category", "TEXT DEFAULT 'human'"},
		{"bookmarks", "category", "TEXT DEFAULT 'human'"},
		{"annotation_provenance", "mutation_recorded", "BOOLEAN NOT NULL DEFAULT 0"},
		{"annotation_provenance", "mutation_created", "BOOLEAN NOT NULL DEFAULT 0"},
		{"annotation_provenance", "previous_exists", "BOOLEAN NOT NULL DEFAULT 0"},
		{"annotation_provenance", "previous_value", "TEXT"},
		{"annotation_provenance", "reverted_at", "TEXT"},
		{"annotation_provenance", "payload_digest", "TEXT"},
	} {
		if err := addColumnIfMissing(tx, column.table, column.name, column.definition); err != nil {
			return err
		}
	}
	if legacyCategories {
		for _, statement := range legacyCategoryBackfill {
			if _, err := tx.Exec(statement); err != nil {
				return fmt.Errorf("classify annotations written before categories: %w", err)
			}
		}
	}

	// Databases created before annotation categories keyed tags by (event_id,
	// tag) and bookmarks by event_id, which made INSERT OR REPLACE silently
	// change ownership. The same tag text, and one bookmark per category, can
	// now be a human and an agent annotation at once.
	if err := rebuildIfPrimaryKeyDiffers(tx, "tags", []string{"event_id", "tag", "category"},
		"CREATE TABLE "+tagsTableV1,
		`INSERT OR REPLACE INTO tags (event_id, tag, category, created_at)
		 SELECT event_id, tag,
		        CASE WHEN category = 'human' THEN 'human' ELSE 'agent' END,
		        created_at
		 FROM tags_legacy`,
	); err != nil {
		return err
	}
	if err := rebuildIfPrimaryKeyDiffers(tx, "bookmarks", []string{"event_id", "category"},
		"CREATE TABLE "+bookmarksTableV1,
		`INSERT OR REPLACE INTO bookmarks (event_id, label, category, created_at)
		 SELECT event_id, label,
		        CASE WHEN category = 'human' THEN 'human' ELSE 'agent' END,
		        created_at
		 FROM bookmarks_legacy`,
	); err != nil {
		return err
	}

	if _, err := tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_tags_category ON tags(category);
		CREATE INDEX IF NOT EXISTS idx_comments_category ON comments(category);
		CREATE INDEX IF NOT EXISTS idx_bookmarks_category ON bookmarks(category);
	`); err != nil {
		return fmt.Errorf("create annotation category indexes: %w", err)
	}
	if err := migrateCaseDispositions(tx); err != nil {
		return err
	}
	return migrateAIAssessments(tx)
}

// migrateExclusionOriginAndCommentDeletion is migration 3.
//
// Exclusion filters record who saved them: origin is 'analyst' (the web UI)
// or 'agent' (an MCP client), client is 'web' or the name the MCP client gave,
// and run_id and scenario_id are the run provenance an agent gave. Filters
// saved before this migration keep NULL there: their origin was not recorded,
// and they count as the analyst's.
//
// Comments get deleted_at, the time a comment was soft-deleted, NULL while it
// is live. idx_comments_live, led by deleted_at, covers the reads of the
// commented events among the live comments, of every origin or of one, such
// as the commented-by filter; a read by event keeps using
// idx_comments_event_id.
//
// The columns are added only where missing, so the migration also completes
// a database whose recorded version is older than its tables.
func migrateExclusionOriginAndCommentDeletion(tx *sql.Tx) error {
	for _, column := range []struct{ table, name, definition string }{
		{"exclusion_filters", "origin", "TEXT CHECK(origin IN ('analyst', 'agent'))"},
		{"exclusion_filters", "client", "TEXT"},
		{"exclusion_filters", "run_id", "TEXT"},
		{"exclusion_filters", "scenario_id", "TEXT"},
		{"comments", "deleted_at", "TEXT"},
	} {
		if err := addColumnIfMissing(tx, column.table, column.name, column.definition); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS idx_comments_live ON comments(deleted_at, category, event_id)"); err != nil {
		return fmt.Errorf("create the live comment index: %w", err)
	}
	return nil
}

// migrateTagMerges adds tag_merges, which records each merge of tags with
// what it changed, as JSON, so that one Undo reverts it (see MergeTags).
func migrateTagMerges(tx *sql.Tx) error {
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS tag_merges (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			target TEXT NOT NULL,
			sources TEXT NOT NULL,
			changes TEXT NOT NULL,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			undone_at TEXT
		)`); err != nil {
		return fmt.Errorf("create the tag merge table: %w", err)
	}
	return nil
}

// addColumnIfMissing adds a column to a table that lacks it. SQLite has no ADD
// COLUMN IF NOT EXISTS; probing first keeps every failure of the ALTER (a
// locked or read-only database, an I/O error) an error.
func addColumnIfMissing(tx *sql.Tx, table, column, definition string) error {
	var present bool
	if err := tx.QueryRow(
		"SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = ?)", table, column,
	).Scan(&present); err != nil {
		return fmt.Errorf("inspect %s columns: %w", table, err)
	}
	if present {
		return nil
	}
	if _, err := tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + definition); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	return nil
}

// rebuildIfPrimaryKeyDiffers recreates a table whose primary key is not
// primaryKey: it renames the table to <table>_legacy, creates it again with
// createSQL, copies the rows with copySQL, and drops the old table.
func rebuildIfPrimaryKeyDiffers(tx *sql.Tx, table string, primaryKey []string, createSQL, copySQL string) error {
	current, err := queryStrings(tx, "SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk", table)
	if err != nil {
		return fmt.Errorf("inspect %s primary key: %w", table, err)
	}
	if slices.Equal(current, primaryKey) {
		return nil
	}

	legacy := table + "_legacy"
	for _, statement := range []string{
		"ALTER TABLE " + table + " RENAME TO " + legacy,
		createSQL,
		copySQL,
		"DROP TABLE " + legacy,
	} {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("rebuild %s with primary key (%s): %w", table, strings.Join(primaryKey, ", "), err)
		}
	}
	return nil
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
// database this only reads. It runs on every opening, not as a migration,
// because such an older release can still open a database this build upgraded
// and leave such records again.
func closeStaleAgentProvenance(db sqlExecutor) error {
	stale := "(" + removedAnnotationProvenance + ") OR (" + recreatedAnnotationProvenance + ")"
	var found bool
	if err := db.QueryRow(
		"SELECT EXISTS(SELECT 1 FROM annotation_provenance WHERE " + stale + ")",
	).Scan(&found); err != nil {
		return fmt.Errorf("find stale annotation provenance: %w", err)
	}
	if !found {
		return nil
	}
	if _, err := db.Exec(
		"UPDATE annotation_provenance SET reverted_at = ? WHERE "+stale,
		time.Now().UTC().Format(time.RFC3339),
	); err != nil {
		return fmt.Errorf("close stale annotation provenance: %w", err)
	}
	return nil
}

// annotationCategoriesMissing reports whether any annotation table still lacks
// the category column, which identifies a database created before annotation
// categories. It must run before the columns are added.
func annotationCategoriesMissing(tx *sql.Tx) (bool, error) {
	for _, table := range []string{"tags", "comments", "bookmarks"} {
		var columns int
		if err := tx.QueryRow(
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

// withWrite runs write in one transaction and commits it. Nothing is written
// when write fails.
func (s *AnnotationsStore) withWrite(write func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := write(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// withAgentWrite runs write, an agent's change to the annotations of the
// event, in one transaction that first checks that no analyst dismissed the
// event, and commits it. Nothing is written when the check or write fails.
func (s *AnnotationsStore) withAgentWrite(eventID string, write func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureAgentMutationAllowedTx(tx, eventID); err != nil {
		return err
	}
	if err := write(tx); err != nil {
		return err
	}
	return tx.Commit()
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

// GetTags returns the tags of an event as GetEventAnnotations does.
func (s *AnnotationsStore) GetTags(eventID string) ([]Tag, error) {
	annotations := map[string]*EventAnnotations{eventID: {}}
	if err := readTags(s.db, []string{eventID}, true, annotations); err != nil {
		return nil, err
	}
	return annotations[eventID].Tags, nil
}

// AddTag adds a tag to an event with optional category
func (s *AnnotationsStore) AddTag(eventID, tag, category string) error {
	_, err := s.AddTagIfMissing(eventID, tag, category)
	return err
}

// AddTagIfMissing adds a tag like AddTag and reports whether it did. It
// returns false when the event already carries the tag in that category. Like
// every add path, it stores the tag as TrimTag leaves it.
func (s *AnnotationsStore) AddTagIfMissing(eventID, tag, category string) (bool, error) {
	if isReservedCaseDispositionTag(tag) {
		return false, ErrReservedCaseDispositionTag
	}
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return false, err
	}
	tag = TrimTag(tag)
	if category != AnnotationCategoryAgent {
		return insertTag(s.db, eventID, tag, category)
	}
	var inserted bool
	err = s.withAgentWrite(eventID, func(tx *sql.Tx) (err error) {
		inserted, err = insertTag(tx, eventID, tag, category)
		return err
	})
	if err != nil {
		return false, err
	}
	return inserted, nil
}

// AddTagWithProvenance adds an agent tag and records append-only run and
// scenario attribution. The existing AddTag method remains unchanged for
// human and legacy callers. The tag is stored as TrimTag leaves it.
func (s *AnnotationsStore) AddTagWithProvenance(eventID, tag string, provenance AnnotationProvenance) error {
	_, err := s.AddTagWithProvenanceIfMissing(eventID, tag, provenance)
	return err
}

// AddTagWithProvenanceIfMissing adds an agent tag like AddTagWithProvenance
// and reports whether it did. It returns false when the event already carried
// the agent tag; the run's attribution is recorded either way.
func (s *AnnotationsStore) AddTagWithProvenanceIfMissing(eventID, tag string, provenance AnnotationProvenance) (bool, error) {
	if isReservedCaseDispositionTag(tag) {
		return false, ErrReservedCaseDispositionTag
	}
	if err := validateAgentProvenance(provenance); err != nil {
		return false, err
	}
	if err := rejectIndividualScoreShadowMutation(provenance); err != nil {
		return false, err
	}
	tag = TrimTag(tag)
	var created bool
	err := s.withAgentWrite(eventID, func(tx *sql.Tx) (err error) {
		created, err = insertAgentTagTx(tx, eventID, tag, provenance)
		return err
	})
	if err != nil {
		return false, err
	}
	return created, nil
}

// insertTag adds a tag that the event does not carry in that category yet and
// reports whether it did.
func insertTag(db sqlExecutor, eventID, tag, category string) (bool, error) {
	result, err := db.Exec(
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

// insertAgentTagTx adds an agent tag for the run of provenance and records the
// run's claim on it, also when the event already carried the tag. It reports
// whether it added the tag.
func insertAgentTagTx(tx *sql.Tx, eventID, tag string, provenance AnnotationProvenance) (bool, error) {
	created, err := insertTag(tx, eventID, tag, AnnotationCategoryAgent)
	if err != nil {
		return false, err
	}
	return created, insertAnnotationProvenance(
		tx, "tag", nil, eventID, tag, AnnotationCategoryAgent, provenance,
		annotationMutation{recorded: true, created: created},
	)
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

	var applied bool
	err = s.withAgentWrite(eventID, func(tx *sql.Tx) error {
		// Bundle application is atomic. A comment from this run with the same
		// payload digest proves the complete bundle committed on an earlier
		// delivery, so a retry is a no-op rather than another comment.
		alreadyApplied, err := activeAgentCommentForRunTx(tx, eventID, provenance.RunID, payloadDigest)
		if err != nil || alreadyApplied {
			return err
		}

		for _, tag := range normalizedTags {
			if _, err := insertAgentTagTx(tx, eventID, tag, provenance); err != nil {
				return err
			}
		}
		if err := insertAgentCommentTx(tx, eventID, comment, provenance, payloadDigest); err != nil {
			return err
		}
		if bookmark {
			if _, err := upsertAgentBookmarkTx(tx, eventID, bookmarkLabel, provenance); err != nil {
				return err
			}
		}
		applied = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return applied, nil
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
// in that category. Tags are compared as TrimTag leaves them, so every
// spelling of the tag goes, also one an older version stored with blanks.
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
	tag = TrimTag(tag)
	reserved := isReservedCaseDispositionTag(tag)
	result, err := tx.Exec(`
		DELETE FROM tags
		WHERE event_id = ? AND category = ?
		  AND (
			(? = 1 AND trim(tag, ?) = ? COLLATE NOCASE)
			OR (? = 0 AND trim(tag, ?) = ?)
		  )
		  AND NOT (
			? = 1 AND EXISTS (
				SELECT 1 FROM case_dispositions d
				WHERE d.event_id = tags.event_id AND d.status = ?
			)
		  )`,
		eventID, category,
		reserved, blanks, tag, reserved, blanks, tag,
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
// counts once, matching the events GetEventIDsByTags returns for it. Like
// GetEventIDsByTags, it compares tags as TrimTag leaves them, so a tag that an
// older version stored with blanks counts under its trimmed name.
func (s *AnnotationsStore) GetAllTagsWithCounts() (map[string]int64, error) {
	rows, err := s.db.Query("SELECT trim(tag, ?) AS name, COUNT(DISTINCT event_id) FROM tags GROUP BY name", blanks)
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

// TagOriginCounts counts the events that carry a tag: all of them, as
// GetAllTagsWithCounts does, and those that an analyst (Human) and an agent
// (Agent) tagged. An event that both tagged counts in Human and in Agent.
type TagOriginCounts struct {
	Count int64 `json:"count"`
	Human int64 `json:"human"`
	Agent int64 `json:"agent"`
}

// GetAllTagOriginCounts returns the counts of GetAllTagsWithCounts with the
// events that each origin tagged.
func (s *AnnotationsStore) GetAllTagOriginCounts() (map[string]TagOriginCounts, error) {
	rows, err := s.db.Query(`
		SELECT trim(tag, ?) AS name, COUNT(DISTINCT event_id),
		       COUNT(DISTINCT CASE WHEN category = ? THEN event_id END),
		       COUNT(DISTINCT CASE WHEN category = ? THEN event_id END)
		FROM tags GROUP BY name`,
		blanks, AnnotationCategoryHuman, AnnotationCategoryAgent,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[string]TagOriginCounts)
	for rows.Next() {
		var tag string
		var count TagOriginCounts
		if err := rows.Scan(&tag, &count.Count, &count.Human, &count.Agent); err != nil {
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

// GetComments returns the live comments of an event as
// GetEventAnnotationsFullBatch does.
func (s *AnnotationsStore) GetComments(eventID string) ([]Comment, error) {
	annotations := map[string]*EventAnnotations{eventID: {}}
	if err := readComments(s.db, []string{eventID}, s.liveComment("+c."), annotations); err != nil {
		return nil, err
	}
	return annotations[eventID].Comments, nil
}

// liveComment is the SQL condition that holds for a comment that was not
// deleted; prefix qualifies the column ("c." or ""). Every read of comments
// checks it. A read of given events passes "+c.": the unary + keeps SQLite
// from searching idx_comments_live, led by deleted_at, which visits every
// live comment, instead of idx_comments_event_id. A read-only database older
// than schema version 3 has no deleted_at, and every comment in it is live.
func (s *AnnotationsStore) liveComment(prefix string) string {
	if !s.schemaAtLeast(3) {
		return "1"
	}
	return prefix + "deleted_at IS NULL"
}

// ErrCommentNotFound reports that the event has no comment with that ID,
// deleted or not.
var ErrCommentNotFound = errors.New("comment not found")

// AgentCommentRunError refuses the deletion of an agent comment that a run
// wrote: undoing that run's changes withdraws it.
type AgentCommentRunError struct {
	ID         int64
	RunID      string
	ScenarioID string
}

func (e *AgentCommentRunError) Error() string {
	return fmt.Sprintf("comment %d was written by AI run %s (scenario %s); undo that run's changes to withdraw it", e.ID, e.RunID, e.ScenarioID)
}

// DeleteComment soft-deletes the comment id of the event: it keeps its row
// with the time of the deletion, every read leaves it out, and RestoreComment
// brings it back. It reports false when the comment was already deleted, and
// ErrCommentNotFound when the event has no such comment.
//
// The analyst's comments can be deleted, and so can an agent comment that no
// run claims: one written without run provenance, or before provenance was
// recorded, which no undo can withdraw. An agent comment that a run claims
// stays, with an *AgentCommentRunError: undoing the run withdraws it.
func (s *AnnotationsStore) DeleteComment(eventID string, id int64) (bool, error) {
	var deleted bool
	err := s.withWrite(func(tx *sql.Tx) error {
		var category string
		var deletedAt, runID, scenarioID sql.NullString
		err := tx.QueryRow(`
			SELECT c.category, c.deleted_at, p.run_id, p.scenario_id
			FROM comments c`+latestProvenanceJoin(`latest.annotation_type = 'comment'
			  AND latest.annotation_row_id = c.id`)+`
			WHERE c.id = ? AND c.event_id = ?`, id, eventID,
		).Scan(&category, &deletedAt, &runID, &scenarioID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrCommentNotFound
		case err != nil:
			return err
		case deletedAt.Valid:
			return nil
		case category == AnnotationCategoryAgent && runID.Valid:
			return &AgentCommentRunError{ID: id, RunID: runID.String, ScenarioID: scenarioID.String}
		}
		if _, err := tx.Exec(
			"UPDATE comments SET deleted_at = ? WHERE id = ?", time.Now().UTC().Format(time.RFC3339), id,
		); err != nil {
			return err
		}
		deleted = true
		return nil
	})
	return deleted, err
}

// RestoreComment brings back the comment id of the event that DeleteComment
// deleted. It reports false when the comment is live, and ErrCommentNotFound
// when the event has no such comment.
func (s *AnnotationsStore) RestoreComment(eventID string, id int64) (bool, error) {
	var restored bool
	err := s.withWrite(func(tx *sql.Tx) error {
		var deletedAt sql.NullString
		err := tx.QueryRow("SELECT deleted_at FROM comments WHERE id = ? AND event_id = ?", id, eventID).Scan(&deletedAt)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrCommentNotFound
		case err != nil || !deletedAt.Valid:
			return err
		}
		if _, err := tx.Exec("UPDATE comments SET deleted_at = NULL WHERE id = ?", id); err != nil {
			return err
		}
		restored = true
		return nil
	})
	return restored, err
}

// AddComment adds a comment to an event
func (s *AnnotationsStore) AddComment(eventID, comment string) error {
	return s.AddCommentWithCategory(eventID, comment, AnnotationCategoryHuman)
}

// AddCommentWithCategory adds a comment with explicit provenance. Like every
// add path, it stores the comment without the blanks around it.
func (s *AnnotationsStore) AddCommentWithCategory(eventID, comment, category string) error {
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return err
	}
	comment = strings.TrimSpace(comment)
	if category != AnnotationCategoryAgent {
		_, err = insertComment(s.db, eventID, comment, category)
		return err
	}
	return s.withAgentWrite(eventID, func(tx *sql.Tx) error {
		_, err := insertComment(tx, eventID, comment, category)
		return err
	})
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
// commented on the event with anything else. The comment is stored without
// the blanks around it.
func (s *AnnotationsStore) AddCommentWithProvenanceIfMissing(eventID, comment string, provenance AnnotationProvenance) (bool, error) {
	if err := validateAgentProvenance(provenance); err != nil {
		return false, err
	}
	if err := rejectIndividualScoreShadowMutation(provenance); err != nil {
		return false, err
	}
	comment = strings.TrimSpace(comment)
	payloadDigest := agentCommentPayloadDigest(comment, nil, false, "", provenance)
	var created bool
	err := s.withAgentWrite(eventID, func(tx *sql.Tx) error {
		alreadyApplied, err := activeAgentCommentForRunTx(tx, eventID, provenance.RunID, payloadDigest)
		if err != nil || alreadyApplied {
			return err
		}
		if err := insertAgentCommentTx(tx, eventID, comment, provenance, payloadDigest); err != nil {
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return created, nil
}

// insertComment adds a comment and returns its row ID.
func insertComment(db sqlExecutor, eventID, comment, category string) (int64, error) {
	result, err := db.Exec(
		"INSERT INTO comments (event_id, comment, category) VALUES (?, ?, ?)",
		eventID, comment, category,
	)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// insertAgentCommentTx adds an agent comment for the run of provenance and
// records it with the digest of the payload that wrote it.
func insertAgentCommentTx(tx *sql.Tx, eventID, comment string, provenance AnnotationProvenance, payloadDigest string) error {
	commentID, err := insertComment(tx, eventID, comment, AnnotationCategoryAgent)
	if err != nil {
		return err
	}
	return insertAnnotationProvenance(
		tx, "comment", &commentID, eventID, comment, AnnotationCategoryAgent, provenance,
		annotationMutation{recorded: true, created: true, payloadDigest: payloadDigest},
	)
}

// activeAgentCommentForRunQuery counts the run's active agent comments on the
// event and those of them written by one payload. Its parameters are the
// payload digest, the event ID, the run ID and the agent category.
//
// The unary + keeps SQLite, which has no statistics here, from searching
// idx_annotation_provenance_run: that visits every record of the run, so each
// comment of a large run would cost more than the one before. The event's
// records, found through idx_annotation_provenance_event, are few. The + does
// not change the comparison: both sides are text.
const activeAgentCommentForRunQuery = `
		SELECT COUNT(*), COUNT(CASE WHEN p.payload_digest = ? THEN 1 END)
		FROM annotation_provenance p
		JOIN comments c ON c.id = p.annotation_row_id
		WHERE p.annotation_type = 'comment'
		  AND p.event_id = ?
		  AND +p.run_id = ?
		  AND p.reverted_at IS NULL
		  AND c.category = ?`

// activeAgentCommentForRunTx checks the run's active agent comments on the
// event before the run comments on it. It returns true when one of them was
// written by the payload with this digest, and ErrAgentAnnotationConflict when
// the run commented with anything else. Comments recorded before payload
// digests existed match no payload.
func activeAgentCommentForRunTx(tx *sql.Tx, eventID, runID, payloadDigest string) (bool, error) {
	var comments, samePayload int
	err := tx.QueryRow(
		activeAgentCommentForRunQuery,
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

// BookmarkChange says what a call that sets a bookmark changed.
type BookmarkChange int

const (
	// BookmarkUnchanged: the event already had the bookmark, with this label.
	BookmarkUnchanged BookmarkChange = iota
	// BookmarkAdded: the event had no bookmark in this category.
	BookmarkAdded
	// BookmarkRelabeled: the event had the bookmark with another label, which
	// the call replaced.
	BookmarkRelabeled
)

// SetBookmarkWithCategory bookmarks an event with explicit provenance. Like
// every add path, it stores the label without the blanks around it.
func (s *AnnotationsStore) SetBookmarkWithCategory(eventID, label, category string) error {
	_, err := s.SetBookmarkWithCategoryChange(eventID, label, category)
	return err
}

// SetBookmarkWithCategoryChange bookmarks an event like
// SetBookmarkWithCategory and reports what it changed.
func (s *AnnotationsStore) SetBookmarkWithCategoryChange(eventID, label, category string) (BookmarkChange, error) {
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return BookmarkUnchanged, err
	}
	label = strings.TrimSpace(label)
	var change BookmarkChange
	write := func(tx *sql.Tx) (err error) {
		change, _, err = setBookmarkTx(tx, eventID, label, category)
		return err
	}
	if category != AnnotationCategoryAgent {
		err = s.withWrite(write)
	} else {
		err = s.withAgentWrite(eventID, write)
	}
	if err != nil {
		return BookmarkUnchanged, err
	}
	return change, nil
}

// SetBookmarkWithProvenance sets an agent bookmark and records append-only
// attribution for the run that selected it. The label is stored without the
// blanks around it.
func (s *AnnotationsStore) SetBookmarkWithProvenance(eventID, label string, provenance AnnotationProvenance) error {
	_, err := s.SetBookmarkWithProvenanceChange(eventID, label, provenance)
	return err
}

// SetBookmarkWithProvenanceChange sets an agent bookmark like
// SetBookmarkWithProvenance and reports what it changed. The run's
// attribution is recorded also when nothing changed.
func (s *AnnotationsStore) SetBookmarkWithProvenanceChange(eventID, label string, provenance AnnotationProvenance) (BookmarkChange, error) {
	if err := validateAgentProvenance(provenance); err != nil {
		return BookmarkUnchanged, err
	}
	if err := rejectIndividualScoreShadowMutation(provenance); err != nil {
		return BookmarkUnchanged, err
	}
	label = strings.TrimSpace(label)
	var change BookmarkChange
	err := s.withAgentWrite(eventID, func(tx *sql.Tx) (err error) {
		change, err = upsertAgentBookmarkTx(tx, eventID, label, provenance)
		return err
	})
	if err != nil {
		return BookmarkUnchanged, err
	}
	return change, nil
}

// upsertBookmark bookmarks the event in that category, or relabels its
// bookmark there.
func upsertBookmark(db sqlExecutor, eventID, label, category string) error {
	_, err := db.Exec(
		`INSERT INTO bookmarks (event_id, label, category) VALUES (?, ?, ?)
		 ON CONFLICT(event_id, category) DO UPDATE SET label = excluded.label`,
		eventID, label, category,
	)
	return err
}

// setBookmarkTx bookmarks the event in that category, or relabels its
// bookmark there. It reports what changed and the label the bookmark had
// before, nil when the event had no bookmark in that category.
func setBookmarkTx(tx *sql.Tx, eventID, label, category string) (BookmarkChange, *string, error) {
	previousLabel, previousExists, err := bookmarkStateTx(tx, eventID, category)
	if err != nil {
		return BookmarkUnchanged, nil, err
	}
	if err := upsertBookmark(tx, eventID, label, category); err != nil {
		return BookmarkUnchanged, nil, err
	}
	switch {
	case !previousExists:
		return BookmarkAdded, nil, nil
	case *previousLabel != label:
		return BookmarkRelabeled, previousLabel, nil
	}
	return BookmarkUnchanged, previousLabel, nil
}

// upsertAgentBookmarkTx sets the agent bookmark of the event for the run of
// provenance and records the label it replaced, which a revert of the run
// restores. It reports what changed.
func upsertAgentBookmarkTx(tx *sql.Tx, eventID, label string, provenance AnnotationProvenance) (BookmarkChange, error) {
	change, previousLabel, err := setBookmarkTx(tx, eventID, label, AnnotationCategoryAgent)
	if err != nil {
		return BookmarkUnchanged, err
	}
	return change, insertAnnotationProvenance(
		tx, "bookmark", nil, eventID, label, AnnotationCategoryAgent, provenance,
		annotationMutation{
			recorded:       true,
			created:        change == BookmarkAdded,
			previousExists: change != BookmarkAdded,
			previousValue:  previousLabel,
		},
	)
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

// Annotation readers
//
// Every reader of the tags, bookmarks and comments of given events runs the
// statements below, so the event detail, the event list, the Case View and the
// MCP tools report the same annotations with the same provenance and in the
// same order: tags by tag text and category, bookmarks by category, comments
// in the order they were written.

// annotationLoad selects what loadAnnotations reads. Every load reads the
// tags, the bookmark categories and the comment count.
type annotationLoad struct {
	// details adds the provenance of each agent tag and the bookmarks with
	// their labels and provenance.
	details bool
	// comments adds every comment with its provenance.
	comments bool
}

// annotationQuerier is the part of *sql.DB, *sql.Tx and *sql.Conn the readers
// use.
type annotationQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// GetEventAnnotations returns the tags and bookmarks of an event with their
// provenance, and its comment count.
func (s *AnnotationsStore) GetEventAnnotations(eventID string) (*EventAnnotations, error) {
	annotations, err := s.loadAnnotations([]string{eventID}, annotationLoad{details: true})
	if err != nil {
		return nil, err
	}
	if event := annotations[eventID]; event != nil {
		return event, nil
	}
	return &EventAnnotations{}, nil
}

// GetEventAnnotationsBatch returns the annotation summary the event list
// shows for every requested event: the tags without provenance, the bookmark
// categories and the comment count.
func (s *AnnotationsStore) GetEventAnnotationsBatch(eventIDs []string) (map[string]*EventAnnotations, error) {
	return s.loadAnnotations(eventIDs, annotationLoad{})
}

// GetEventAnnotationsDetailBatch returns what GetEventAnnotations returns for
// one event for every requested event: the tags and bookmarks with their
// provenance and the comment count. The MCP list tools use it for a page.
func (s *AnnotationsStore) GetEventAnnotationsDetailBatch(eventIDs []string) (map[string]*EventAnnotations, error) {
	return s.loadAnnotations(eventIDs, annotationLoad{details: true})
}

// GetEventAnnotationsFullBatch returns the annotation content needed by the
// case view: what GetEventAnnotations returns plus every comment. The normal
// event list deliberately uses GetEventAnnotationsBatch so it does not
// transfer every comment and bookmark label for table rows.
func (s *AnnotationsStore) GetEventAnnotationsFullBatch(eventIDs []string) (map[string]*EventAnnotations, error) {
	return s.loadAnnotations(eventIDs, annotationLoad{details: true, comments: true})
}

// loadAnnotations returns the annotations of every requested event that is
// not empty, all read in one snapshot of the database.
func (s *AnnotationsStore) loadAnnotations(eventIDs []string, load annotationLoad) (map[string]*EventAnnotations, error) {
	result := make(map[string]*EventAnnotations, len(eventIDs))
	unique := make([]string, 0, len(eventIDs))
	for _, eventID := range eventIDs {
		if eventID == "" {
			continue
		}
		if _, exists := result[eventID]; exists {
			continue
		}
		result[eventID] = &EventAnnotations{}
		unique = append(unique, eventID)
	}
	if len(unique) == 0 {
		return result, nil
	}

	readCommentsOrCount := readCommentCounts
	if load.comments {
		readCommentsOrCount = readComments
	}
	live := s.liveComment("+c.")
	err := s.readSnapshot(func(q annotationQuerier) error {
		return forEachChunk(unique, func(chunk []string) error {
			if err := readTags(q, chunk, load.details, result); err != nil {
				return err
			}
			if err := readBookmarks(q, chunk, load.details, result); err != nil {
				return err
			}
			return readCommentsOrCount(q, chunk, live, result)
		})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// readSnapshot runs read inside one read transaction, so all of its statements
// see the database as one commit left it. The store's DSN makes db.Begin take
// the write lock (_txlock=immediate), which would make readers wait for every
// writer and for each other; a deferred transaction on a dedicated connection
// takes none. Its snapshot starts with the first statement.
func (s *AnnotationsStore) readSnapshot(read func(annotationQuerier) error) error {
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		return err
	}
	defer func() {
		if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
			// A connection that may still be inside the transaction must not
			// return to the pool, where later statements would run in it.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	return read(conn)
}

// idChunkSize is the most IDs that one statement lists, far below the number
// of parameters SQLite allows.
const idChunkSize = 500

// forEachChunk calls read with consecutive chunks of ids, each with at most
// idChunkSize of them, and stops at the first error.
func forEachChunk[T any](ids []T, read func(chunk []T) error) error {
	for start := 0; start < len(ids); start += idChunkSize {
		if err := read(ids[start:min(start+idChunkSize, len(ids))]); err != nil {
			return err
		}
	}
	return nil
}

// annotationIDArgs returns the placeholders and arguments of an IN list of
// IDs.
func annotationIDArgs[T any](ids []T) (string, []any) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return strings.TrimRight(strings.Repeat("?,", len(ids)), ","), args
}

// queryStrings returns the text of the one column that query selects, row by
// row, or nil when it selects no rows.
func queryStrings(q annotationQuerier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

// latestProvenanceJoin joins as p the newest provenance record that was not
// reverted among the records match selects.
func latestProvenanceJoin(match string) string {
	return `
		LEFT JOIN annotation_provenance p ON p.id = (
			SELECT latest.id
			FROM annotation_provenance latest
			WHERE ` + match + `
			  AND latest.reverted_at IS NULL
			ORDER BY latest.id DESC
			LIMIT 1
		)`
}

const latestProvenanceColumns = "p.run_id, p.scenario_id, p.seed_event_id, p.relationship, p.reason, p.metadata_json"

// provenanceColumns receives the latestProvenanceColumns of a row.
type provenanceColumns struct {
	runID, scenarioID, seedEventID, relationship, reason, metadataJSON sql.NullString
}

func (c *provenanceColumns) dest() []any {
	return []any{&c.runID, &c.scenarioID, &c.seedEventID, &c.relationship, &c.reason, &c.metadataJSON}
}

func (c *provenanceColumns) provenance() (*AnnotationProvenance, error) {
	return scanAnnotationProvenance(c.runID.String, c.scenarioID.String, c.seedEventID, c.relationship, c.reason, c.metadataJSON)
}

// readTags appends the tags of the events to their annotations, ordered by
// tag and category. With provenance, each agent tag carries its latest
// attribution that was not reverted.
func readTags(q annotationQuerier, eventIDs []string, provenance bool, annotations map[string]*EventAnnotations) error {
	columns, join := "", ""
	if provenance {
		columns = ", " + latestProvenanceColumns
		join = latestProvenanceJoin(`latest.annotation_type = 'tag'
			  AND latest.event_id = t.event_id
			  AND latest.value = t.tag
			  AND latest.category = t.category`)
	}
	placeholders, args := annotationIDArgs(eventIDs)
	rows, err := q.QueryContext(context.Background(), `
		SELECT t.event_id, t.tag, t.category`+columns+`
		FROM tags t`+join+`
		WHERE t.event_id IN (`+placeholders+`)
		ORDER BY t.event_id, t.tag, t.category`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var eventID string
		var tag Tag
		var attribution provenanceColumns
		dest := []any{&eventID, &tag.Name, &tag.Category}
		if provenance {
			dest = append(dest, attribution.dest()...)
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if tag.Category == "" {
			tag.Category = AnnotationCategoryHuman
		}
		if provenance {
			if tag.Provenance, err = attribution.provenance(); err != nil {
				return err
			}
		}
		annotations[eventID].Tags = append(annotations[eventID].Tags, tag)
	}
	return rows.Err()
}

// readBookmarks records the bookmarks of the events, ordered by category: the
// categories always, and with details the bookmarks with their labels and the
// latest attribution of each agent bookmark that was not reverted.
func readBookmarks(q annotationQuerier, eventIDs []string, details bool, annotations map[string]*EventAnnotations) error {
	columns, join := "", ""
	if details {
		columns = ", COALESCE(b.label, ''), b.created_at, " + latestProvenanceColumns
		join = latestProvenanceJoin(`latest.annotation_type = 'bookmark'
			  AND latest.event_id = b.event_id
			  AND latest.category = b.category
			  AND latest.value = COALESCE(b.label, '')`)
	}
	placeholders, args := annotationIDArgs(eventIDs)
	rows, err := q.QueryContext(context.Background(), `
		SELECT b.event_id, b.category`+columns+`
		FROM bookmarks b`+join+`
		WHERE b.event_id IN (`+placeholders+`)
		ORDER BY b.event_id, b.category`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var bookmark Bookmark
		var createdAt string
		var attribution provenanceColumns
		dest := []any{&bookmark.EventID, &bookmark.Category}
		if details {
			dest = append(dest, &bookmark.Label, &createdAt)
			dest = append(dest, attribution.dest()...)
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		event := annotations[bookmark.EventID]
		event.Bookmarked = true
		event.BookmarkCategories = append(event.BookmarkCategories, bookmark.Category)
		if !details {
			continue
		}
		if bookmark.CreatedAt, err = parseSQLiteTimestamp(createdAt); err != nil {
			return fmt.Errorf("parse bookmark timestamp: %w", err)
		}
		if bookmark.Provenance, err = attribution.provenance(); err != nil {
			return err
		}
		event.Bookmarks = append(event.Bookmarks, bookmark)
	}
	return rows.Err()
}

// commentsQuery selects the comments of the events listed by placeholders
// that meet live (see liveComment) with the latest attribution of each agent
// comment that was not reverted, in the order they were written.
func commentsQuery(placeholders, live string) string {
	return `
		SELECT c.id, c.event_id, c.comment, c.category, c.created_at, ` + latestProvenanceColumns + `
		FROM comments c` + latestProvenanceJoin(`latest.annotation_type = 'comment'
			  AND latest.annotation_row_id = c.id`) + `
		WHERE c.event_id IN (` + placeholders + `) AND ` + live + `
		ORDER BY c.created_at, c.id`
}

// readComments appends the comments of the events that meet live (see
// liveComment) to their annotations and counts them.
func readComments(q annotationQuerier, eventIDs []string, live string, annotations map[string]*EventAnnotations) error {
	placeholders, args := annotationIDArgs(eventIDs)
	rows, err := q.QueryContext(context.Background(), commentsQuery(placeholders, live), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var comment Comment
		var createdAt string
		var attribution provenanceColumns
		dest := append([]any{&comment.ID, &comment.EventID, &comment.Comment, &comment.Category, &createdAt}, attribution.dest()...)
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if comment.CreatedAt, err = parseSQLiteTimestamp(createdAt); err != nil {
			return fmt.Errorf("parse comment timestamp: %w", err)
		}
		if comment.Provenance, err = attribution.provenance(); err != nil {
			return err
		}
		event := annotations[comment.EventID]
		event.Comments = append(event.Comments, comment)
		event.CommentCount = len(event.Comments)
	}
	return rows.Err()
}

// commentCountsQuery counts the comments of the events listed by placeholders
// that meet live (see liveComment).
func commentCountsQuery(placeholders, live string) string {
	return "SELECT c.event_id, COUNT(*) FROM comments c WHERE c.event_id IN (" + placeholders + ") AND " + live + " GROUP BY c.event_id"
}

// readCommentCounts sets the count of the comments of the events that meet
// live (see liveComment).
func readCommentCounts(q annotationQuerier, eventIDs []string, live string, annotations map[string]*EventAnnotations) error {
	placeholders, args := annotationIDArgs(eventIDs)
	rows, err := q.QueryContext(context.Background(), commentCountsQuery(placeholders, live), args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var eventID string
		var count int
		if err := rows.Scan(&eventID, &count); err != nil {
			return err
		}
		annotations[eventID].CommentCount = count
	}
	return rows.Err()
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

// CreateSelectionIfMissing creates a selection like CreateSelection and
// returns its ID. A name that is already taken leaves the selections unchanged
// and returns the ID of the selection that has it; the boolean reports whether
// this call created the selection.
func (s *AnnotationsStore) CreateSelectionIfMissing(name string) (int64, bool, error) {
	var id int64
	var created bool
	err := s.withWrite(func(tx *sql.Tx) error {
		result, err := tx.Exec("INSERT INTO selections (name) VALUES (?) ON CONFLICT(name) DO NOTHING", name)
		if err != nil {
			return err
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		created = inserted > 0
		// An ignored insert reports the connection's previous insert as its
		// row ID, so look the selection up by its unique name instead.
		return tx.QueryRow("SELECT id FROM selections WHERE name = ?", name).Scan(&id)
	})
	if err != nil {
		return 0, false, err
	}
	return id, created, nil
}

// GetSelectionEvents returns all event IDs in a selection
func (s *AnnotationsStore) GetSelectionEvents(selectionID int64) ([]string, error) {
	return queryStrings(s.db, "SELECT event_id FROM selection_events WHERE selection_id = ?", selectionID)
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
// Tags are compared as TrimTag leaves them, the requested and the stored ones.
// Blank and repeated tags are ignored.
func (s *AnnotationsStore) GetEventIDsByTags(tags []string, tagLogic string) ([]string, error) {
	tags = distinctNonBlankTags(tags)
	if len(tags) == 0 {
		return nil, nil
	}

	var query string
	args := make([]interface{}, 0, len(tags)+3)
	args = append(args, blanks)
	for _, tag := range tags {
		args = append(args, tag)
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
			WHERE trim(tag, ?) IN (` + placeholders + `)
			GROUP BY event_id 
			HAVING COUNT(DISTINCT trim(tag, ?)) = ?
		`
		args = append(args, blanks, len(tags))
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
			WHERE trim(tag, ?) IN (` + placeholders + `)
		`
	}
	return queryStrings(s.db, query, args...)
}

// distinctNonBlankTags trims the entries of a tag filter as TrimTag does and
// drops blank and repeated ones. Without this the AND query, which requires
// the number of distinct matching tags to equal the number of tags, can never
// match a filter that repeats a tag, in any spelling, or carries a blank entry.
func distinctNonBlankTags(tags []string) []string {
	distinct := make([]string, 0, len(tags))
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		tag = TrimTag(tag)
		if tag == "" {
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

// caseDecisionComment matches the comments that record a case decision.
var caseDecisionComment = fmt.Sprintf(
	"category = '%s' AND substr(comment, 1, %d) = '%s' AND EXISTS (SELECT 1 FROM case_dispositions d WHERE d.event_id = comments.event_id)",
	AnnotationCategoryHuman, len(caseDecisionCommentPrefix), caseDecisionCommentPrefix,
)

// getEventIDsByAnnotationCategories returns the IDs of the events with an
// annotation in table of either category, among the live comments for table
// comments. A non-empty except is an SQL condition on the rows to leave out.
func (s *AnnotationsStore) getEventIDsByAnnotationCategories(table string, categories []string, except string) ([]string, error) {
	query := "SELECT DISTINCT event_id FROM " + table
	var conditions []string
	if table == "comments" {
		conditions = append(conditions, s.liveComment(""))
	}
	if except != "" {
		conditions = append(conditions, "NOT ("+except+")")
	}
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
		conditions = append(conditions, "category IN ("+strings.Join(placeholders, ",")+")")
	}
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	return queryStrings(s.db, query, args...)
}

// GetBookmarkedEventIDs returns all bookmarked event IDs.
func (s *AnnotationsStore) GetBookmarkedEventIDs() ([]string, error) {
	return s.GetBookmarkedEventIDsByCategories(nil)
}

// GetBookmarkedEventIDsByCategories returns bookmarked event IDs matching either category.
func (s *AnnotationsStore) GetBookmarkedEventIDsByCategories(categories []string) ([]string, error) {
	return s.getEventIDsByAnnotationCategories("bookmarks", categories, "")
}

// GetTaggedEventIDs returns all event IDs that have at least one tag.
func (s *AnnotationsStore) GetTaggedEventIDs() ([]string, error) {
	return s.GetTaggedEventIDsByCategories(nil)
}

// GetTaggedEventIDsByCategories returns tagged event IDs matching either category.
func (s *AnnotationsStore) GetTaggedEventIDsByCategories(categories []string) ([]string, error) {
	return s.getEventIDsByAnnotationCategories("tags", categories, "")
}

// GetCommentedEventIDs returns all event IDs that have at least one live
// comment.
func (s *AnnotationsStore) GetCommentedEventIDs() ([]string, error) {
	return s.GetCommentedEventIDsByCategories(nil)
}

// GetCommentedEventIDsByCategories returns the IDs of the events with a live
// comment of either category.
func (s *AnnotationsStore) GetCommentedEventIDsByCategories(categories []string) ([]string, error) {
	return s.getEventIDsByAnnotationCategories("comments", categories, "")
}

// GetNotedEventIDsByCategories returns the event IDs with a live comment of
// either category other than a human comment that records a case decision:
// one that starts with caseDecisionCommentPrefix on an event with a
// disposition.
func (s *AnnotationsStore) GetNotedEventIDsByCategories(categories []string) ([]string, error) {
	return s.getEventIDsByAnnotationCategories("comments", categories, caseDecisionComment)
}

// currentProvenance is the SQL condition that holds for a provenance record
// p that was not reverted and whose annotation is still on its event; a
// deleted comment is not.
func (s *AnnotationsStore) currentProvenance() string {
	return `p.reverted_at IS NULL AND (
	(p.annotation_type = 'tag' AND EXISTS (
		SELECT 1 FROM tags t
		WHERE t.event_id = p.event_id AND t.tag = p.value AND t.category = p.category
	)) OR
	(p.annotation_type = 'comment' AND EXISTS (
		SELECT 1 FROM comments c
		WHERE c.id = p.annotation_row_id AND c.event_id = p.event_id
		  AND c.comment = p.value AND c.category = p.category AND ` + s.liveComment("c.") + `
	)) OR
	(p.annotation_type = 'bookmark' AND EXISTS (
		SELECT 1 FROM bookmarks b
		WHERE b.event_id = p.event_id AND b.category = p.category
		  AND COALESCE(b.label, '') = p.value
	))
)`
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
	if filter.AfterID > 0 {
		conditions = append(conditions, "p.id > ?")
		args = append(args, filter.AfterID)
	}
	if filter.CurrentOnly {
		conditions = append(conditions, s.currentProvenance())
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

// GetExclusionFilters returns all exclusion filters and who saved them. On a
// read-only database older than schema version 3, every filter has an
// unknown origin.
func (s *AnnotationsStore) GetExclusionFilters() ([]ExclusionFilter, error) {
	origin := "origin, client, run_id, scenario_id"
	if !s.schemaAtLeast(3) {
		origin = "NULL, NULL, NULL, NULL"
	}
	rows, err := s.db.Query(
		"SELECT id, pattern, filter_type, created_at, " + origin + " FROM exclusion_filters ORDER BY created_at DESC",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var filters []ExclusionFilter
	for rows.Next() {
		var f ExclusionFilter
		var createdAt string
		var origin, client, runID, scenarioID sql.NullString
		if err := rows.Scan(&f.ID, &f.Pattern, &f.FilterType, &createdAt, &origin, &client, &runID, &scenarioID); err != nil {
			return nil, err
		}
		f.CreatedAt, err = parseSQLiteTimestamp(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse exclusion filter timestamp: %w", err)
		}
		f.Origin = ExclusionOriginUnknown
		if origin.Valid {
			f.Origin = origin.String
		}
		f.Client, f.RunID, f.ScenarioID = client.String, runID.String, scenarioID.String
		filters = append(filters, f)
	}
	return filters, rows.Err()
}

// ExclusionFiltersVersion identifies the set of saved exclusion filters, for
// a client that polls whether to load them again: it changes whenever a
// filter is added or removed, by this process or another one. It is the
// number of filters and their highest ID. AUTOINCREMENT never reuses an ID,
// so two different sets never share a version (removing the newest filter
// again returns to the earlier set and its version), and a saved filter is
// never changed in place.
func (s *AnnotationsStore) ExclusionFiltersVersion() (string, error) {
	var count, highestID int64
	if err := s.db.QueryRow("SELECT COUNT(*), COALESCE(MAX(id), 0) FROM exclusion_filters").Scan(&count, &highestID); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d-%d", count, highestID), nil
}

// AddExclusionFilter saves an exclusion filter as the analyst's, from the web
// UI, like AddExclusionFilterWithOrigin.
func (s *AnnotationsStore) AddExclusionFilter(pattern, filterType string) (int64, bool, error) {
	return s.AddExclusionFilterWithOrigin(pattern, filterType, ExclusionFilterOrigin{
		Origin: ExclusionOriginAnalyst, Client: ExclusionClientWeb,
	})
}

// AddExclusionFilterWithOrigin adds a new exclusion filter pattern, recording
// who saved it, and returns its ID. A pattern that is already saved is left
// unchanged, origin included, and its existing ID returned; the boolean
// reports whether this call created the filter.
func (s *AnnotationsStore) AddExclusionFilterWithOrigin(pattern, filterType string, origin ExclusionFilterOrigin) (int64, bool, error) {
	origin.Client = strings.TrimSpace(origin.Client)
	origin.RunID = strings.TrimSpace(origin.RunID)
	origin.ScenarioID = strings.TrimSpace(origin.ScenarioID)
	switch {
	case origin.Origin != ExclusionOriginAnalyst && origin.Origin != ExclusionOriginAgent:
		return 0, false, fmt.Errorf("exclusion filter origin must be %s or %s", ExclusionOriginAnalyst, ExclusionOriginAgent)
	case (origin.RunID == "") != (origin.ScenarioID == ""):
		return 0, false, fmt.Errorf("an exclusion filter's run provenance requires both run_id and scenario_id")
	case origin.Origin == ExclusionOriginAnalyst && origin.RunID != "":
		return 0, false, fmt.Errorf("an analyst's exclusion filter has no run provenance")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(
		`INSERT INTO exclusion_filters (pattern, filter_type, origin, client, run_id, scenario_id)
		 VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''))
		 ON CONFLICT(pattern) DO NOTHING`,
		pattern, filterType, origin.Origin, origin.Client, origin.RunID, origin.ScenarioID,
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

// RemoveAgentExclusionFilterIfPresent removes the exclusion filter id if an
// agent saved it, and reports whether it did; it returns false when no filter
// has that ID. A filter that the analyst saved, or whose origin was not
// recorded, stays, and the error is an *ExclusionFilterOwnerError.
func (s *AnnotationsStore) RemoveAgentExclusionFilterIfPresent(id int64) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var origin sql.NullString
	if err := tx.QueryRow("SELECT origin FROM exclusion_filters WHERE id = ?", id).Scan(&origin); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	if origin.String != ExclusionOriginAgent {
		owner := &ExclusionFilterOwnerError{ID: id, Origin: ExclusionOriginUnknown}
		if origin.Valid {
			owner.Origin = origin.String
		}
		return false, owner
	}
	if _, err := tx.Exec("DELETE FROM exclusion_filters WHERE id = ?", id); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// GetExclusionPatterns returns just the patterns (for use in queries)
func (s *AnnotationsStore) GetExclusionPatterns() ([]string, error) {
	return queryStrings(s.db, "SELECT pattern FROM exclusion_filters")
}

// Close closes the database connection
func (s *AnnotationsStore) Close() error {
	return s.db.Close()
}
