package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// The Rules view looks at a case from the side of THOR's rules: which rules
// and heuristics gave its objects a score, how many objects each matched, and
// which ones. An object here is an object ID on one host: the same file on
// two hosts is two objects. Only reasons with a name and a positive score
// count, as in ListReasonRulesContext, and every count is made on THOR's
// scores, so that a muted rule keeps its place in the list.

const (
	// maxRules bounds the rules one list holds. A case has as many as THOR's
	// signatures matched in it: 113 in an audit trail of one Windows host.
	maxRules = 5000
	// maxRuleObjectsPage bounds one page of a rule's objects.
	maxRuleObjectsPage = 500
	// maxRuleHosts bounds the hosts a list or a rule's details name.
	maxRuleHosts = 500
	// maxRuleFolderPaths bounds the paths a rule's folders are counted from.
	maxRuleFolderPaths = 50000
	// maxCoMatchedRules bounds the other rules a rule's details name.
	maxCoMatchedRules = 25
)

// Score bands of the objects a rule matched, as the web interface draws them
// (web/src/utils/thorScore.ts): THOR writes Notice from 40, Warning from 60
// and Alert from 81; Lens draws scores up to 20 as none.
const (
	ruleBandAlert   = 81
	ruleBandWarning = 60
	ruleBandNotice  = 40
	ruleBandInfo    = 21
)

// ruleTimedSQL holds the rows whose time places them in a timeline: not
// untimed, and not a placeholder date of the log.
const ruleTimedSQL = "(" + timedEventsPredicate + " AND EXTRACT(YEAR FROM CAST(ts AS TIMESTAMP)) > 1677)"

// The Rules view reads tables that the engine builds from the events once
// per data generation (ensureRuleTables), because each of its queries would
// otherwise read every scored row of the case: 0.3 s in an audit trail of
// 1.86M rows, 1.7 s in a case of five hosts with 77,000 scored rows. They
// hold THOR's scores and the reasons, not the scores with the muted rules
// left out: those are computed when a query asks for them
// (ruleScoresNowSQL), so that a mute does not build them again.
//
// rulePairsTable holds one row per object and rule: the rules with a name
// and a positive score that matched the object, each with its highest score
// on it. ruleObjectsTable holds one row per object that such a rule matched:
// the row to open (THOR's highest score, the earliest), what the object is,
// its scores, rows, times and the number of rules that matched it.
// ruleRowsTable holds the keys and scores of the reasons of each scored row,
// from which the impact of a mute is computed as the events view computes a
// score (lens_effective_score_of), and ruleAboutTable one reason of each
// rule, one with a description where there is one.
const (
	rulePairsTable   = "lens_rule_pairs"
	ruleObjectsTable = "lens_rule_objects"
	ruleRowsTable    = "lens_rule_rows"
	ruleAboutTable   = "lens_rule_about"
)

var ruleTablesSQL = []string{
	`CREATE OR REPLACE TABLE lens_rule_scored AS
		SELECT event_id, object_id, lens_host_key(hostname) AS host, hostname, object_type, title, entity,
		       ts, ` + ruleTimedSQL + ` AS timed, thor_score, from_json(raw_reasons, '["JSON"]') AS reasons
		FROM events
		WHERE thor_score > 0 AND raw_reasons IS NOT NULL AND raw_reasons NOT IN ('', 'null', '[]')`,
	`CREATE OR REPLACE TABLE lens_rule_reasons AS
		SELECT host, object_id, lens_reason_kind(r) AS kind, lens_reason_name(r) AS name, lens_reason_score(r) AS rule_score, r
		FROM lens_rule_scored, unnest(reasons) AS t(r)`,
	`CREATE OR REPLACE TABLE ` + rulePairsTable + ` AS
		SELECT host, object_id, kind, name, MAX(rule_score) AS rule_score
		FROM lens_rule_reasons
		WHERE name <> '' AND rule_score > 0
		GROUP BY 1, 2, 3, 4`,
	`CREATE OR REPLACE TABLE ` + ruleAboutTable + ` AS
		SELECT kind, name, CAST(first(r ORDER BY json_extract_string(r, '$.signature.description') IS NULL) AS VARCHAR) AS reason
		FROM lens_rule_reasons
		WHERE name <> '' AND rule_score > 0
		GROUP BY 1, 2`,
	`CREATE OR REPLACE TABLE ` + ruleRowsTable + ` AS
		SELECT host, object_id, thor_score,
		       list_transform(reasons, r -> lens_reason_key(r)) AS keys,
		       list_transform(reasons, r -> lens_reason_score(r)) AS scores
		FROM lens_rule_scored`,
	`CREATE OR REPLACE TABLE ` + ruleObjectsTable + ` AS
		SELECT s.host, s.object_id,
		       first(s.event_id ORDER BY s.thor_score DESC, s.ts, s.event_id) AS event_id,
		       COALESCE(first(s.object_type ORDER BY s.thor_score DESC, s.ts, s.event_id), '') AS object_type,
		       COALESCE(first(s.title ORDER BY s.thor_score DESC, s.ts, s.event_id), '') AS title,
		       COALESCE(first(s.entity ORDER BY s.thor_score DESC, s.ts, s.event_id), '') AS entity,
		       COALESCE(min(trim(s.hostname)), '') AS host_name,
		       MAX(s.thor_score) AS thor, COUNT(*) AS rows,
		       MIN(s.ts) FILTER (WHERE s.timed) AS first_seen, MAX(s.ts) FILTER (WHERE s.timed) AS last_seen,
		       any_value(c.rules) AS rules
		FROM lens_rule_scored s
		JOIN (SELECT host, object_id, COUNT(*) AS rules FROM ` + rulePairsTable + ` GROUP BY 1, 2) c USING (host, object_id)
		GROUP BY 1, 2`,
	`DROP TABLE lens_rule_reasons`,
	`DROP TABLE lens_rule_scored`,
}

// ruleTablesCache says for which data generation the rule tables were
// built, and whether they were.
type ruleTablesCache struct {
	mu         sync.Mutex
	built      bool
	generation uint64
}

// ensureRuleTables builds the rule tables for the current data generation,
// once: concurrent callers wait for one build. They are built in one
// transaction, so a reader sees all of one generation.
func (e *DuckDBEngine) ensureRuleTables(ctx context.Context) error {
	generation := e.dataGeneration()
	cache := &e.ruleTables
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.built && cache.generation == generation {
		return nil
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, statement := range ruleTablesSQL {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("build the rule tables: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	cache.built, cache.generation = true, generation
	return nil
}

// ruleScoresNowSQL selects the score of each object of the rule tables with
// the muted rules left out, as the events view computes it, for the objects
// filter keeps (it may name the columns host and object_id).
func ruleScoresNowSQL(filter string) string {
	return `SELECT host, object_id, MAX(lens_effective_score_of(thor_score, keys, scores, muted_list.muted, host)) AS score
		FROM ` + ruleRowsTable + `, (SELECT COALESCE(list(key), []) AS muted FROM lens_muted_reasons) AS muted_list
		WHERE ` + filter + `
		GROUP BY 1, 2`
}

// ruleHostSQL keeps the rows of one host when $1 names one.
const ruleHostSQL = "($1 = '' OR host = $1)"

// ruleBandsSQL counts the objects of a group by the band of their THOR
// score, in the order of RuleBands' fields.
const ruleBandsSQL = `
	COUNT(*) FILTER (WHERE o.thor >= 81),
	COUNT(*) FILTER (WHERE o.thor >= 60 AND o.thor < 81),
	COUNT(*) FILTER (WHERE o.thor >= 40 AND o.thor < 60),
	COUNT(*) FILTER (WHERE o.thor >= 21 AND o.thor < 40),
	COUNT(*) FILTER (WHERE o.thor < 21)`

// RuleBands counts objects by the band of a score.
type RuleBands struct {
	Alert   int64 `json:"alert"`
	Warning int64 `json:"warning"`
	Notice  int64 `json:"notice"`
	Info    int64 `json:"info"`
	// Low counts the scores from 1 to 20, which Lens draws as none.
	Low int64 `json:"low"`
}

func (b *RuleBands) add(score float64) {
	switch {
	case score >= ruleBandAlert:
		b.Alert++
	case score >= ruleBandWarning:
		b.Warning++
	case score >= ruleBandNotice:
		b.Notice++
	case score >= ruleBandInfo:
		b.Info++
	default:
		b.Low++
	}
}

// RuleSummary is one rule or heuristic of a case with what it reaches.
type RuleSummary struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Objects counts the objects it matched, Rows their timeline rows, and
	// Hosts the named hosts they are on.
	Objects int64 `json:"objects"`
	Rows    int64 `json:"rows"`
	Hosts   int64 `json:"hosts"`
	// Score is the rule's own score, the highest one where its objects
	// differ (an IOC list has one per entry), and ScoreMin the lowest.
	Score    float64 `json:"score"`
	ScoreMin float64 `json:"score_min"`
	// Bands counts its objects by THOR's score of the object.
	Bands RuleBands `json:"bands"`
	// OnlyRule counts its objects no other rule with a score matched: the
	// ones that muting it takes the score from on its own.
	OnlyRule int64 `json:"only_rule"`
	// Scored counts its objects that have a score with the muted rules left
	// out.
	Scored int64 `json:"scored"`
	// FirstSeen and LastSeen are the earliest and latest time of its objects'
	// rows, untimed rows left out.
	FirstSeen *time.Time `json:"first_seen,omitempty"`
	LastSeen  *time.Time `json:"last_seen,omitempty"`
}

// RuleHost is one host with the number of objects a rule or the case
// reaches on it.
type RuleHost struct {
	// Key is the host as the events view compares it (HostKey), and Host as
	// its log names it.
	Key     string `json:"key"`
	Host    string `json:"host"`
	Objects int64  `json:"objects"`
}

// RulesList is what the Rules view lists.
type RulesList struct {
	Rules     []RuleSummary `json:"rules"`
	Truncated bool          `json:"truncated"`
	// Objects counts the objects THOR scored with a rule, and Scored those
	// that have a score with the muted rules left out.
	Objects int64 `json:"objects"`
	Scored  int64 `json:"scored"`
	// Hosts lists the named hosts of the case with the objects THOR scored on
	// each, whatever host the list is narrowed to.
	Hosts []RuleHost `json:"hosts"`
}

// ListRulesContext lists the rules and heuristics that gave objects of the
// case a score, the one that matched most objects first. With a host it
// counts that host's objects alone.
func (e *DuckDBEngine) ListRulesContext(ctx context.Context, host string) (*RulesList, error) {
	host = HostKey(host)
	if err := e.ensureRuleTables(ctx); err != nil {
		return nil, err
	}
	rows, err := e.db.QueryContext(ctx, `
		WITH now AS (`+ruleScoresNowSQL(ruleHostSQL)+`)
		SELECT p.kind, p.name, COUNT(*), SUM(o.rows), COUNT(DISTINCT p.host) FILTER (WHERE p.host <> ''),
		       MAX(p.rule_score), MIN(p.rule_score), `+ruleBandsSQL+`,
		       COUNT(*) FILTER (WHERE o.rules = 1), COUNT(*) FILTER (WHERE now.score > 0),
		       MIN(o.first_seen), MAX(o.last_seen)
		FROM `+rulePairsTable+` p JOIN `+ruleObjectsTable+` o USING (host, object_id) JOIN now USING (host, object_id)
		WHERE (p.host = $1 OR $1 = '')
		GROUP BY 1, 2
		ORDER BY 3 DESC, 2, 1
		LIMIT `+fmt.Sprint(maxRules+1), host)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	listed := &RulesList{Rules: []RuleSummary{}, Hosts: []RuleHost{}}
	for rows.Next() {
		var rule RuleSummary
		var first, last sql.NullTime
		if err := rows.Scan(&rule.Kind, &rule.Name, &rule.Objects, &rule.Rows, &rule.Hosts, &rule.Score, &rule.ScoreMin,
			&rule.Bands.Alert, &rule.Bands.Warning, &rule.Bands.Notice, &rule.Bands.Info, &rule.Bands.Low,
			&rule.OnlyRule, &rule.Scored, &first, &last); err != nil {
			return nil, err
		}
		rule.FirstSeen, rule.LastSeen = nullTimePointer(first), nullTimePointer(last)
		listed.Rules = append(listed.Rules, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(listed.Rules) > maxRules {
		listed.Rules, listed.Truncated = listed.Rules[:maxRules], true
	}

	if err := e.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COUNT(*) FILTER (WHERE score > 0) FROM (`+ruleScoresNowSQL(ruleHostSQL)+`)`,
		host).Scan(&listed.Objects, &listed.Scored); err != nil {
		return nil, err
	}
	if listed.Hosts, err = e.scoredHosts(ctx); err != nil {
		return nil, err
	}
	return listed, nil
}

// scoredHosts lists the named hosts of the case with the objects THOR
// scored with a rule on each, the one with most first.
func (e *DuckDBEngine) scoredHosts(ctx context.Context) ([]RuleHost, error) {
	rows, err := e.db.QueryContext(ctx, `
		SELECT host, min(host_name), COUNT(*)
		FROM `+ruleObjectsTable+`
		WHERE host <> ''
		GROUP BY 1
		ORDER BY 3 DESC, 1
		LIMIT `+fmt.Sprint(maxRuleHosts))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hosts := []RuleHost{}
	for rows.Next() {
		var host RuleHost
		if err := rows.Scan(&host.Key, &host.Host, &host.Objects); err != nil {
			return nil, err
		}
		hosts = append(hosts, host)
	}
	return hosts, rows.Err()
}

// RuleRef names one rule: its kind and its name, or the summary of a
// heuristic.
type RuleRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// RuleObject is one object a rule matched.
type RuleObject struct {
	// EventID is the row of the object to open: its row with the highest
	// score of THOR, the earliest of them.
	EventID    string `json:"event_id"`
	ObjectID   string `json:"object_id"`
	ObjectType string `json:"object_type"`
	Title      string `json:"title"`
	Entity     string `json:"entity"`
	Host       string `json:"host,omitempty"`
	// Score is its score with the muted rules left out, and ThorScore the
	// one THOR gave it.
	Score     float64 `json:"score"`
	ThorScore float64 `json:"thor_score"`
	Rows      int64   `json:"rows"`
	// OtherRules names the other rules with a score that matched it, the
	// highest score first.
	OtherRules []RuleRef  `json:"other_rules"`
	FirstSeen  *time.Time `json:"first_seen,omitempty"`
	LastSeen   *time.Time `json:"last_seen,omitempty"`
}

// RuleObjects is one page of the objects a rule matched.
type RuleObjects struct {
	Objects []RuleObject `json:"objects"`
	Total   int64        `json:"total"`
	Offset  int          `json:"offset"`
	HasMore bool         `json:"has_more"`
}

// ruleObjectOrders are the orders a rule's objects can be listed in; each
// ends in the object ID, so that pages do not overlap.
var ruleObjectOrders = map[string]string{
	"":           "thor DESC, score DESC, entity, host, object_id",
	"score":      "thor DESC, score DESC, entity, host, object_id",
	"entity":     "entity, host, object_id",
	"host":       "host, thor DESC, entity, object_id",
	"first_seen": "first_seen NULLS LAST, entity, host, object_id",
	"last_seen":  "last_seen DESC NULLS LAST, entity, host, object_id",
	"rules":      "len(other_rules) DESC, thor DESC, entity, host, object_id",
}

// ValidRuleObjectOrder reports whether order names an order of a rule's
// objects.
func ValidRuleObjectOrder(order string) bool {
	_, ok := ruleObjectOrders[order]
	return ok
}

// ListRuleObjectsContext returns a page of the objects a rule matched, of
// one host when host names one.
func (e *DuckDBEngine) ListRuleObjectsContext(ctx context.Context, rule RuleRef, host, order string, offset, limit int) (*RuleObjects, error) {
	orderSQL, ok := ruleObjectOrders[order]
	if !ok {
		return nil, fmt.Errorf("unknown order %q", order)
	}
	if limit <= 0 || limit > maxRuleObjectsPage {
		limit = maxRuleObjectsPage
	}
	offset = max(offset, 0)
	if err := e.ensureRuleTables(ctx); err != nil {
		return nil, err
	}
	rows, err := e.db.QueryContext(ctx, `
		WITH target AS (SELECT host, object_id FROM `+rulePairsTable+` WHERE kind = $2 AND name = $3 AND `+ruleHostSQL+`),
		others AS (
			SELECT p.host, p.object_id, list(p.kind || chr(31) || p.name ORDER BY p.rule_score DESC, p.name, p.kind) AS other_rules
			FROM `+rulePairsTable+` p JOIN target USING (host, object_id)
			WHERE NOT (p.kind = $2 AND p.name = $3)
			GROUP BY 1, 2
		)
		SELECT event_id, object_id, object_type, title, entity, host_name, now.score AS score, thor, rows,
		       COALESCE(other_rules, []) AS other_rules, first_seen, last_seen, COUNT(*) OVER ()
		FROM `+ruleObjectsTable+` JOIN target USING (host, object_id) LEFT JOIN others USING (host, object_id)
		JOIN (`+ruleScoresNowSQL("(host, object_id) IN (SELECT (host, object_id) FROM target)")+`) now USING (host, object_id)
		ORDER BY `+orderSQL+`
		LIMIT $4 OFFSET $5`, HostKey(host), rule.Kind, rule.Name, limit+1, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page := &RuleObjects{Objects: []RuleObject{}, Offset: offset}
	for rows.Next() {
		var object RuleObject
		var others []any
		var first, last sql.NullTime
		if err := rows.Scan(&object.EventID, &object.ObjectID, &object.ObjectType, &object.Title, &object.Entity, &object.Host,
			&object.Score, &object.ThorScore, &object.Rows, &others, &first, &last, &page.Total); err != nil {
			return nil, err
		}
		object.FirstSeen, object.LastSeen = nullTimePointer(first), nullTimePointer(last)
		object.OtherRules = []RuleRef{}
		for _, other := range others {
			key, _ := other.(string)
			if kind, name, found := strings.Cut(key, "\x1f"); found {
				object.OtherRules = append(object.OtherRules, RuleRef{Kind: kind, Name: name})
			}
		}
		page.Objects = append(page.Objects, object)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(page.Objects) > limit {
		page.Objects, page.HasMore = page.Objects[:limit], true
	}
	return page, nil
}

// RuleImpact says what muting a rule would do to the objects it matched.
type RuleImpact struct {
	// Host is the key of the host the rule would be muted on, and empty for
	// the whole case.
	Host string `json:"host,omitempty"`
	// Objects counts the objects of the rule the mute reaches.
	Objects int64 `json:"objects"`
	// Loses counts the objects that would have no score, by the band of
	// their score now.
	Loses RuleBands `json:"loses"`
	// KeepOther counts the objects that keep a score because another rule
	// that is not muted matched them too, and KeepUnexplained those that
	// keep THOR's score because their reasons do not explain it (a standard
	// log lists not every reason). Lowered counts the objects among both
	// whose score would fall.
	KeepOther       int64 `json:"keep_other"`
	KeepUnexplained int64 `json:"keep_unexplained"`
	Lowered         int64 `json:"lowered"`
	// Unscored counts the objects that have no score now already, because
	// muted rules took it.
	Unscored int64 `json:"unscored"`
}

// RuleFolder is a folder with the number of a rule's objects in it.
type RuleFolder struct {
	Folder  string `json:"folder"`
	Objects int64  `json:"objects"`
}

// RuleCount is another rule with the number of objects it shares.
type RuleCount struct {
	RuleRef
	Objects int64 `json:"objects"`
}

// RuleTypeCount is an object type with the number of a rule's objects of it.
type RuleTypeCount struct {
	Type    string `json:"type"`
	Objects int64  `json:"objects"`
}

// RuleAbout is what a rule says about itself in THOR's log.
type RuleAbout struct {
	Origin         string   `json:"origin,omitempty"`
	Description    string   `json:"description,omitempty"`
	Author         string   `json:"author,omitempty"`
	Date           string   `json:"date,omitempty"`
	ID             string   `json:"id,omitempty"`
	Tags           []string `json:"tags"`
	References     []string `json:"references"`
	FalsePositives []string `json:"false_positives"`
}

// RuleDetail is what the Rules view says about one rule.
type RuleDetail struct {
	RuleRef
	Impact RuleImpact `json:"impact"`
	// Folders are where its objects with a path are, grouped as deep as most
	// of them stay together; WithoutPath counts the others by type.
	Folders     []RuleFolder    `json:"folders"`
	WithPath    int64           `json:"with_path"`
	WithoutPath []RuleTypeCount `json:"without_path"`
	Types       []RuleTypeCount `json:"types"`
	Hosts       []RuleHost      `json:"hosts"`
	// AlsoMatched are the other rules that matched its objects, the one that
	// shares most first.
	AlsoMatched []RuleCount `json:"also_matched"`
	About       RuleAbout   `json:"about"`
}

// GetRuleDetailContext returns what the Rules view says about one rule:
// its objects of host (all hosts when it is empty) by folder, type, host
// and the other rules that matched them, what the rule says about itself,
// and what muting it on muteHost, or in the whole case when muteHost is
// empty, would do to its objects. It returns sql.ErrNoRows for a rule that
// matched nothing there.
func (e *DuckDBEngine) GetRuleDetailContext(ctx context.Context, rule RuleRef, host, muteHost string) (*RuleDetail, error) {
	host, muteHost = HostKey(host), HostKey(muteHost)
	detail := &RuleDetail{
		RuleRef: rule, Folders: []RuleFolder{}, WithoutPath: []RuleTypeCount{}, Types: []RuleTypeCount{},
		Hosts: []RuleHost{}, AlsoMatched: []RuleCount{},
	}
	if err := e.ruleImpact(ctx, rule, muteHost, &detail.Impact); err != nil {
		return nil, err
	}

	// The objects of the rule with their entity and type, and its hosts.
	if err := e.ensureRuleTables(ctx); err != nil {
		return nil, err
	}
	const target = `(SELECT host, object_id FROM ` + rulePairsTable + ` WHERE kind = $2 AND name = $3 AND ` + ruleHostSQL + `)`
	rows, err := e.db.QueryContext(ctx, `
		SELECT o.entity, lower(trim(o.object_type))
		FROM `+ruleObjectsTable+` o JOIN `+target+` USING (host, object_id)
		LIMIT `+fmt.Sprint(maxRuleFolderPaths), host, rule.Kind, rule.Name)
	if err != nil {
		return nil, err
	}
	var paths []string
	types := map[string]int64{}
	withoutPath := map[string]int64{}
	objects := 0
	for rows.Next() {
		var entity, objectType string
		if err := rows.Scan(&entity, &objectType); err != nil {
			rows.Close()
			return nil, err
		}
		objects++
		types[objectType]++
		if folder, ok := entityFolder(entity); ok {
			paths = append(paths, folder)
		} else {
			withoutPath[objectType]++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if objects == 0 {
		return nil, sql.ErrNoRows
	}
	detail.Folders = groupFolders(paths, 8)
	detail.WithPath = int64(len(paths))
	detail.WithoutPath = typeCounts(withoutPath)
	detail.Types = typeCounts(types)

	rows, err = e.db.QueryContext(ctx, `
		SELECT o.host, min(o.host_name), COUNT(*)
		FROM `+ruleObjectsTable+` o JOIN `+target+` USING (host, object_id)
		WHERE o.host <> ''
		GROUP BY 1
		ORDER BY 3 DESC, 1
		LIMIT `+fmt.Sprint(maxRuleHosts), host, rule.Kind, rule.Name)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var ruleHost RuleHost
		if err := rows.Scan(&ruleHost.Key, &ruleHost.Host, &ruleHost.Objects); err != nil {
			rows.Close()
			return nil, err
		}
		detail.Hosts = append(detail.Hosts, ruleHost)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = e.db.QueryContext(ctx, `
		SELECT p.kind, p.name, COUNT(*)
		FROM `+rulePairsTable+` p JOIN `+target+` USING (host, object_id)
		WHERE NOT (p.kind = $2 AND p.name = $3)
		GROUP BY 1, 2
		ORDER BY 3 DESC, 2, 1
		LIMIT `+fmt.Sprint(maxCoMatchedRules), host, rule.Kind, rule.Name)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var other RuleCount
		if err := rows.Scan(&other.Kind, &other.Name, &other.Objects); err != nil {
			rows.Close()
			return nil, err
		}
		detail.AlsoMatched = append(detail.AlsoMatched, other)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	detail.About, err = e.ruleAbout(ctx, rule)
	return detail, err
}

// ruleImpact counts what muting a rule on muteHost (the whole case when it
// is empty) would do to the objects it matched there, with the rules muted
// now: the score of each of their rows computed as the events view would
// compute it with the rule added to the list.
func (e *DuckDBEngine) ruleImpact(ctx context.Context, rule RuleRef, muteHost string, impact *RuleImpact) error {
	impact.Host = muteHost
	key := ReasonKey(rule.Kind, rule.Name)
	added := key
	if muteHost != "" {
		added = muteHost + "\x1e" + key
	}
	if err := e.ensureRuleTables(ctx); err != nil {
		return err
	}
	// A key of a reason with a name ends in the name, so one that ends in the
	// separator has none.
	rows, err := e.db.QueryContext(ctx, `
		WITH muted AS (SELECT COALESCE(list(key), []) AS muted FROM lens_muted_reasons)
		SELECT host, object_id, MAX(lens_effective_score_of(thor_score, keys, scores, muted, host)),
		       MAX(lens_effective_score_of(thor_score, keys, scores, list_append(muted, $3), host)),
		       bool_or(len(list_filter(keys, (k, i) -> scores[i] > 0 AND NOT suffix(k, chr(31)) AND k <> $2
		           AND NOT lens_key_muted(k, host, muted))) > 0)
		FROM `+ruleRowsTable+`, muted
		WHERE list_contains(keys, $2) AND ($1 = '' OR host = $1)
		GROUP BY 1, 2`, muteHost, key, added)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var host, objectID string
		var now, after float64
		var other bool
		if err := rows.Scan(&host, &objectID, &now, &after, &other); err != nil {
			return err
		}
		impact.Objects++
		switch {
		case now <= 0:
			impact.Unscored++
		case after <= 0:
			impact.Loses.add(now)
		default:
			if other {
				impact.KeepOther++
			} else {
				impact.KeepUnexplained++
			}
			if after < now {
				impact.Lowered++
			}
		}
	}
	return rows.Err()
}

// ruleAbout reads what a rule says about itself from the reason of it that
// the rule tables keep: one with a description, if one has.
func (e *DuckDBEngine) ruleAbout(ctx context.Context, rule RuleRef) (RuleAbout, error) {
	about := RuleAbout{Tags: []string{}, References: []string{}, FalsePositives: []string{}}
	var raw string
	err := e.db.QueryRowContext(ctx, `SELECT reason FROM `+ruleAboutTable+` WHERE kind = $1 AND name = $2`,
		rule.Kind, rule.Name).Scan(&raw)
	if err == sql.ErrNoRows {
		return about, nil
	}
	if err != nil {
		return about, err
	}
	var reason struct {
		Signature map[string]json.RawMessage `json:"signature"`
	}
	if json.Unmarshal([]byte(raw), &reason) != nil {
		return about, nil
	}
	text := func(field string, limit int) string {
		var value string
		if json.Unmarshal(reason.Signature[field], &value) != nil {
			return ""
		}
		return truncateRunes(strings.TrimSpace(value), limit)
	}
	list := func(field string, count, limit int) []string {
		var values []string
		if json.Unmarshal(reason.Signature[field], &values) != nil {
			if single := text(field, limit); single != "" {
				values = []string{single}
			}
		}
		listed := []string{}
		for _, value := range values {
			if value = strings.TrimSpace(value); value != "" && len(listed) < count {
				listed = append(listed, truncateRunes(value, limit))
			}
		}
		return listed
	}
	about.Origin = text("origin", 40)
	about.Description = text("description", 2000)
	about.Author = text("author", 300)
	about.Date = text("date", 40)
	about.ID = text("id", 100)
	about.Tags = list("tags", 30, 100)
	about.References = list("reference", 10, 500)
	if len(about.References) == 0 {
		about.References = list("references", 10, 500)
	}
	about.FalsePositives = list("false_positives", 10, 300)
	return about, nil
}

// entityFolder returns the folder of an entity that is an absolute path of
// Windows (C:\, \\server\share) or of a Unix system, without the trailing
// separator.
func entityFolder(entity string) (string, bool) {
	entity = strings.TrimSpace(entity)
	separator := ""
	switch {
	case len(entity) >= 3 && entity[1] == ':' && (entity[2] == '\\' || entity[2] == '/'):
		separator = string(entity[2])
	case strings.HasPrefix(entity, `\\`):
		separator = `\`
	case strings.HasPrefix(entity, "/"):
		separator = "/"
	default:
		return "", false
	}
	index := strings.LastIndex(entity, separator)
	if index <= 0 {
		return separator, true
	}
	if index == 2 && entity[1] == ':' {
		return entity[:3], true
	}
	return entity[:index], true
}

// groupFolders groups folders as deep as most of them stay together: at the
// deepest level at which the largest groups, as many as listed, hold at least
// four in five of them. All files in C:\Windows\WinSxS\<component> are one
// group C:\Windows\WinSxS, not 1,669. Windows paths are compared without
// regard to case, and a group is named as most of its paths spell it.
func groupFolders(folders []string, listed int) []RuleFolder {
	if len(folders) == 0 {
		return []RuleFolder{}
	}
	type path struct {
		parts     []string
		separator string
		prefix    string
		windows   bool
	}
	paths := make([]path, len(folders))
	deepest := 1
	for index, folder := range folders {
		entry := path{separator: `\`, windows: true}
		switch {
		case strings.HasPrefix(folder, "/"):
			entry.separator, entry.prefix, entry.windows = "/", "/", false
		case strings.HasPrefix(folder, `\\`):
			entry.prefix = `\\`
		case len(folder) >= 3 && folder[2] == '/':
			entry.separator = "/"
		}
		for _, part := range strings.Split(folder, entry.separator) {
			if part != "" {
				entry.parts = append(entry.parts, part)
			}
		}
		paths[index] = entry
		deepest = max(deepest, len(entry.parts))
	}
	group := func(depth int) []RuleFolder {
		counts := map[string]int64{}
		spellings := map[string]map[string]int64{}
		for _, entry := range paths {
			taken := entry.parts[:min(depth, len(entry.parts))]
			name := entry.prefix + strings.Join(taken, entry.separator)
			if len(taken) == 1 && strings.HasSuffix(taken[0], ":") {
				name += entry.separator
			}
			if name == "" {
				name = entry.separator
			}
			key := name
			if entry.windows {
				key = strings.ToLower(name)
			}
			counts[key]++
			if spellings[key] == nil {
				spellings[key] = map[string]int64{}
			}
			spellings[key][name]++
		}
		groups := make([]RuleFolder, 0, len(counts))
		for key, count := range counts {
			named, most := "", int64(0)
			for spelling, seen := range spellings[key] {
				if seen > most || (seen == most && spelling < named) {
					named, most = spelling, seen
				}
			}
			groups = append(groups, RuleFolder{Folder: named, Objects: count})
		}
		sort.Slice(groups, func(i, j int) bool {
			if groups[i].Objects != groups[j].Objects {
				return groups[i].Objects > groups[j].Objects
			}
			return groups[i].Folder < groups[j].Folder
		})
		return groups[:min(listed, len(groups))]
	}
	chosen := group(1)
	for depth := 2; depth <= deepest; depth++ {
		candidate := group(depth)
		var held int64
		for _, folder := range candidate {
			held += folder.Objects
		}
		if held*5 < int64(len(folders))*4 {
			break
		}
		chosen = candidate
	}
	return chosen
}

func typeCounts(counts map[string]int64) []RuleTypeCount {
	listed := make([]RuleTypeCount, 0, len(counts))
	for objectType, count := range counts {
		listed = append(listed, RuleTypeCount{Type: objectType, Objects: count})
	}
	sort.Slice(listed, func(i, j int) bool {
		if listed[i].Objects != listed[j].Objects {
			return listed[i].Objects > listed[j].Objects
		}
		return listed[i].Type < listed[j].Type
	})
	return listed
}

func nullTimePointer(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	moment := value.Time.UTC()
	return &moment
}

func truncateRunes(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
