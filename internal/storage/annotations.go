package storage

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// Tag represents a tag with its category
type Tag struct {
	Name     string `json:"name"`
	Category string `json:"category"`
}

const (
	AnnotationCategoryHuman = "human"
	AnnotationCategoryAgent = "agent"
)

// Comment represents a comment on an event
type Comment struct {
	ID        int64     `json:"id"`
	EventID   string    `json:"event_id"`
	Comment   string    `json:"comment"`
	Category  string    `json:"category"`
	CreatedAt time.Time `json:"created_at"`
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
	CommentCount       int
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

// NewAnnotationsStore opens or creates the annotations SQLite database
func NewAnnotationsStore(caseDir string) (*AnnotationsStore, error) {
	dbPath := filepath.Join(caseDir, "annotations.sqlite")
	db, err := sql.Open("sqlite3", dbPath+"?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000")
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
			PRIMARY KEY (event_id, tag)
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

		CREATE TABLE IF NOT EXISTS exports (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			selection_id INTEGER,
			query_params TEXT,
			format TEXT,
			output_path TEXT,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS exclusion_filters (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			pattern TEXT NOT NULL UNIQUE,
			filter_type TEXT NOT NULL DEFAULT 'entity',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		);
	`

	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}

	// Add provenance columns to databases created by older versions.
	_, _ = s.db.Exec("ALTER TABLE tags ADD COLUMN category TEXT DEFAULT 'human'")
	_, _ = s.db.Exec("ALTER TABLE comments ADD COLUMN category TEXT DEFAULT 'human'")
	_, _ = s.db.Exec("ALTER TABLE bookmarks ADD COLUMN category TEXT DEFAULT 'human'")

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

	if err := s.migrateBookmarkPrimaryKey(); err != nil {
		return err
	}

	_, err = s.db.Exec(`
		CREATE INDEX IF NOT EXISTS idx_tags_category ON tags(category);
		CREATE INDEX IF NOT EXISTS idx_comments_category ON comments(category);
		CREATE INDEX IF NOT EXISTS idx_bookmarks_category ON bookmarks(category);
	`)
	return err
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
	rows, err := s.db.Query("SELECT tag, category FROM tags WHERE event_id = ?", eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tags []Tag
	for rows.Next() {
		var tag Tag
		if err := rows.Scan(&tag.Name, &tag.Category); err != nil {
			return nil, err
		}
		// Default to "human" if category is empty
		if tag.Category == "" {
			tag.Category = "human"
		}
		tags = append(tags, tag)
	}
	return tags, rows.Err()
}

// GetTagNames returns just the tag names for an event (backward compatibility)
func (s *AnnotationsStore) GetTagNames(eventID string) ([]string, error) {
	tags, err := s.GetTags(eventID)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(tags))
	for i, tag := range tags {
		names[i] = tag.Name
	}
	return names, nil
}

// AddTag adds a tag to an event with optional category
func (s *AnnotationsStore) AddTag(eventID, tag, category string) error {
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		"INSERT OR REPLACE INTO tags (event_id, tag, category) VALUES (?, ?, ?)",
		eventID, tag, category,
	)
	return err
}

// DeleteTag removes a tag from an event
func (s *AnnotationsStore) DeleteTag(eventID, tag string) error {
	_, err := s.db.Exec(
		"DELETE FROM tags WHERE event_id = ? AND tag = ?",
		eventID, tag,
	)
	return err
}

// GetAllTagsWithCounts returns all unique tags with their usage counts
func (s *AnnotationsStore) GetAllTagsWithCounts() (map[string]int64, error) {
	rows, err := s.db.Query("SELECT tag, COUNT(*) as count FROM tags GROUP BY tag ORDER BY count DESC")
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

// DeleteAllTags removes all tags for all events
func (s *AnnotationsStore) DeleteAllTags() error {
	_, err := s.db.Exec("DELETE FROM tags")
	return err
}

// Comment operations

// GetComments returns all comments for an event
func (s *AnnotationsStore) GetComments(eventID string) ([]Comment, error) {
	rows, err := s.db.Query(
		"SELECT id, event_id, comment, category, created_at FROM comments WHERE event_id = ? ORDER BY created_at",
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
		if err := rows.Scan(&c.ID, &c.EventID, &c.Comment, &c.Category, &createdAt); err != nil {
			return nil, err
		}
		c.CreatedAt, err = parseSQLiteTimestamp(createdAt)
		if err != nil {
			return nil, fmt.Errorf("parse comment timestamp: %w", err)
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
	_, err = s.db.Exec(
		"INSERT INTO comments (event_id, comment, category) VALUES (?, ?, ?)",
		eventID, comment, category,
	)
	return err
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
	_, err = s.db.Exec(
		`INSERT INTO bookmarks (event_id, label, category) VALUES (?, ?, ?)
		 ON CONFLICT(event_id, category) DO UPDATE SET label = excluded.label`,
		eventID, label, category,
	)
	return err
}

// DeleteBookmark removes a bookmark
func (s *AnnotationsStore) DeleteBookmark(eventID string) error {
	return s.DeleteBookmarkWithCategory(eventID, AnnotationCategoryHuman)
}

// DeleteBookmarkWithCategory removes a bookmark with the given provenance.
func (s *AnnotationsStore) DeleteBookmarkWithCategory(eventID, category string) error {
	category, err := normalizeAnnotationCategory(category)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("DELETE FROM bookmarks WHERE event_id = ? AND category = ?", eventID, category)
	return err
}

// IsBookmarked checks if an event is bookmarked
func (s *AnnotationsStore) IsBookmarked(eventID string) (bool, error) {
	var count int
	err := s.db.QueryRow(
		"SELECT COUNT(*) FROM bookmarks WHERE event_id = ?",
		eventID,
	).Scan(&count)
	return count > 0, err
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

	// Check bookmark
	bookmarked, err := s.IsBookmarked(eventID)
	if err != nil {
		return nil, err
	}
	annotations.Bookmarked = bookmarked
	bookmarkRows, err := s.db.Query("SELECT category FROM bookmarks WHERE event_id = ? ORDER BY category", eventID)
	if err != nil {
		return nil, err
	}
	for bookmarkRows.Next() {
		var category string
		if err := bookmarkRows.Scan(&category); err != nil {
			bookmarkRows.Close()
			return nil, err
		}
		annotations.BookmarkCategories = append(annotations.BookmarkCategories, category)
	}
	if err := bookmarkRows.Close(); err != nil {
		return nil, err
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
	_, err := s.db.Exec(
		"INSERT OR IGNORE INTO selection_events (selection_id, event_id) VALUES (?, ?)",
		selectionID, eventID,
	)
	return err
}

// RemoveFromSelection removes an event from a selection
func (s *AnnotationsStore) RemoveFromSelection(selectionID int64, eventID string) error {
	_, err := s.db.Exec(
		"DELETE FROM selection_events WHERE selection_id = ? AND event_id = ?",
		selectionID, eventID,
	)
	return err
}

// GetEventIDsByTags returns event IDs that have the specified tags
// tagLogic can be "or" (any of the tags) or "and" (all of the tags)
func (s *AnnotationsStore) GetEventIDsByTags(tags []string, tagLogic string) ([]string, error) {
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

// AddExclusionFilter adds a new exclusion filter pattern
func (s *AnnotationsStore) AddExclusionFilter(pattern, filterType string) (int64, error) {
	result, err := s.db.Exec(
		"INSERT OR IGNORE INTO exclusion_filters (pattern, filter_type) VALUES (?, ?)",
		pattern, filterType,
	)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// RemoveExclusionFilter removes an exclusion filter by ID
func (s *AnnotationsStore) RemoveExclusionFilter(id int64) error {
	_, err := s.db.Exec("DELETE FROM exclusion_filters WHERE id = ?", id)
	return err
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
