package status

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// TracePageMax is the most entries one page of a stored trace holds.
const TracePageMax = 5000

// TraceTextMax is the longest text a trace search accepts, in bytes.
const TraceTextMax = 256

// InvestigationTraceQuery selects one page of a run's stored trace. Without
// After, the page holds the newest matching entries before Before (or the
// newest of all); with After, the oldest matching entries after it (and
// before Before, when set). Phases, Kinds and Text narrow the trace: an entry
// matches when its phase is one of Phases, its kind one of Kinds, and Text
// appears in one of its text fields, ignoring ASCII case.
type InvestigationTraceQuery struct {
	After  *int64
	Before *int64
	Phases []string
	Kinds  []string
	Text   string
	// Limit is the page size: 50 when not positive, at most TracePageMax.
	Limit int
}

// InvestigationTracePage is one page of a run's stored trace, in sequence
// order. Total counts the matching entries of the whole trace; MoreBefore and
// MoreAfter say whether matching entries come before and after the page.
type InvestigationTracePage struct {
	Entries    []InvestigationTraceEntry
	Total      int
	MoreBefore bool
	MoreAfter  bool
}

// traceTextColumns are the fields a trace search reads.
var traceTextColumns = []string{"summary", "details", "query", "decision", "tool_name", "event_id", "todo_id"}

// escapeLike makes text a literal LIKE pattern for ESCAPE '\'.
func escapeLike(text string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text)
}

// traceFilter returns the condition and arguments that select a run's
// entries matching query's filters, without its cursors.
func traceFilter(runID string, query InvestigationTraceQuery) (string, []any) {
	conditions := []string{"run_id = ?"}
	args := []any{runID}
	in := func(column string, values []string) {
		if len(values) == 0 {
			return
		}
		conditions = append(conditions, column+" IN (?"+strings.Repeat(", ?", len(values)-1)+")")
		for _, value := range values {
			args = append(args, value)
		}
	}
	in("phase", query.Phases)
	in("kind", query.Kinds)
	if query.Text != "" {
		pattern := "%" + escapeLike(query.Text) + "%"
		matches := make([]string, 0, len(traceTextColumns))
		for _, column := range traceTextColumns {
			matches = append(matches, column+` LIKE ? ESCAPE '\'`)
			args = append(args, pattern)
		}
		conditions = append(conditions, "("+strings.Join(matches, " OR ")+")")
	}
	return strings.Join(conditions, " AND "), args
}

// QueryInvestigationTrace returns one page of a run's stored trace. A run
// without a trace, or without a record, has an empty one.
func (s *StatusStore) QueryInvestigationTrace(runID string, query InvestigationTraceQuery) (InvestigationTracePage, error) {
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, TracePageMax)
	filter, filterArgs := traceFilter(runID, query)

	where := filter
	args := append([]any(nil), filterArgs...)
	if query.After != nil {
		where += " AND sequence > ?"
		args = append(args, *query.After)
	}
	if query.Before != nil {
		where += " AND sequence < ?"
		args = append(args, *query.Before)
	}
	order := "DESC"
	if query.After != nil {
		order = "ASC"
	}
	rows, err := s.db.Query(`
		SELECT id, run_id, sequence, timestamp, phase, kind, summary, details,
		       event_id, todo_id, tool_name, query, result_count, decision, metadata_json
		FROM agent_investigation_trace
		WHERE `+where+`
		ORDER BY sequence `+order+`
		LIMIT ?`, append(args, limit)...)
	if err != nil {
		return InvestigationTracePage{}, fmt.Errorf("get investigation trace: %w", err)
	}
	entries, err := scanInvestigationTrace(rows)
	if err != nil {
		return InvestigationTracePage{}, err
	}
	if order == "DESC" {
		for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
			entries[i], entries[j] = entries[j], entries[i]
		}
	}

	page := InvestigationTracePage{Entries: entries}
	if err := s.db.QueryRow("SELECT COUNT(*) FROM agent_investigation_trace WHERE "+filter, filterArgs...).
		Scan(&page.Total); err != nil {
		return InvestigationTracePage{}, fmt.Errorf("count investigation trace: %w", err)
	}
	exists := func(condition string, sequence int64) (bool, error) {
		var found bool
		err := s.db.QueryRow("SELECT EXISTS (SELECT 1 FROM agent_investigation_trace WHERE "+filter+" AND "+condition+")",
			append(append([]any(nil), filterArgs...), sequence)...).Scan(&found)
		if err != nil {
			return false, fmt.Errorf("page investigation trace: %w", err)
		}
		return found, nil
	}
	switch {
	case len(entries) > 0:
		if page.MoreBefore, err = exists("sequence < ?", entries[0].Sequence); err != nil {
			return InvestigationTracePage{}, err
		}
		if page.MoreAfter, err = exists("sequence > ?", entries[len(entries)-1].Sequence); err != nil {
			return InvestigationTracePage{}, err
		}
	default:
		// An empty page lies between its cursors.
		if query.After != nil {
			if page.MoreBefore, err = exists("sequence <= ?", *query.After); err != nil {
				return InvestigationTracePage{}, err
			}
		}
		if query.Before != nil {
			if page.MoreAfter, err = exists("sequence >= ?", *query.Before); err != nil {
				return InvestigationTracePage{}, err
			}
		}
	}
	return page, nil
}

// scanInvestigationTrace reads and closes the trace rows of a query.
func scanInvestigationTrace(rows *sql.Rows) ([]InvestigationTraceEntry, error) {
	defer rows.Close()
	entries := make([]InvestigationTraceEntry, 0)
	for rows.Next() {
		var entry InvestigationTraceEntry
		var timestamp string
		var details, eventID, todoID, toolName, query, decision, metadataJSON sql.NullString
		var resultCount sql.NullInt64
		if err := rows.Scan(
			&entry.ID, &entry.RunID, &entry.Sequence, &timestamp, &entry.Phase,
			&entry.Kind, &entry.Summary, &details, &eventID, &todoID, &toolName,
			&query, &resultCount, &decision, &metadataJSON,
		); err != nil {
			return nil, fmt.Errorf("scan investigation trace: %w", err)
		}
		entry.Timestamp = parseTimeString(timestamp)
		entry.Details = details.String
		entry.EventID = eventID.String
		entry.TodoID = todoID.String
		entry.ToolName = toolName.String
		entry.Query = query.String
		entry.Decision = decision.String
		if resultCount.Valid {
			value := int(resultCount.Int64)
			entry.ResultCount = &value
		}
		if metadataJSON.Valid && metadataJSON.String != "" {
			if err := json.Unmarshal([]byte(metadataJSON.String), &entry.Metadata); err != nil {
				return nil, fmt.Errorf("parse investigation trace metadata: %w", err)
			}
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}
