package server

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/status"
)

// ThinkingLogPage is one page of a run's stored trace as the API sends it.
type ThinkingLogPage struct {
	Entries    []ThinkingLogEntry
	Total      int
	MoreBefore bool
	MoreAfter  bool
	// TrimmedEntries counts the entries trace retention removed from the
	// run's stored trace.
	TrimmedEntries int64
}

// GetThinkingLogPage returns one page of a run's stored trace, also while
// its worker is active: the worker stores each entry as the run adds it.
func (s *AgentService) GetThinkingLogPage(runID string, query status.InvestigationTraceQuery) (*ThinkingLogPage, error) {
	run, err := s.statusStore.GetRun(runID)
	if err != nil {
		return nil, err
	}
	page, err := s.statusStore.QueryInvestigationTrace(runID, query)
	if err != nil {
		return nil, err
	}
	result := &ThinkingLogPage{
		Entries:        make([]ThinkingLogEntry, 0, len(page.Entries)),
		Total:          page.Total,
		MoreBefore:     page.MoreBefore,
		MoreAfter:      page.MoreAfter,
		TrimmedEntries: run.TraceEntriesTrimmed,
	}
	for _, entry := range page.Entries {
		result.Entries = append(result.Entries, ThinkingLogEntry{
			Decision: entry.Decision, Details: entry.Details, EventID: entry.EventID, Kind: entry.Kind,
			Metadata: entry.Metadata, Phase: entry.Phase, Query: entry.Query, ResultCount: entry.ResultCount,
			Sequence: &entry.Sequence, Summary: entry.Summary, Timestamp: entry.Timestamp,
			TodoID: entry.TodoID, ToolName: entry.ToolName,
		})
	}
	return result, nil
}

// parseTraceQuery reads the thinking route's parameters. paged is true when
// the request names a cursor or a filter, which only the stored trace
// answers. limit keeps its old leniency: a value that is not a positive
// number means the default.
func parseTraceQuery(values url.Values) (query status.InvestigationTraceQuery, paged bool, err error) {
	query.Limit = 50
	if limit, err := strconv.Atoi(values.Get("limit")); err == nil && limit > 0 {
		query.Limit = limit
	}
	for _, name := range []string{"after", "before"} {
		raw := values.Get(name)
		if raw == "" {
			continue
		}
		sequence, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || sequence < 0 {
			return query, false, fmt.Errorf("%s must be a trace sequence number, 0 or more", name)
		}
		if name == "after" {
			query.After = &sequence
		} else {
			query.Before = &sequence
		}
	}
	list := func(name string) []string {
		var result []string
		for _, value := range values[name] {
			for _, item := range strings.Split(value, ",") {
				if item = strings.TrimSpace(item); item != "" {
					result = append(result, item)
				}
			}
		}
		return result
	}
	query.Phases = list("phase")
	query.Kinds = list("kind")
	query.Text = strings.TrimSpace(values.Get("q"))
	if len(query.Text) > status.TraceTextMax {
		return query, false, fmt.Errorf("q must be at most %d bytes", status.TraceTextMax)
	}
	paged = query.After != nil || query.Before != nil || len(query.Phases) > 0 || len(query.Kinds) > 0 || query.Text != ""
	return query, paged, nil
}
