package storage

import (
	"database/sql"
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

// Comment represents a user comment on an event
type Comment struct {
	ID        int64     `json:"id"`
	EventID   string    `json:"event_id"`
	Comment   string    `json:"comment"`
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
	Tags         []Tag
	Bookmarked   bool
	CommentCount int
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
			category TEXT DEFAULT 'human',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (event_id, tag)
		);
		
		CREATE INDEX IF NOT EXISTS idx_tags_category ON tags(category);

		CREATE TABLE IF NOT EXISTS comments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT NOT NULL,
			comment TEXT NOT NULL,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_comments_event_id ON comments(event_id);

		CREATE TABLE IF NOT EXISTS bookmarks (
			event_id TEXT PRIMARY KEY,
			label TEXT,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP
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

	// Try to add category column if it doesn't exist (for existing databases)
	// This will fail if column already exists, which we ignore
	_, _ = s.db.Exec("ALTER TABLE tags ADD COLUMN category TEXT DEFAULT 'human'")

	// Update existing tags to have 'human' category if they don't have one
	_, _ = s.db.Exec("UPDATE tags SET category = 'human' WHERE category IS NULL OR category = ''")

	return nil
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
	// Default to "human" if category is empty
	if category == "" {
		category = "human"
	}
	_, err := s.db.Exec(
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
		"SELECT id, event_id, comment, created_at FROM comments WHERE event_id = ? ORDER BY created_at",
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
		if err := rows.Scan(&c.ID, &c.EventID, &c.Comment, &createdAt); err != nil {
			return nil, err
		}
		c.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
		comments = append(comments, c)
	}
	return comments, rows.Err()
}

// AddComment adds a comment to an event
func (s *AnnotationsStore) AddComment(eventID, comment string) error {
	_, err := s.db.Exec(
		"INSERT INTO comments (event_id, comment) VALUES (?, ?)",
		eventID, comment,
	)
	return err
}

// Bookmark operations

// SetBookmark bookmarks an event
func (s *AnnotationsStore) SetBookmark(eventID, label string) error {
	_, err := s.db.Exec(
		"INSERT OR REPLACE INTO bookmarks (event_id, label) VALUES (?, ?)",
		eventID, label,
	)
	return err
}

// DeleteBookmark removes a bookmark
func (s *AnnotationsStore) DeleteBookmark(eventID string) error {
	_, err := s.db.Exec("DELETE FROM bookmarks WHERE event_id = ?", eventID)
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

		bookmarkRows, err := s.db.Query("SELECT event_id FROM bookmarks WHERE event_id IN ("+placeholders+")", args...)
		if err != nil {
			return nil, err
		}
		for bookmarkRows.Next() {
			var eventID string
			if err := bookmarkRows.Scan(&eventID); err != nil {
				bookmarkRows.Close()
				return nil, err
			}
			result[eventID].Bookmarked = true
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
		sel.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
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

// GetBookmarkedEventIDs returns all bookmarked event IDs
func (s *AnnotationsStore) GetBookmarkedEventIDs() ([]string, error) {
	rows, err := s.db.Query("SELECT event_id FROM bookmarks")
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

// GetTaggedEventIDs returns all event IDs that have at least one tag
func (s *AnnotationsStore) GetTaggedEventIDs() ([]string, error) {
	rows, err := s.db.Query("SELECT DISTINCT event_id FROM tags")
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
		f.CreatedAt, _ = time.Parse(time.RFC3339, createdAt)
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
