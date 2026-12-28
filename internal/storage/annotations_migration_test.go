package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"
)

// Schema fragments of earlier releases, copied from their migrate() with
// "IF NOT EXISTS" left out. Each historical shape below combines them into the
// database that release created for a new case.
const (
	// 1a4aac8, the first release.
	historicTagsWithoutCategory = `CREATE TABLE tags (
		event_id TEXT NOT NULL,
		tag TEXT NOT NULL,
		created_at TEXT DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (event_id, tag)
	);`
	historicCommentsWithoutCategory = `CREATE TABLE comments (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		event_id TEXT NOT NULL,
		comment TEXT NOT NULL,
		created_at TEXT DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX idx_comments_event_id ON comments(event_id);`
	historicBookmarksPerEvent = `CREATE TABLE bookmarks (
		event_id TEXT PRIMARY KEY,
		label TEXT,
		created_at TEXT DEFAULT CURRENT_TIMESTAMP
	);`
	historicSelections = `CREATE TABLE selections (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL UNIQUE,
		created_at TEXT DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE selection_events (
		selection_id INTEGER NOT NULL,
		event_id TEXT NOT NULL,
		PRIMARY KEY (selection_id, event_id),
		FOREIGN KEY (selection_id) REFERENCES selections(id) ON DELETE CASCADE
	);`
	// New databases had this unused table until 7467990 (#93).
	historicExports = `CREATE TABLE exports (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		selection_id INTEGER,
		query_params TEXT,
		format TEXT,
		output_path TEXT,
		created_at TEXT DEFAULT CURRENT_TIMESTAMP
	);`
	historicExclusionFilters = `CREATE TABLE exclusion_filters (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		pattern TEXT NOT NULL UNIQUE,
		filter_type TEXT NOT NULL DEFAULT 'entity',
		created_at TEXT DEFAULT CURRENT_TIMESTAMP
	);`

	// 5631af1: tags gained a nullable category.
	historicTagsNullableCategory = `CREATE TABLE tags (
		event_id TEXT NOT NULL,
		tag TEXT NOT NULL,
		category TEXT DEFAULT 'human',
		created_at TEXT DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (event_id, tag)
	);
	CREATE INDEX idx_tags_category ON tags(category);`

	// d94dfeb: categories on comments and bookmarks, and one bookmark per
	// category; the tag key did not include the category yet.
	historicTagsKeyedWithoutCategory = `CREATE TABLE tags (
		event_id TEXT NOT NULL,
		tag TEXT NOT NULL,
		category TEXT NOT NULL DEFAULT 'human',
		created_at TEXT DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (event_id, tag)
	);`
	historicComments = `CREATE TABLE comments (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		event_id TEXT NOT NULL,
		comment TEXT NOT NULL,
		category TEXT NOT NULL DEFAULT 'human',
		created_at TEXT DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX idx_comments_event_id ON comments(event_id);`
	historicBookmarks = `CREATE TABLE bookmarks (
		event_id TEXT NOT NULL,
		label TEXT,
		category TEXT NOT NULL DEFAULT 'human',
		created_at TEXT DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (event_id, category)
	);`
	historicCategoryIndexes = `
	CREATE INDEX idx_tags_category ON tags(category);
	CREATE INDEX idx_comments_category ON comments(category);
	CREATE INDEX idx_bookmarks_category ON bookmarks(category);`

	// 3e903fa (#44): the tag key includes the category; agent provenance.
	historicTags = `CREATE TABLE tags (
		event_id TEXT NOT NULL,
		tag TEXT NOT NULL,
		category TEXT NOT NULL DEFAULT 'human',
		created_at TEXT DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (event_id, tag, category)
	);`
	historicProvenanceIndexes = `
	CREATE INDEX idx_annotation_provenance_event
		ON annotation_provenance(event_id, annotation_type);
	CREATE INDEX idx_annotation_provenance_run
		ON annotation_provenance(run_id, id);
	CREATE INDEX idx_annotation_provenance_scenario
		ON annotation_provenance(scenario_id, id);
	CREATE INDEX idx_annotation_provenance_seed
		ON annotation_provenance(seed_event_id, id);`
	historicProvenanceWithoutMutations = `CREATE TABLE annotation_provenance (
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
		created_at TEXT DEFAULT CURRENT_TIMESTAMP
	);` + historicProvenanceIndexes

	// a1b4a1d (#46): mutation records for undo.
	historicProvenanceWithoutDigest = `CREATE TABLE annotation_provenance (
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
		created_at TEXT DEFAULT CURRENT_TIMESTAMP
	);` + historicProvenanceIndexes

	// 268d536 (#56): case dispositions.
	historicCaseDispositions = `CREATE TABLE case_dispositions (
		event_id TEXT PRIMARY KEY,
		status TEXT NOT NULL CHECK(status IN ('active', 'dismissed')),
		reason TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '',
		category TEXT NOT NULL DEFAULT 'human' CHECK(category = 'human'),
		created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
		preserve_tag_on_restore BOOLEAN NOT NULL DEFAULT 0
	);
	CREATE INDEX idx_case_dispositions_status
		ON case_dispositions(status, event_id);
	CREATE TABLE case_disposition_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		event_id TEXT NOT NULL,
		status TEXT NOT NULL CHECK(status IN ('active', 'dismissed')),
		reason TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '',
		category TEXT NOT NULL DEFAULT 'human' CHECK(category = 'human'),
		created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX idx_case_disposition_history_event
		ON case_disposition_history(event_id, id);`

	// be484eb (#66): structured AI assessments.
	historicAIAssessments = `CREATE TABLE ai_assessments (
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
	CREATE INDEX idx_ai_assessments_effective
		ON ai_assessments(event_id, scenario_id, dry_run, reverted_at, updated_at, id);
	CREATE INDEX idx_ai_assessments_run
		ON ai_assessments(run_id, reverted_at, id);
	CREATE TABLE ai_assessment_evidence (
		assessment_id INTEGER NOT NULL,
		event_id TEXT NOT NULL,
		position INTEGER NOT NULL,
		PRIMARY KEY (assessment_id, event_id),
		FOREIGN KEY (assessment_id) REFERENCES ai_assessments(id) ON DELETE CASCADE
	);
	CREATE INDEX idx_ai_assessment_evidence_event
		ON ai_assessment_evidence(event_id, assessment_id);`

	// 1f8a0f3 (#83): the comment provenance lookup index.
	historicProvenanceRowIndex = `CREATE INDEX idx_annotation_provenance_row
		ON annotation_provenance(annotation_row_id, annotation_type, id);`

	// b637ad0 (#112): the payload digest of agent comments. This is the schema
	// of every release since.
	historicProvenance = `CREATE TABLE annotation_provenance (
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
	);` + historicProvenanceIndexes
)

// Rows written by earlier releases. Each shape seeds the rows its schema can
// hold; timestamps are fixed so that the legacy bookmark heuristic is decided by
// the data alone.
const (
	historicSeedWithoutCategories = `
	INSERT INTO tags (event_id, tag, created_at) VALUES ('event-1', 'reviewed', '2026-01-09 10:00:00');
	INSERT INTO comments (event_id, comment, created_at) VALUES ('event-1', 'analyst note', '2026-01-09 10:00:01');
	INSERT INTO comments (event_id, comment, created_at) VALUES ('event-2', '[AI agent] automated note', '2026-01-09 10:00:02');
	INSERT INTO bookmarks (event_id, label, created_at) VALUES ('event-1', 'important', '2026-01-09 10:00:03');`
	// An agent tag and bookmark written with the agent comment above, which
	// the legacy backfill recognizes as agent annotations.
	historicSeedAgentTagWithoutOtherCategories = `
	INSERT INTO tags (event_id, tag, category, created_at) VALUES ('event-2', 'suspicious', 'agent:triage', '2026-01-09 10:00:02');
	INSERT INTO bookmarks (event_id, label, created_at) VALUES ('event-2', 'automated', '2026-01-09 10:00:07');`
	// Categorized rows that look like legacy agent rows: the backfill must not
	// run on them and relabel the analyst's comment and bookmark.
	historicSeedCategorized = `
	INSERT INTO tags (event_id, tag, category, created_at) VALUES ('event-1', 'reviewed', 'human', '2026-07-17 10:00:00');
	INSERT INTO tags (event_id, tag, category, created_at) VALUES ('event-2', 'suspicious', 'agent', '2026-07-17 10:00:00');
	INSERT INTO comments (event_id, comment, category, created_at) VALUES ('event-1', '[AI agent] pasted by an analyst', 'human', '2026-07-17 10:00:01');
	INSERT INTO comments (event_id, comment, category, created_at) VALUES ('event-2', '[AI agent] automated note', 'agent', '2026-07-17 10:00:02');
	INSERT INTO bookmarks (event_id, label, category, created_at) VALUES ('event-2', 'automated', 'agent', '2026-07-17 10:00:03');
	INSERT INTO bookmarks (event_id, label, category, created_at) VALUES ('event-2', 'analyst bookmark', 'human', '2026-07-17 10:00:04');`
	historicSeedSelectionsAndFilters = `
	INSERT INTO selections (id, name) VALUES (1, 'case set');
	INSERT INTO selection_events (selection_id, event_id) VALUES (1, 'event-1');
	INSERT INTO exclusion_filters (pattern, filter_type) VALUES ('noise', 'entity');`
	historicSeedExports = `
	INSERT INTO exports (selection_id, format) VALUES (1, 'csv');`
	// The same tag text from an analyst and an agent, attributed to run-1.
	historicSeedSharedTagProvenance = `
	INSERT INTO tags (event_id, tag, category, created_at) VALUES ('event-1', 'suspicious', 'human', '2026-08-07 10:00:00');
	INSERT INTO tags (event_id, tag, category, created_at) VALUES ('event-1', 'suspicious', 'agent', '2026-08-07 10:00:00');
	INSERT INTO annotation_provenance (annotation_type, event_id, value, run_id, scenario_id)
		VALUES ('tag', 'event-1', 'suspicious', 'run-1', 'scenario-1');
	INSERT INTO annotation_provenance (annotation_type, annotation_row_id, event_id, value, run_id, scenario_id)
		VALUES ('comment', 2, 'event-2', '[AI agent] automated note', 'run-1', 'scenario-1');`
	// A release before #106 removed this agent bookmark without ending its
	// provenance; opening the database ends it.
	historicSeedRemovedBookmarkProvenance = `
	INSERT INTO annotation_provenance (annotation_type, event_id, value, run_id, scenario_id, mutation_recorded, mutation_created)
		VALUES ('bookmark', 'event-3', 'gone', 'run-2', 'scenario-1', 1, 1);`
	historicSeedDisposition = `
	INSERT INTO tags (event_id, tag, category, created_at) VALUES ('event-4', 'case:not-relevant', 'human', '2026-08-12 10:00:00');
	INSERT INTO case_dispositions (event_id, status, reason, note, created_at, updated_at, preserve_tag_on_restore)
		VALUES ('event-4', 'dismissed', 'false_positive', 'known scanner', '2026-08-12 10:00:00', '2026-08-12 10:00:00', 1);
	INSERT INTO case_disposition_history (event_id, status, reason, note, created_at)
		VALUES ('event-4', 'dismissed', 'false_positive', 'known scanner', '2026-08-12 10:00:00');`
	historicSeedAIAssessment = `
	INSERT INTO ai_assessments (id, event_id, run_id, scenario_id, verdict, confidence, summary, schema_version, created_at, updated_at)
		VALUES (1, 'event-2', 'run-1', 'scenario-1', 'suspicious', 0.8, 'Unexpected service.', 1, '2026-09-01 10:00:00', '2026-09-01 10:00:00');
	INSERT INTO ai_assessment_evidence (assessment_id, event_id, position) VALUES (1, 'event-1', 0);`
	historicSeedCommentDigest = `
	UPDATE annotation_provenance SET payload_digest = 'digest-1' WHERE annotation_type = 'comment';`
	// Releases since #106 ended such provenance when they opened the database.
	historicSeedEndedBookmarkProvenance = `
	UPDATE annotation_provenance SET reverted_at = '2026-10-22T10:00:00Z' WHERE annotation_type = 'bookmark';`
)

// annotationContentQueries render the analyst-visible content of every table so
// that an upgraded database can be compared with what it should hold. They
// name every column an upgrade adds, so they also fail if one is missing.
var annotationContentQueries = map[string]string{
	"tags":      "SELECT event_id || ' ' || tag || ' ' || category FROM tags ORDER BY event_id, tag, category",
	"comments":  "SELECT event_id || ' ' || category || ' ' || comment FROM comments ORDER BY id",
	"bookmarks": "SELECT event_id || ' ' || category || ' ' || COALESCE(label, '') FROM bookmarks ORDER BY event_id, category",
	"annotation_provenance": `SELECT annotation_type || ' ' || event_id || ' ' || value || ' ' || run_id ||
		' recorded=' || mutation_recorded || ' created=' || mutation_created ||
		' previous=' || previous_exists || ':' || COALESCE(previous_value, '-') ||
		' open=' || (reverted_at IS NULL) || ' digest=' || COALESCE(payload_digest, '-')
		FROM annotation_provenance ORDER BY id`,
	"selections":        "SELECT s.name || ' ' || e.event_id FROM selections s JOIN selection_events e ON e.selection_id = s.id ORDER BY 1",
	"exclusion_filters": "SELECT pattern || ' ' || filter_type FROM exclusion_filters ORDER BY id",
	"case_dispositions": `SELECT event_id || ' ' || status || ' ' || reason || ' ' || note || ' ' || category ||
		' preserve=' || preserve_tag_on_restore FROM case_dispositions ORDER BY event_id`,
	"case_disposition_history": "SELECT event_id || ' ' || status || ' ' || reason FROM case_disposition_history ORDER BY id",
	"ai_assessments":           "SELECT event_id || ' ' || run_id || ' ' || verdict || ' reverted=' || (reverted_at IS NOT NULL) FROM ai_assessments ORDER BY id",
	"ai_assessment_evidence":   "SELECT assessment_id || ' ' || event_id || ' ' || position FROM ai_assessment_evidence ORDER BY assessment_id, position",
}

type historicAnnotationSchema struct {
	name string
	ddl  []string
	seed []string
	// want is the content of each table after opening, as rendered by
	// annotationContentQueries; tables that are not listed must be empty.
	want map[string][]string
	// exports is true for shapes that still have the unused exports table.
	exports bool
}

var (
	wantHistoricCategorizedContent = map[string][]string{
		"tags": {"event-1 reviewed human", "event-2 suspicious agent"},
		"comments": {
			"event-1 human [AI agent] pasted by an analyst",
			"event-2 agent [AI agent] automated note",
		},
		"bookmarks":         {"event-2 agent automated", "event-2 human analyst bookmark"},
		"selections":        {"case set event-1"},
		"exclusion_filters": {"noise entity"},
	}
	wantHistoricProvenance = []string{
		"tag event-1 suspicious run-1 recorded=0 created=0 previous=0:- open=1 digest=-",
		"comment event-2 [AI agent] automated note run-1 recorded=0 created=0 previous=0:- open=1 digest=-",
		"bookmark event-3 gone run-2 recorded=1 created=1 previous=0:- open=0 digest=-",
	}
)

// historicContent returns base with the given tables replaced.
func historicContent(base map[string][]string, tables map[string][]string) map[string][]string {
	content := make(map[string][]string, len(base)+len(tables))
	for table, rows := range base {
		content[table] = rows
	}
	for table, rows := range tables {
		content[table] = rows
	}
	return content
}

// historicAnnotationSchemas lists the database every release created for a new
// case, oldest first. Releases between the named commits created the same
// schema as the first commit named.
func historicAnnotationSchemas() []historicAnnotationSchema {
	categorized := []string{historicSeedCategorized, historicSeedSelectionsAndFilters}
	withProvenance := append(append([]string{}, categorized...), historicSeedSharedTagProvenance)
	sharedTags := []string{
		"event-1 reviewed human", "event-1 suspicious agent", "event-1 suspicious human", "event-2 suspicious agent",
	}
	withDispositions := historicContent(wantHistoricCategorizedContent, map[string][]string{
		"tags":                     append(append([]string{}, sharedTags...), "event-4 case:not-relevant human"),
		"annotation_provenance":    wantHistoricProvenance,
		"case_dispositions":        {"event-4 dismissed false_positive known scanner human preserve=1"},
		"case_disposition_history": {"event-4 dismissed false_positive"},
	})
	withAssessments := historicContent(withDispositions, map[string][]string{
		"ai_assessments":         {"event-2 run-1 suspicious reverted=0"},
		"ai_assessment_evidence": {"1 event-1 0"},
	})
	assessmentSeeds := append(append([]string{}, withProvenance...),
		historicSeedRemovedBookmarkProvenance, historicSeedDisposition, historicSeedAIAssessment)

	return []historicAnnotationSchema{
		{
			name: "first release (1a4aac8)",
			ddl: []string{
				historicTagsWithoutCategory, historicCommentsWithoutCategory, historicBookmarksPerEvent,
				historicSelections, historicExports, historicExclusionFilters,
			},
			seed: []string{historicSeedWithoutCategories, historicSeedSelectionsAndFilters, historicSeedExports},
			want: map[string][]string{
				"tags":              {"event-1 reviewed human"},
				"comments":          {"event-1 human analyst note", "event-2 agent [AI agent] automated note"},
				"bookmarks":         {"event-1 human important"},
				"selections":        {"case set event-1"},
				"exclusion_filters": {"noise entity"},
			},
			exports: true,
		},
		{
			name: "tag categories (5631af1 to b94652f)",
			ddl: []string{
				historicTagsNullableCategory, historicCommentsWithoutCategory, historicBookmarksPerEvent,
				historicSelections, historicExports, historicExclusionFilters,
			},
			seed: []string{
				historicSeedWithoutCategories, historicSeedAgentTagWithoutOtherCategories,
				historicSeedSelectionsAndFilters, historicSeedExports,
			},
			want: map[string][]string{
				"tags":              {"event-1 reviewed human", "event-2 suspicious agent"},
				"comments":          {"event-1 human analyst note", "event-2 agent [AI agent] automated note"},
				"bookmarks":         {"event-1 human important", "event-2 agent automated"},
				"selections":        {"case set event-1"},
				"exclusion_filters": {"noise entity"},
			},
			exports: true,
		},
		{
			name: "categories on every annotation (d94dfeb)",
			ddl: []string{
				historicTagsKeyedWithoutCategory, historicComments, historicBookmarks,
				historicSelections, historicExports, historicExclusionFilters, historicCategoryIndexes,
			},
			seed:    append(append([]string{}, categorized...), historicSeedExports),
			want:    wantHistoricCategorizedContent,
			exports: true,
		},
		{
			name: "agent provenance (3e903fa, #44)",
			ddl: []string{
				historicTags, historicComments, historicBookmarks, historicSelections, historicExports,
				historicExclusionFilters, historicProvenanceWithoutMutations, historicCategoryIndexes,
			},
			seed: append(append([]string{}, withProvenance...), historicSeedExports),
			want: historicContent(wantHistoricCategorizedContent, map[string][]string{
				"tags":                  sharedTags,
				"annotation_provenance": wantHistoricProvenance[:2],
			}),
			exports: true,
		},
		{
			name: "mutation records (a1b4a1d to ba78d5a, #46)",
			ddl: []string{
				historicTags, historicComments, historicBookmarks, historicSelections, historicExports,
				historicExclusionFilters, historicProvenanceWithoutDigest, historicCategoryIndexes,
			},
			seed: append(append([]string{}, withProvenance...), historicSeedRemovedBookmarkProvenance, historicSeedExports),
			want: historicContent(wantHistoricCategorizedContent, map[string][]string{
				"tags":                  sharedTags,
				"annotation_provenance": wantHistoricProvenance,
			}),
			exports: true,
		},
		{
			name: "case dispositions (268d536 to b1266d1, #56)",
			ddl: []string{
				historicTags, historicComments, historicBookmarks, historicSelections, historicExports,
				historicExclusionFilters, historicProvenanceWithoutDigest, historicCategoryIndexes,
				historicCaseDispositions,
			},
			seed: append(append([]string{}, withProvenance...),
				historicSeedRemovedBookmarkProvenance, historicSeedDisposition, historicSeedExports),
			want:    withDispositions,
			exports: true,
		},
		{
			name: "AI assessments (be484eb to e99da6b, #66)",
			ddl: []string{
				historicTags, historicComments, historicBookmarks, historicSelections, historicExports,
				historicExclusionFilters, historicProvenanceWithoutDigest, historicCategoryIndexes,
				historicCaseDispositions, historicAIAssessments,
			},
			seed:    append(append([]string{}, assessmentSeeds...), historicSeedExports),
			want:    withAssessments,
			exports: true,
		},
		{
			// 1f8a0f3 added the index; 7467990 stopped creating exports.
			name: "provenance row index (7467990 to 86641f6, #83 and #93)",
			ddl: []string{
				historicTags, historicComments, historicBookmarks, historicSelections,
				historicExclusionFilters, historicProvenanceWithoutDigest, historicProvenanceRowIndex,
				historicCategoryIndexes, historicCaseDispositions, historicAIAssessments,
			},
			seed: assessmentSeeds,
			want: withAssessments,
		},
		{
			name: "payload digests, current until versioning (b637ad0 to 4f3d2e6, #112)",
			ddl: []string{
				historicTags, historicComments, historicBookmarks, historicSelections,
				historicExclusionFilters, historicProvenance, historicProvenanceRowIndex,
				historicCategoryIndexes, historicCaseDispositions, historicAIAssessments,
			},
			seed: append(append([]string{}, assessmentSeeds...), historicSeedCommentDigest, historicSeedEndedBookmarkProvenance),
			want: historicContent(withAssessments, map[string][]string{
				"annotation_provenance": {
					wantHistoricProvenance[0],
					strings.Replace(wantHistoricProvenance[1], "digest=-", "digest=digest-1", 1),
					wantHistoricProvenance[2],
				},
			}),
		},
	}
}

// createHistoricAnnotationDatabase writes the database of an earlier release
// into dir, as that release's migrate() would have left it for a new case.
func createHistoricAnnotationDatabase(t *testing.T, dir string, schema historicAnnotationSchema) {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_journal_mode=WAL"))
	if err != nil {
		t.Fatalf("open historical database: %v", err)
	}
	defer db.Close()
	for _, statement := range append(append([]string{}, schema.ddl...), schema.seed...) {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("create historical database: %v\n%s", err, statement)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close historical database: %v", err)
	}
}

// annotationContent renders every table with annotationContentQueries.
func annotationContent(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	content := make(map[string][]string, len(annotationContentQueries))
	for table, query := range annotationContentQueries {
		rows, err := db.Query(query)
		if err != nil {
			t.Fatalf("read %s: %v", table, err)
		}
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				rows.Close()
				t.Fatalf("read %s: %v", table, err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatalf("read %s: %v", table, err)
		}
		rows.Close()
		content[table] = lines
	}
	return content
}

func requireAnnotationContent(t *testing.T, db *sql.DB, want map[string][]string) {
	t.Helper()
	got := annotationContent(t, db)
	for table := range annotationContentQueries {
		if strings.Join(got[table], "\n") != strings.Join(want[table], "\n") {
			t.Errorf("%s =\n  %s\nwant\n  %s", table, strings.Join(got[table], "\n  "), strings.Join(want[table], "\n  "))
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

// annotationSchemaShape describes the tables, columns, keys and indexes of db.
// Column order and constraints are left out: ALTER TABLE ADD COLUMN appends the
// column and cannot add every constraint a new table has, so an upgraded column
// may come last and lack a NOT NULL that a new database has. The store names
// every column it reads. The unused exports table of early releases is left
// out too.
func annotationSchemaShape(t *testing.T, db *sql.DB) []string {
	t.Helper()
	queryStrings := func(query string, args ...any) []string {
		rows, err := db.Query(query, args...)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		defer rows.Close()
		var values []string
		for rows.Next() {
			var value string
			if err := rows.Scan(&value); err != nil {
				t.Fatalf("%s: %v", query, err)
			}
			values = append(values, value)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return values
	}

	var shape []string
	tables := queryStrings(`SELECT name FROM sqlite_master
		WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'exports' ORDER BY name`)
	for _, table := range tables {
		columns := queryStrings("SELECT name || ' ' || type || ' pk=' || pk FROM pragma_table_info(?) ORDER BY name", table)
		shape = append(shape, "table "+table+" ("+strings.Join(columns, ", ")+")")
		for _, index := range queryStrings(`SELECT name || ' unique=' || "unique" || ' origin=' || origin
			FROM pragma_index_list(?) ORDER BY name`, table) {
			name := strings.Fields(index)[0]
			indexColumns := queryStrings("SELECT COALESCE(name, '?') FROM pragma_index_info(?) ORDER BY seqno", name)
			shape = append(shape, "index "+index+" on "+table+"("+strings.Join(indexColumns, ", ")+")")
		}
		for _, key := range queryStrings(`SELECT "table" || '(' || "to" || ') from ' || "from" || ' ' || on_delete
			FROM pragma_foreign_key_list(?) ORDER BY id, seq`, table) {
			shape = append(shape, "foreign key "+table+" -> "+key)
		}
	}
	return shape
}

func newAnnotationSchemaShape(t *testing.T) []string {
	t.Helper()
	store, err := NewAnnotationsStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	defer store.Close()
	return annotationSchemaShape(t, store.db)
}

func requireAnnotationSchemaShape(t *testing.T, db *sql.DB, want []string) {
	t.Helper()
	if got := annotationSchemaShape(t, db); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("schema after upgrade:\n  %s\nwant the schema of a new database:\n  %s",
			strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	var integrity string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check = %q, err = %v", integrity, err)
	}
}

// exerciseAnnotationStore writes through every store path that depends on a
// column or key an upgrade adds, and fails the test if one of them fails.
func exerciseAnnotationStore(t *testing.T, store *AnnotationsStore) {
	t.Helper()
	run := AnnotationProvenance{RunID: "run-exercise", ScenarioID: "scenario-1"}
	mustAnnotate(t, "AddTag(human)", store.AddTag("exercise", "same text", AnnotationCategoryHuman))
	mustAnnotate(t, "AddTagWithProvenance", store.AddTagWithProvenance("exercise", "same text", run))
	mustAnnotate(t, "SetBookmark(human)", store.SetBookmark("exercise", "analyst"))
	mustAnnotate(t, "SetBookmarkWithProvenance", store.SetBookmarkWithProvenance("exercise", "agent", run))
	if _, err := store.AddCommentWithProvenanceIfMissing("exercise", "[AI agent] exercise", run); err != nil {
		t.Fatalf("AddCommentWithProvenanceIfMissing() error = %v", err)
	}
	if _, err := store.DismissCaseEvent("exercise-dismissed", CaseDispositionReasonDuplicate, ""); err != nil {
		t.Fatalf("DismissCaseEvent() error = %v", err)
	}
	if _, err := store.UpsertAIAssessment(validAIAssessment("exercise", run.RunID, run.ScenarioID, time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC))); err != nil {
		t.Fatalf("UpsertAIAssessment() error = %v", err)
	}
	selectionID, err := store.CreateSelection("exercise set")
	if err != nil {
		t.Fatalf("CreateSelection() error = %v", err)
	}
	mustAnnotate(t, "AddToSelection", store.AddToSelection(selectionID, "exercise"))
	if _, _, err := store.AddExclusionFilter("exercise-noise", "path"); err != nil {
		t.Fatalf("AddExclusionFilter() error = %v", err)
	}
	if _, err := store.RevertAgentAnnotations(run.RunID); err != nil {
		t.Fatalf("RevertAgentAnnotations() error = %v", err)
	}
	tags, err := store.GetTags("exercise")
	if err != nil || len(tags) != 1 || tags[0].Category != AnnotationCategoryHuman {
		t.Fatalf("tags after undoing the run = %#v, err = %v; want the analyst's tag only", tags, err)
	}
	bookmarks, err := store.GetBookmarks("exercise")
	if err != nil || len(bookmarks) != 1 || bookmarks[0].Label != "analyst" {
		t.Fatalf("bookmarks after undoing the run = %#v, err = %v; want the analyst's bookmark only", bookmarks, err)
	}
}

// dataVersionWatcher holds one connection to a case database. PRAGMA
// data_version on that connection changes exactly when another connection
// commits a change to the database.
type dataVersionWatcher struct {
	db   *sql.DB
	conn *sql.Conn
}

func watchAnnotationDatabase(t *testing.T, dir string) *dataVersionWatcher {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_busy_timeout=5000"))
	if err != nil {
		t.Fatalf("open watcher: %v", err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		db.Close()
		t.Fatalf("open watcher connection: %v", err)
	}
	watcher := &dataVersionWatcher{db: db, conn: conn}
	t.Cleanup(watcher.close)
	return watcher
}

func (w *dataVersionWatcher) version(t *testing.T) int64 {
	t.Helper()
	var version int64
	if err := w.conn.QueryRowContext(context.Background(), "PRAGMA data_version").Scan(&version); err != nil {
		t.Fatalf("PRAGMA data_version: %v", err)
	}
	return version
}

func (w *dataVersionWatcher) close() {
	_ = w.conn.Close()
	_ = w.db.Close()
}

func requireSameDump(t *testing.T, what string, got, want map[string][]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d tables, want %d", what, len(got), len(want))
	}
	for table, wantRows := range want {
		if gotRows := got[table]; strings.Join(gotRows, "\n") != strings.Join(wantRows, "\n") {
			t.Fatalf("%s changed %s:\n got  %s\n want %s",
				what, table, strings.Join(gotRows, "\n      "), strings.Join(wantRows, "\n      "))
		}
	}
}

// Every release created its own schema for a new case and upgraded older ones
// on open. Opening a database of any earlier release must give the schema of a
// new database and keep or correctly classify every row; opening it again must
// change nothing and commit nothing.
func TestAnnotationsStoreOpensDatabasesOfEarlierReleases(t *testing.T) {
	newShape := newAnnotationSchemaShape(t)
	for _, schema := range historicAnnotationSchemas() {
		t.Run(schema.name, func(t *testing.T) {
			dir := t.TempDir()
			createHistoricAnnotationDatabase(t, dir, schema)
			legacy := watchAnnotationDatabase(t, dir)
			var hadExports int
			if err := legacy.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name = 'exports'").Scan(&hadExports); err != nil {
				t.Fatalf("inspect historical database: %v", err)
			}
			if (hadExports == 1) != schema.exports {
				t.Fatalf("historical database has exports table = %v, want %v", hadExports == 1, schema.exports)
			}
			legacy.close()

			store, err := NewAnnotationsStore(dir)
			if err != nil {
				t.Fatalf("NewAnnotationsStore() error = %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			requireAnnotationSchemaShape(t, store.db, newShape)
			requireAnnotationContent(t, store.db, schema.want)
			if schema.exports {
				var exports int
				if err := store.db.QueryRow("SELECT COUNT(*) FROM exports").Scan(&exports); err != nil || exports != 1 {
					t.Fatalf("exports rows = %d, err = %v; want the table kept as it was", exports, err)
				}
			}

			opened := dumpAnnotationDatabase(t, store)
			if err := store.Close(); err != nil {
				t.Fatalf("Close() error = %v", err)
			}
			watcher := watchAnnotationDatabase(t, dir)
			before := watcher.version(t)
			for opening := 1; opening <= 2; opening++ {
				reopened, err := NewAnnotationsStore(dir)
				if err != nil {
					t.Fatalf("reopen %d: %v", opening, err)
				}
				requireSameDump(t, fmt.Sprintf("reopen %d", opening), dumpAnnotationDatabase(t, reopened), opened)
				if err := reopened.Close(); err != nil {
					t.Fatalf("reopen %d: Close() error = %v", opening, err)
				}
			}
			if after := watcher.version(t); after != before {
				t.Fatalf("reopening an upgraded database committed a change (data_version %d -> %d)", before, after)
			}

			store, err = NewAnnotationsStore(dir)
			if err != nil {
				t.Fatalf("reopen for writes: %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			exerciseAnnotationStore(t, store)
			// The watcher must see the writes, or its silence above proves nothing.
			if after := watcher.version(t); after == before {
				t.Fatal("data_version did not change after writes; the watcher cannot detect commits")
			}
		})
	}
}

// The newest shape before versioning is the schema of version 2, which
// differs from version 1 only in a CHECK constraint that the shape leaves
// out: the first opening must leave its tables and rows as they are. Only
// versions 2 to 4 change it. Version 2 rebuilds the disposition tables to
// allow the confirmed status, which rewrites their schema entries and moves
// the history's sequence entry. Version 3 adds columns to comments and
// exclusion_filters, which rewrites their schema entries and leaves the new
// columns NULL in every row, and adds idx_comments_live. Version 4 adds the
// empty tag_merges table.
func TestAnnotationsStoreLeavesCurrentUnversionedDatabaseRows(t *testing.T) {
	schemas := historicAnnotationSchemas()
	current := schemas[len(schemas)-1]
	dir, version2 := t.TempDir(), t.TempDir()
	createHistoricAnnotationDatabase(t, dir, current)
	createAnnotationDatabaseAtVersion(t, version2, 2)
	if got, want := annotationSchemaShapeOfFile(t, dir), annotationSchemaShapeOfFile(t, version2); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the newest historical shape is not the schema of version 2:\n  %s\nwant\n  %s",
			strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	before := dumpAnnotationFile(t, dir)

	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	after := dumpAnnotationDatabase(t, store)
	// Leave out the columns version 3 added, which must be NULL.
	for table, added := range map[string]int{"comments": 1, "exclusion_filters": 4} {
		for index, row := range after[table] {
			for range added {
				row = strings.TrimSuffix(row, ", interface {}(nil)}") + "}"
			}
			after[table][index] = row
		}
	}
	if merges, found := after["tag_merges"]; !found || len(merges) != 0 {
		t.Fatalf("tag_merges after the first opening = %q (found %v), want an empty table", merges, found)
	}
	delete(after, "tag_merges")
	// Version 5 added the muted reasons and the case settings.
	for _, table := range []string{"muted_reasons", "case_settings"} {
		if rows, found := after[table]; !found || len(rows) != 0 {
			t.Fatalf("%s after the first opening = %q (found %v), want an empty table", table, rows, found)
		}
		delete(after, table)
	}
	for _, dump := range []map[string][]string{before, after} {
		// A versioned store records its schema version on this first opening.
		delete(dump, "pragma user_version")
		dump["sqlite_master"] = slices.DeleteFunc(dump["sqlite_master"], func(entry string) bool {
			return strings.Contains(entry, "case_disposition") ||
				strings.HasPrefix(entry, `[]interface {}{"table", "comments", `) ||
				strings.HasPrefix(entry, `[]interface {}{"table", "exclusion_filters", `) ||
				strings.HasPrefix(entry, `[]interface {}{"table", "tag_merges", `) ||
				strings.HasPrefix(entry, `[]interface {}{"table", "muted_reasons", `) ||
				strings.HasPrefix(entry, `[]interface {}{"table", "case_settings", `) ||
				strings.Contains(entry, "sqlite_autoindex_muted_reasons") ||
				strings.Contains(entry, "sqlite_autoindex_case_settings") ||
				strings.Contains(entry, "idx_comments_live")
		})
		slices.Sort(dump["sqlite_sequence"])
	}
	requireSameDump(t, "first opening", after, before)
}

func annotationSchemaShapeOfFile(t *testing.T, dir string) []string {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_busy_timeout=5000"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	return annotationSchemaShape(t, db)
}

// dumpAnnotationFile dumps a database without opening it through the store.
func dumpAnnotationFile(t *testing.T, dir string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_busy_timeout=5000"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	return dumpAnnotationDatabase(t, &AnnotationsStore{db: db})
}

var errInjectedStatementFailure = errors.New("injected statement failure")

// statementFailureInjector fails one chosen statement, counting the Exec and
// Query calls the store makes in order, the way a locked database, a full disk
// or an I/O error would fail it.
type statementFailureInjector struct {
	failAt atomic.Int64 // 1-based statement that fails; 0 disables injection
	issued atomic.Int64 // statements issued so far
	fired  atomic.Bool  // the injected failure was returned
}

func (i *statementFailureInjector) fail() bool {
	if i.issued.Add(1) != i.failAt.Load() {
		return false
	}
	i.fired.Store(true)
	return true
}

// statementFailureConnector opens real SQLite connections whose statements can
// fail as described on statementFailureInjector.
type statementFailureConnector struct {
	dsn      string
	injector *statementFailureInjector
}

func (c *statementFailureConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := (&sqlite3.SQLiteDriver{}).Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &statementFailureConn{SQLiteConn: conn.(*sqlite3.SQLiteConn), injector: c.injector}, nil
}

func (c *statementFailureConnector) Driver() driver.Driver { return &sqlite3.SQLiteDriver{} }

type statementFailureConn struct {
	*sqlite3.SQLiteConn
	injector *statementFailureInjector
}

func (c *statementFailureConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.injector.fail() {
		return nil, errInjectedStatementFailure
	}
	return c.SQLiteConn.ExecContext(ctx, query, args)
}

func (c *statementFailureConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.injector.fail() {
		return nil, errInjectedStatementFailure
	}
	return c.SQLiteConn.QueryContext(ctx, query, args)
}

// openStatementFailureStore opens the case database in dir with the store's
// connection settings, without migrating it.
func openStatementFailureStore(t *testing.T, dir string, injector *statementFailureInjector) *AnnotationsStore {
	t.Helper()
	db := sql.OpenDB(&statementFailureConnector{
		dsn:      sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate"),
		injector: injector,
	})
	t.Cleanup(func() { _ = db.Close() })
	return &AnnotationsStore{db: db}
}

// countMigrationStatements returns how many statements migrate() issues to
// upgrade a new copy of schema.
func countMigrationStatements(t *testing.T, schema historicAnnotationSchema) int64 {
	t.Helper()
	dir := t.TempDir()
	createHistoricAnnotationDatabase(t, dir, schema)
	injector := &statementFailureInjector{}
	store := openStatementFailureStore(t, dir, injector)
	if err := store.migrate(dir); err != nil {
		t.Fatalf("migrate() without an injected failure error = %v", err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	return injector.issued.Load()
}

// An upgrade can fail at any statement: the database is locked, the disk is
// full, the process is killed. Whatever it left behind, the next opening must
// succeed and give a working store with the schema of a new database.
func TestAnnotationsUpgradeFailingAtAnyStatementLeavesDatabaseOpenable(t *testing.T) {
	newShape := newAnnotationSchemaShape(t)
	for _, schema := range historicAnnotationSchemas() {
		t.Run(schema.name, func(t *testing.T) {
			statements := countMigrationStatements(t, schema)
			for failAt := int64(1); failAt <= statements; failAt++ {
				t.Run(fmt.Sprintf("statement %d of %d", failAt, statements), func(t *testing.T) {
					dir := t.TempDir()
					createHistoricAnnotationDatabase(t, dir, schema)
					injector := &statementFailureInjector{}
					injector.failAt.Store(failAt)
					failing := openStatementFailureStore(t, dir, injector)
					_ = failing.migrate(dir)
					if !injector.fired.Load() {
						t.Fatal("the injected failure was never returned")
					}
					if err := failing.db.Close(); err != nil {
						t.Fatalf("Close() error = %v", err)
					}

					store, err := NewAnnotationsStore(dir)
					if err != nil {
						t.Fatalf("opening after the failed upgrade: %v", err)
					}
					t.Cleanup(func() { _ = store.Close() })
					requireAnnotationSchemaShape(t, store.db, newShape)
					exerciseAnnotationStore(t, store)
				})
			}
		})
	}
}

// holdAnnotationWriteLock takes the write lock of the case database in dir, as
// a busy writer in another process holds it, until the test ends or release is
// called.
func holdAnnotationWriteLock(t *testing.T, dir string) (release func()) {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_journal_mode=WAL&_txlock=immediate"))
	if err != nil {
		t.Fatalf("open lock holder: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		db.Close()
		t.Fatalf("take the write lock: %v", err)
	}
	released := false
	release = func() {
		if released {
			return
		}
		released = true
		_ = tx.Rollback()
		_ = db.Close()
	}
	t.Cleanup(release)
	return release
}

// openAnnotationsStoreWithBusyTimeout opens the case database in dir like
// NewAnnotationsStore, but gives up on a locked database after a short wait.
func openAnnotationsStoreWithBusyTimeout(t *testing.T, dir string) (*AnnotationsStore, error) {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_journal_mode=WAL&_foreign_keys=on&_busy_timeout=100&_txlock=immediate"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	store := &AnnotationsStore{db: db}
	if err := store.migrate(dir); err != nil {
		db.Close()
		return nil, err
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, nil
}

// A database that needs no upgrade opens while another connection writes:
// the scan removal preview and an MCP stdio process open the store beside a
// service that has the case open.
func TestOpeningCurrentAnnotationsDatabaseNeedsNoWriteLock(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	mustAnnotate(t, "AddTag", store.AddTag("event-1", "reviewed", AnnotationCategoryHuman))
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	holdAnnotationWriteLock(t, dir)
	reader, err := openAnnotationsStoreWithBusyTimeout(t, dir)
	if err != nil {
		t.Fatalf("opening a current database while another connection writes: %v", err)
	}
	tags, err := reader.GetTags("event-1")
	if err != nil || len(tags) != 1 {
		t.Fatalf("GetTags() = %#v, err = %v", tags, err)
	}
}

// copyOpenAnnotationDatabase copies the database in from while a connection
// that has just written holds it open, as a copy of a case taken while a
// service had it open, or the files a killed service leaves: the copy has a
// -wal file with the latest write and a -shm file. A case that THOR Lens closed
// has neither, and SQLite cannot read a WAL database without its -shm file in
// a read-only folder at all.
func copyOpenAnnotationDatabase(t *testing.T, from string, to ...string) {
	t.Helper()
	holder, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(from, "annotations.sqlite"), "_journal_mode=WAL"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer holder.Close()
	conn, err := holder.Conn(context.Background())
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "UPDATE exclusion_filters SET filter_type = filter_type"); err != nil {
		t.Fatalf("write database: %v", err)
	}
	for _, dir := range to {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			data, err := os.ReadFile(filepath.Join(from, "annotations.sqlite"+suffix))
			if err != nil {
				t.Fatalf("copy database: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, "annotations.sqlite"+suffix), data, 0o644); err != nil {
				t.Fatalf("copy database: %v", err)
			}
		}
	}
}

// A case on read-only storage (an archive share, a mounted evidence copy) can
// be viewed: a database with the current schema opens and reads, and only
// writes fail. That holds for a database no build has recorded a schema
// version in yet, which is every database written before versioning; the
// next opening with write access records the version.
func TestReadOnlyCurrentAnnotationsDatabaseOpens(t *testing.T) {
	newVersion := func() int {
		store, err := NewAnnotationsStore(t.TempDir())
		if err != nil {
			t.Fatalf("NewAnnotationsStore() error = %v", err)
		}
		defer store.Close()
		var version int
		if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			t.Fatalf("PRAGMA user_version: %v", err)
		}
		return version
	}()
	schemas := historicAnnotationSchemas()
	current := schemas[len(schemas)-1]
	for _, readOnlyFolder := range []bool{false, true} {
		t.Run(fmt.Sprintf("read-only folder %v", readOnlyFolder), func(t *testing.T) {
			source := t.TempDir()
			createHistoricAnnotationDatabase(t, source, current)
			// Dumping a copy closes its last connection, which removes its -wal
			// and -shm files, so the expected content comes from a second copy.
			dir, reference := t.TempDir(), t.TempDir()
			copyOpenAnnotationDatabase(t, source, dir, reference)
			before := dumpAnnotationFile(t, reference)

			// setWritable lists the files each time: a writable opening removes
			// the -wal and -shm files when it closes.
			setWritable := func(writable bool) {
				t.Helper()
				fileMode, dirMode := os.FileMode(0o444), os.FileMode(0o555)
				if writable {
					fileMode, dirMode = 0o644, 0o755
				}
				if readOnlyFolder || writable {
					if err := os.Chmod(dir, dirMode); err != nil {
						t.Fatalf("chmod %s: %v", dir, err)
					}
				}
				files, err := filepath.Glob(filepath.Join(dir, "annotations.sqlite*"))
				if err != nil {
					t.Fatalf("list database files: %v", err)
				}
				for _, file := range files {
					if err := os.Chmod(file, fileMode); err != nil {
						t.Fatalf("chmod %s: %v", file, err)
					}
				}
			}
			setWritable(false)
			t.Cleanup(func() { setWritable(true) })
			if file, err := os.OpenFile(filepath.Join(dir, "annotations.sqlite"), os.O_WRONLY, 0); err == nil {
				_ = file.Close()
				t.Skip("the read-only file is still writable (running as root?)")
			}

			store, err := NewAnnotationsStore(dir)
			if err != nil {
				t.Fatalf("opening a read-only database with the current schema: %v", err)
			}
			requireAnnotationContent(t, store.db, current.want)
			err = store.AddTag("event-1", "new", AnnotationCategoryHuman)
			var sqliteErr sqlite3.Error
			if !errors.As(err, &sqliteErr) || sqliteErr.Code != sqlite3.ErrReadonly {
				t.Fatalf("AddTag() on a read-only database error = %v, want %v", err, sqlite3.ErrReadonly)
			}
			if err := store.Close(); err != nil {
				t.Fatalf("Close() error = %v", err)
			}

			setWritable(true)
			requireSameDump(t, "the read-only opening", dumpAnnotationFile(t, dir), before)
			store, err = NewAnnotationsStore(dir)
			if err != nil {
				t.Fatalf("opening the writable database: %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			var version int
			if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != newVersion {
				t.Fatalf("schema version after a writable opening = %d, err = %v; want %d", version, err, newVersion)
			}
		})
	}
}

// createAnnotationDatabaseAtVersion writes into dir the database that a build
// whose newest migration was annotationMigrations[version-1] creates for a
// new case, with the seed rows.
func createAnnotationDatabaseAtVersion(t *testing.T, dir string, version int, seed ...string) {
	t.Helper()
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(dir, "annotations.sqlite"), "_journal_mode=WAL"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	for index, migration := range annotationMigrations[:version] {
		if err := migration(tx); err != nil {
			t.Fatalf("migration to version %d: %v", index+1, err)
		}
	}
	for _, statement := range append([]string{fmt.Sprintf("PRAGMA user_version = %d", version)}, seed...) {
		if _, err := tx.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

// Migration 3 records who saved an exclusion filter (origin, client, and an
// agent run's run and scenario IDs) and gives comments a deleted_at time for
// a soft delete, NULL while the comment is live. Upgrading a version 2
// database keeps every filter and comment: the filters saved before it have
// no recorded origin, and every comment stays live. An index led by
// deleted_at serves the reads that will leave deleted comments out.
func TestAnnotationsMigration3RecordsExclusionOriginAndCommentDeletion(t *testing.T) {
	dir := t.TempDir()
	createAnnotationDatabaseAtVersion(t, dir, 2,
		`INSERT INTO exclusion_filters (pattern, filter_type) VALUES ('noise', 'entity'), ('C:\Temp', 'path')`,
		`INSERT INTO comments (event_id, comment, category) VALUES
			('event-1', 'analyst note', 'human'), ('event-2', '[AI agent] automated note', 'agent')`,
	)

	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("NewAnnotationsStore() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(annotationMigrations) {
		t.Fatalf("schema version = %d, err = %v; want %d", version, err, len(annotationMigrations))
	}

	requireLines := func(what, query string, want ...string) {
		t.Helper()
		got, err := queryStrings(store.db, query)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s =\n  %s\nwant\n  %s", what, strings.Join(got, "\n  "), strings.Join(want, "\n  "))
		}
	}
	const columns = `SELECT name || ' ' || type || ' notnull=' || "notnull" || ' default=' || COALESCE(dflt_value, '-')
		FROM pragma_table_info('%s') ORDER BY cid`
	requireLines("exclusion_filters columns", fmt.Sprintf(columns, "exclusion_filters"),
		"id INTEGER notnull=0 default=-",
		"pattern TEXT notnull=1 default=-",
		"filter_type TEXT notnull=1 default='entity'",
		"created_at TEXT notnull=0 default=CURRENT_TIMESTAMP",
		"origin TEXT notnull=0 default=-",
		"client TEXT notnull=0 default=-",
		"run_id TEXT notnull=0 default=-",
		"scenario_id TEXT notnull=0 default=-",
	)
	requireLines("comments columns", fmt.Sprintf(columns, "comments"),
		"id INTEGER notnull=0 default=-",
		"event_id TEXT notnull=1 default=-",
		"comment TEXT notnull=1 default=-",
		"category TEXT notnull=1 default='human'",
		"created_at TEXT notnull=0 default=CURRENT_TIMESTAMP",
		"deleted_at TEXT notnull=0 default=-",
	)
	requireLines("exclusion filters", `SELECT pattern || ' ' || filter_type || ' origin=' || COALESCE(origin, 'NULL') ||
		' client=' || COALESCE(client, 'NULL') || ' run=' || COALESCE(run_id, 'NULL') || ' scenario=' || COALESCE(scenario_id, 'NULL')
		FROM exclusion_filters ORDER BY id`,
		"noise entity origin=NULL client=NULL run=NULL scenario=NULL",
		`C:\Temp path origin=NULL client=NULL run=NULL scenario=NULL`,
	)
	requireLines("comments", "SELECT event_id || ' ' || comment || ' live=' || (deleted_at IS NULL) FROM comments ORDER BY id",
		"event-1 analyst note live=1", "event-2 [AI agent] automated note live=1")

	// Only an analyst or an agent saves a filter.
	if _, err := store.db.Exec(`INSERT INTO exclusion_filters (pattern, origin) VALUES ('forged', 'robot')`); err == nil ||
		!strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("saving a filter with origin 'robot' error = %v, want a CHECK constraint failure", err)
	}

	// The commented events of an origin come from the live-comment index alone.
	rows, err := store.db.Query(`EXPLAIN QUERY PLAN
		SELECT DISTINCT event_id FROM comments WHERE category IN ('human') AND deleted_at IS NULL`)
	if err != nil {
		t.Fatalf("query plan: %v", err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatalf("query plan: %v", err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("query plan: %v", err)
	}
	if !strings.Contains(strings.Join(plan, "\n"), "USING COVERING INDEX idx_comments_live") {
		t.Fatalf("the live commented events of an origin do not come from idx_comments_live:\n  %s", strings.Join(plan, "\n  "))
	}
}

// A version 2 database on read-only storage still opens, without the columns
// of version 3; the store knows they are missing, so a read can leave them
// out. The next writable opening upgrades it.
func TestReadOnlyVersion2AnnotationsDatabaseOpensWithoutVersion3Columns(t *testing.T) {
	source, dir := t.TempDir(), t.TempDir()
	createAnnotationDatabaseAtVersion(t, source, 2,
		`INSERT INTO exclusion_filters (pattern) VALUES ('noise')`,
		`INSERT INTO comments (event_id, comment) VALUES ('event-1', 'note')`,
	)
	// A WAL database is read with its -wal and -shm files, which a read-only
	// folder cannot create.
	copyOpenAnnotationDatabase(t, source, dir)
	setWritable := func(writable bool) {
		t.Helper()
		fileMode, dirMode := os.FileMode(0o444), os.FileMode(0o555)
		if writable {
			fileMode, dirMode = 0o644, 0o755
		}
		files, err := filepath.Glob(filepath.Join(dir, "annotations.sqlite*"))
		if err != nil {
			t.Fatalf("list database files: %v", err)
		}
		for _, path := range append(files, dir) {
			mode := fileMode
			if path == dir {
				mode = dirMode
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatalf("chmod %s: %v", path, err)
			}
		}
	}
	setWritable(false)
	t.Cleanup(func() { setWritable(true) })
	if file, err := os.OpenFile(filepath.Join(dir, "annotations.sqlite"), os.O_WRONLY, 0); err == nil {
		_ = file.Close()
		t.Skip("the read-only file is still writable (running as root?)")
	}

	store, err := NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("opening a read-only version 2 database: %v", err)
	}
	if !store.schemaAtLeast(2) || store.schemaAtLeast(3) {
		t.Fatalf("schemaAtLeast(2) = %v, schemaAtLeast(3) = %v; want true, false", store.schemaAtLeast(2), store.schemaAtLeast(3))
	}
	if patterns, err := store.GetExclusionPatterns(); err != nil || len(patterns) != 1 {
		t.Fatalf("GetExclusionPatterns() = %v, %v; want the saved filter", patterns, err)
	}
	requireExclusionFiltersJSON(t, store, `{"filter_type":"entity","origin":"unknown","pattern":"noise"}`)
	// Without deleted_at every comment is live, and the comment reads still
	// work.
	if comments, err := store.GetComments("event-1"); err != nil || len(comments) != 1 {
		t.Fatalf("GetComments() = %v, %v; want the saved comment", comments, err)
	}
	if summary, err := store.GetEventAnnotationsBatch([]string{"event-1"}); err != nil || summary["event-1"].CommentCount != 1 {
		t.Fatalf("GetEventAnnotationsBatch() = %v, %v; want one comment", summary, err)
	}
	if commented, err := store.GetCommentedEventIDs(); err != nil || len(commented) != 1 {
		t.Fatalf("GetCommentedEventIDs() = %v, %v; want event-1", commented, err)
	}
	if current, err := store.GetAnnotationProvenance(AnnotationProvenanceFilter{CurrentOnly: true}); err != nil || len(current) != 0 {
		t.Fatalf("GetAnnotationProvenance(current) = %v, %v; want none", current, err)
	}
	if references, err := store.ReferencedEventIDs(); err != nil || len(references) != 1 {
		t.Fatalf("ReferencedEventIDs() = %v, %v; want event-1", references, err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	setWritable(true)
	store, err = NewAnnotationsStore(dir)
	if err != nil {
		t.Fatalf("opening the writable database: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if !store.schemaAtLeast(3) {
		t.Fatal("schemaAtLeast(3) = false after a writable opening")
	}
}
