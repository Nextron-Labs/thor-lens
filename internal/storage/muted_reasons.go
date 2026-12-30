package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// A muted reason is a rule or heuristic of THOR that an analyst took out of
// the scores of a case: a Sigma rule that fires on thousands of ordinary
// files of one system, or a heuristic that every process of it trips. The
// events stay, with every reason THOR gave them; a muted reason no longer
// counts towards their score.
//
// A reason is identified by its kind, such as "Sigma Rule" or "YARA Rule",
// and its name: the name of the rule, or the summary of a reason that has no
// rule, such as an internal heuristic. A reason is muted in the whole case,
// or on one host of it: a rule that is noise on a build server can be a lead
// on a workstation.

const (
	maxMutedReasonKind = 200
	maxMutedReasonName = 1000
	maxMutedReasonHost = 255

	// mutedReasonsPausedKey is the case setting that shows THOR's own scores
	// while it keeps the list.
	mutedReasonsPausedKey = "muted_reasons_paused"
)

// MutedReason is one entry of a case's list of muted reasons.
type MutedReason struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Host is the one host the reason is muted on, as its log names it, and
	// empty for a reason muted in the whole case.
	Host      string    `json:"host,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ReasonKey is the text that identifies a reason in the events view: its
// kind and its name with a separator no log holds.
func ReasonKey(kind, name string) string {
	return kind + "\x1f" + name
}

// HostKey is how the events view compares the host of an event: trimmed and
// in lower case, as the rest of the case counts hosts.
func HostKey(host string) string {
	return strings.ToLower(strings.TrimSpace(host))
}

// mutedKey is the key of an entry of the list in the events view: the key of
// the reason, and for an entry of one host that host's key before it, with
// another separator no log holds.
func mutedKey(reason MutedReason) string {
	key := ReasonKey(reason.Kind, reason.Name)
	if host := HostKey(reason.Host); host != "" {
		return host + "\x1e" + key
	}
	return key
}

// NormalizeMutedReason trims the kind, name and host of a reason to mute and
// refuses what cannot name one. An empty host mutes it in the whole case.
func NormalizeMutedReason(kind, name, host string) (string, string, string, error) {
	kind, name, host = strings.TrimSpace(kind), strings.TrimSpace(name), strings.TrimSpace(host)
	switch {
	case name == "":
		return "", "", "", fmt.Errorf("name is required: the rule name or the summary of the reason")
	case len(kind) > maxMutedReasonKind:
		return "", "", "", fmt.Errorf("kind is %d bytes; the limit is %d", len(kind), maxMutedReasonKind)
	case len(name) > maxMutedReasonName:
		return "", "", "", fmt.Errorf("name is %d bytes; the limit is %d", len(name), maxMutedReasonName)
	case len(host) > maxMutedReasonHost:
		return "", "", "", fmt.Errorf("host is %d bytes; the limit is %d", len(host), maxMutedReasonHost)
	case strings.ContainsFunc(kind+name+host, unicode.IsControl):
		return "", "", "", fmt.Errorf("kind, name and host must not hold control characters")
	}
	return kind, name, host, nil
}

// migrateMutedReasons adds the list of muted reasons, and case_settings for
// what holds for the whole case, first whether the list is paused.
func migrateMutedReasons(tx *sql.Tx) error {
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS muted_reasons (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			kind TEXT NOT NULL,
			name TEXT NOT NULL,
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			UNIQUE (kind, name)
		)`); err != nil {
		return fmt.Errorf("create the muted reasons table: %w", err)
	}
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS case_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`); err != nil {
		return fmt.Errorf("create the case settings table: %w", err)
	}
	return nil
}

// migrateMutedReasonHosts lets a reason be muted on one host: the list gets
// a host, empty for the whole case, and a reason may be on it once for the
// case and once for each host. SQLite cannot change a table's unique
// constraint, so the table is built again with the entries and their IDs.
func migrateMutedReasonHosts(tx *sql.Tx) error {
	// The new table continues the IDs where the old one ended, so that an ID
	// of a deleted entry is not given again, and has no sequence where the old
	// one had none: an INSERT of no rows would start one.
	var sequence sql.NullInt64
	err := tx.QueryRow(`SELECT seq FROM sqlite_sequence WHERE name = 'muted_reasons'`).Scan(&sequence)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("give the muted reasons a host: %w", err)
	}
	statements := []string{
		`CREATE TABLE muted_reasons_v6 (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			kind TEXT NOT NULL,
			name TEXT NOT NULL,
			host TEXT NOT NULL DEFAULT '',
			created_at TEXT DEFAULT CURRENT_TIMESTAMP,
			UNIQUE (kind, name, host)
		)`,
		`INSERT INTO muted_reasons_v6 (id, kind, name, host, created_at)
			SELECT id, kind, name, '', created_at FROM muted_reasons`,
		`DROP TABLE muted_reasons`,
		`ALTER TABLE muted_reasons_v6 RENAME TO muted_reasons`,
		`DELETE FROM sqlite_sequence WHERE name IN ('muted_reasons', 'muted_reasons_v6')`,
	}
	if sequence.Valid {
		statements = append(statements, fmt.Sprintf(
			`INSERT INTO sqlite_sequence (name, seq) VALUES ('muted_reasons', %d)`, sequence.Int64))
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("give the muted reasons a host: %w", err)
		}
	}
	return nil
}

// GetMutedReasons returns the muted reasons of the case, the newest first. A
// read-only database older than schema version 5 has none, and one of
// version 5 only reasons muted in the whole case.
func (s *AnnotationsStore) GetMutedReasons() ([]MutedReason, error) {
	if !s.schemaAtLeast(5) {
		return nil, nil
	}
	hostColumn := "host"
	if !s.schemaAtLeast(6) {
		hostColumn = "''"
	}
	rows, err := s.db.Query("SELECT id, kind, name, " + hostColumn + ", created_at FROM muted_reasons ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var reasons []MutedReason
	for rows.Next() {
		var reason MutedReason
		var createdAt string
		if err := rows.Scan(&reason.ID, &reason.Kind, &reason.Name, &reason.Host, &createdAt); err != nil {
			return nil, err
		}
		if reason.CreatedAt, err = parseSQLiteTimestamp(createdAt); err != nil {
			return nil, fmt.Errorf("parse muted reason timestamp: %w", err)
		}
		reasons = append(reasons, reason)
	}
	return reasons, rows.Err()
}

// AddMutedReason mutes a reason in the whole case, or with a host on that
// host alone, and returns the ID of the entry. A reason that is muted there
// already is left as it is and its ID returned; the boolean reports whether
// this call added it. Hosts are compared without regard to case, as the
// events view compares them.
func (s *AnnotationsStore) AddMutedReason(kind, name, host string) (int64, bool, error) {
	kind, name, host, err := NormalizeMutedReason(kind, name, host)
	if err != nil {
		return 0, false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var id int64
	switch err := tx.QueryRow(
		"SELECT id FROM muted_reasons WHERE kind = ? AND name = ? AND lower(host) = lower(?)", kind, name, host,
	).Scan(&id); err {
	case nil:
		return id, false, nil
	case sql.ErrNoRows:
	default:
		return 0, false, err
	}
	result, err := tx.Exec("INSERT INTO muted_reasons (kind, name, host) VALUES (?, ?, ?)", kind, name, host)
	if err != nil {
		return 0, false, err
	}
	if id, err = result.LastInsertId(); err != nil {
		return 0, false, err
	}
	return id, true, tx.Commit()
}

// RemoveMutedReason takes a reason off the list and reports whether it was
// on it.
func (s *AnnotationsStore) RemoveMutedReason(id int64) (bool, error) {
	result, err := s.db.Exec("DELETE FROM muted_reasons WHERE id = ?", id)
	if err != nil {
		return false, err
	}
	removed, err := result.RowsAffected()
	return removed > 0, err
}

// MutedReasonsPaused reports whether the case shows THOR's own scores while
// it keeps its list of muted reasons.
func (s *AnnotationsStore) MutedReasonsPaused() (bool, error) {
	if !s.schemaAtLeast(5) {
		return false, nil
	}
	var value string
	switch err := s.db.QueryRow("SELECT value FROM case_settings WHERE key = ?", mutedReasonsPausedKey).Scan(&value); err {
	case nil:
		return value == "1", nil
	case sql.ErrNoRows:
		return false, nil
	default:
		return false, err
	}
}

// SetMutedReasonsPaused pauses the list of muted reasons, or applies it again.
func (s *AnnotationsStore) SetMutedReasonsPaused(paused bool) error {
	value := "0"
	if paused {
		value = "1"
	}
	_, err := s.db.Exec(
		"INSERT INTO case_settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		mutedReasonsPausedKey, value,
	)
	return err
}

// The events view computes the score of an event without its muted reasons.
// THOR accumulates the scores of an event's reasons, the highest first, each
// further one with half the weight of the one before:
//
//	100 * (1 - (1 - s0/100) * (1 - s1/100/2) * (1 - s2/100/4) * ...)
//
// An audit trail holds no total score: the importer derives it with this
// formula from the reasons with a positive score (calculateScore), and
// lens_accumulate is the same computation, so what is left of such an event
// gets the score the importer would have given it. A standard log holds
// THOR's own total, and it lists not every reason of an event: the formula
// gave the logged score of 309 of 491 events with several reasons in two
// such logs. So the score of an event is recomputed from the reasons that
// are left only when all its reasons explain the score it has; an event
// whose reasons do not explain it keeps its score unless every one of them
// is muted.
//
// A reason of an event is muted when the list holds its key (muted in the
// whole case) or its key after the event's host (muted on that host, see
// mutedKey). The host is the event's, as HostKey writes it.
// lens_effective_score_of computes the score from the keys and scores of an
// event's reasons, so that the Rules view can compute it from the lists it
// keeps (ruleRowsTable) with the same formula.
const mutedReasonMacrosSQL = `
	CREATE TABLE IF NOT EXISTS lens_muted_reasons (key VARCHAR);
	CREATE OR REPLACE MACRO lens_reason_kind(r) AS COALESCE(trim(json_extract_string(r, '$.signature.kind')), '');
	CREATE OR REPLACE MACRO lens_reason_name(r) AS
		COALESCE(NULLIF(trim(json_extract_string(r, '$.signature.rule_name')), ''), trim(json_extract_string(r, '$.summary')), '');
	CREATE OR REPLACE MACRO lens_reason_key(r) AS lens_reason_kind(r) || chr(31) || lens_reason_name(r);
	CREATE OR REPLACE MACRO lens_reason_score(r) AS COALESCE(TRY_CAST(json_extract_string(r, '$.signature.score') AS DOUBLE), 0);
	CREATE OR REPLACE MACRO lens_host_key(h) AS lower(trim(COALESCE(h, '')));
	CREATE OR REPLACE MACRO lens_key_muted(key, host, muted) AS
		list_contains(muted, key) OR (host <> '' AND list_contains(muted, host || chr(30) || key));
	CREATE OR REPLACE MACRO lens_accumulate(scores) AS
		100 * (1 - COALESCE(list_product(list_transform(
			list_reverse_sort(list_filter(scores, s -> s > 0)), (s, i) -> 1 - s / 100 / pow(2, i - 1))), 1));
	CREATE OR REPLACE MACRO lens_effective_score_of(score, keys, scores, muted, host) AS (
		CASE
			WHEN len(list_filter(keys, k -> lens_key_muted(k, host, muted))) = 0 THEN score
			WHEN len(list_filter(keys, k -> NOT lens_key_muted(k, host, muted))) = 0 THEN 0
			WHEN abs(lens_accumulate(scores) - score) > 0.51 THEN score
			ELSE round(lens_accumulate(list_filter(scores, (s, i) -> NOT lens_key_muted(keys[i], host, muted))))
		END);
	CREATE OR REPLACE MACRO lens_effective_score(score, reasons, muted, host) AS
		lens_effective_score_of(score, list_transform(reasons, r -> lens_reason_key(r)),
			list_transform(reasons, r -> lens_reason_score(r)), muted, host);
`

// mutedScoreSQL is the score column of the events view: THOR's score, or for
// an event with a muted reason the score of the reasons that are left.
// hostSQL is the event's host as HostKey writes it. Only an event with a
// score and reasons is looked at, and only while a reason is muted, so the
// view costs a case without muted reasons nothing but the comparison.
func mutedScoreSQL(hostSQL string) string {
	return `CASE
		WHEN CAST(score AS DOUBLE) > 0 AND len(lens_muted.muted) > 0
		     AND raw_reasons IS NOT NULL AND raw_reasons NOT IN ('', 'null', '[]')
		THEN COALESCE(
			lens_effective_score(CAST(score AS DOUBLE), from_json(raw_reasons, '["JSON"]'), lens_muted.muted, ` + hostSQL + `),
			CAST(score AS DOUBLE))
		ELSE CAST(score AS DOUBLE)
	END`
}

// mutedReasonsFromSQL joins the muted keys to every row of the events view
// as one list.
const mutedReasonsFromSQL = `(SELECT COALESCE(list(key), []) AS muted FROM lens_muted_reasons) AS lens_muted`

// SetMutedReasons replaces the reasons whose scores the events view leaves
// out. It is a publication: it waits for the requests that are querying and
// advances the query generation, so that every cache of a score is read
// again. Call it outside a query-generation lease.
func (e *DuckDBEngine) SetMutedReasons(ctx context.Context, reasons []MutedReason) (uint64, error) {
	return e.CommitQueryGeneration(func() error {
		tx, err := e.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, "DELETE FROM lens_muted_reasons"); err != nil {
			return err
		}
		seen := make(map[string]bool, len(reasons))
		for _, reason := range reasons {
			key := mutedKey(reason)
			if seen[key] {
				continue
			}
			seen[key] = true
			if _, err := tx.ExecContext(ctx, "INSERT INTO lens_muted_reasons VALUES (?)", key); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		// The update runs under the gate's lock, which publishes the
		// generation it counts.
		e.gate.mutes++
		return nil
	})
}

// ReasonRule is one rule or heuristic that gave events of the case a score,
// with how much of the case it reaches.
type ReasonRule struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Events, Objects and Hosts count the timeline rows, the objects and the
	// hosts that carry the reason; MaxScore is its highest score.
	Events   int64   `json:"events"`
	Objects  int64   `json:"objects"`
	Hosts    int64   `json:"hosts"`
	MaxScore float64 `json:"max_score"`
}

// ReasonRules is what gave the events of a case their scores.
type ReasonRules struct {
	// Rules holds every rule, the one that reaches most objects first.
	Rules []ReasonRule
	// ThorScoredObjects is the number of objects THOR gave a score, and
	// ScoredObjects the number that have one without the muted reasons.
	ThorScoredObjects int64
	ScoredObjects     int64
	// MutedMaxScore is the highest score THOR gave an event that has none
	// now.
	MutedMaxScore float64
}

// maxReasonRules bounds the rules one answer lists. A case has as many as
// THOR's signatures matched in it: 113 in an audit trail of one Windows host.
const maxReasonRules = 5000

// ListReasonRulesContext returns the rules and heuristics that gave events a
// score, counted on THOR's scores whatever is muted, and what the muted
// reasons take away. A reason without a positive score, such as a filter,
// gives none and is left out.
func (e *DuckDBEngine) ListReasonRulesContext(ctx context.Context) (*ReasonRules, error) {
	rows, err := e.db.QueryContext(ctx, `
		WITH reason AS (
			SELECT event_id, object_id, hostname, unnest(from_json(raw_reasons, '["JSON"]')) AS r
			FROM events
			WHERE thor_score > 0 AND raw_reasons IS NOT NULL AND raw_reasons NOT IN ('', 'null', '[]')
		)
		SELECT lens_reason_kind(r) AS kind, lens_reason_name(r) AS name,
		       COUNT(DISTINCT event_id), COUNT(DISTINCT object_id), COUNT(DISTINCT LOWER(hostname)),
		       COALESCE(MAX(lens_reason_score(r)), 0)
		FROM reason
		WHERE lens_reason_name(r) <> '' AND lens_reason_score(r) > 0
		GROUP BY 1, 2
		ORDER BY 4 DESC, 3 DESC, 2, 1
		LIMIT `+fmt.Sprint(maxReasonRules))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	listed := &ReasonRules{Rules: []ReasonRule{}}
	for rows.Next() {
		var rule ReasonRule
		if err := rows.Scan(&rule.Kind, &rule.Name, &rule.Events, &rule.Objects, &rule.Hosts, &rule.MaxScore); err != nil {
			return nil, err
		}
		listed.Rules = append(listed.Rules, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	err = e.db.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT object_id), COUNT(DISTINCT object_id) FILTER (WHERE score > 0),
		       COALESCE(MAX(thor_score) FILTER (WHERE score <= 0), 0)
		FROM events WHERE thor_score > 0`).Scan(&listed.ThorScoredObjects, &listed.ScoredObjects, &listed.MutedMaxScore)
	if err != nil {
		return nil, err
	}
	return listed, nil
}
