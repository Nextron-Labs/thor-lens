package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

// A caller with a small context window says how many bytes a reply may take.
// Every read tool accepts max_bytes. A reply over it is cut where the tool has
// a way to return less and say so (on_overflow: partial, the default), and is
// otherwise refused with a small error that names the arguments that make it
// smaller (on_overflow: reject). A call without max_bytes is answered as
// before: the built-in agent engine reads complete pages and decodes raw
// fields as JSON, so nothing is cut that a caller did not ask to have cut.
const (
	// minResponseBudgetBytes keeps room for the part of a reply that is never
	// cut: its counts, denominators, warnings and paging fields.
	minResponseBudgetBytes = 4096
	maxResponseBudgetBytes = maxToolResultBytes
	// responseBudgetNoteBytes stays free for the response_budget note and the
	// paging fields a cut adds.
	responseBudgetNoteBytes = 512
	// maxBudgetRetries bounds the calls with a lower limit of a tool whose
	// reply is selected again for the smaller limit (budgetPlan.retry).
	maxBudgetRetries = 4
	// maxBudgetShrinkSteps bounds the shrink steps of fitResponseBudget.
	maxBudgetShrinkSteps = 32
	// minBudgetRawBytes is the shortest cut of a raw field: room for the
	// truncation marker and a few leading bytes.
	minBudgetRawBytes = 160

	overflowPartial = "partial"
	overflowReject  = "reject"
	detailFull      = "full"
	detailCompact   = "compact"

	budgetUnitEntries = "entries"
	budgetUnitBytes   = "bytes"
)

// budgetPlan says how a tool answers within max_bytes. The zero plan cannot
// return less: a reply over the budget is refused.
type budgetPlan struct {
	// page names the top-level list of a paged reply. A cut keeps its first
	// entries and sets count, has_more and next_offset, so the next page
	// continues where the cut one ends.
	page string
	// ranked names a top-level list ordered by importance that has no pages.
	// A cut keeps its first entries.
	ranked string
	// retry names the limit argument of a tool that selects its entries for
	// the limit (a neighborhood of a pivot, say), so a cut list would not be
	// the reply to a smaller limit. The tool is called again with a lower one.
	retry string
	// retryDefault is the tool's limit when the call gives none, retryCount
	// the top-level number of entries the reply holds, and retryAlso further
	// limit arguments that must not exceed the lowered limit.
	retryDefault int
	retryCount   string
	retryAlso    []string
	// fits marks a tool whose handler shrinks its own typed reply
	// (fitResponseBudget).
	fits bool
	// detail marks a tool that lists event summaries and accepts
	// detail: compact.
	detail bool
}

func (plan budgetPlan) partial() bool {
	return plan.page != "" || plan.ranked != "" || plan.retry != "" || plan.fits
}

// budgetPlans holds the plan of every read tool that can return less. A read
// tool without an entry refuses a reply over max_bytes.
var budgetPlans = map[string]budgetPlan{
	"search_events":         {page: "events", detail: true},
	"get_high_score_events": {page: "events", detail: true},
	"get_events_by_tags":    {page: "events", detail: true},
	"get_bookmarked_events": {page: "events", detail: true},
	"get_file_activity":     {page: "events", detail: true},
	"get_process_activity":  {page: "events", detail: true},
	"get_registry_activity": {page: "events", detail: true},

	"list_tags":            {page: "tags"},
	"list_selections":      {page: "selections"},
	"get_selection_events": {page: "event_ids"},
	"list_bookmarks":       {page: "event_ids"},
	"list_scans":           {page: "scans"},

	"get_top_entities": {ranked: "entities"},

	"get_events_around_time":    {retry: "limit", retryDefault: 50, retryCount: "count", detail: true},
	"find_related_events":       {retry: "limit", retryDefault: 50, retryCount: "total_related", retryAlso: []string{"reference_limit"}, detail: true},
	"get_log_line_neighborhood": {retry: "limit", retryDefault: 50, retryCount: "count"},
	"get_process_tree":          {retry: "limit", retryDefault: 50, retryCount: "count"},

	"get_case_info":        {fits: true},
	"get_event":            {fits: true},
	"get_events_by_ids":    {fits: true},
	"get_event_statistics": {fits: true},
	"count_conditions":     {fits: true},
	"get_host":             {fits: true},
	"find_hosts":           {fits: true},
	"get_hosts":            {fits: true},
}

// responseBudget is the budget of one call. maxBytes is zero when the call
// gave none.
type responseBudget struct {
	maxBytes int
	partial  bool
}

type responseBudgetContextKey struct{}

type compactEventsContextKey struct{}

func responseBudgetFromContext(ctx context.Context) responseBudget {
	budget, _ := ctx.Value(responseBudgetContextKey{}).(responseBudget)
	return budget
}

// compactEvents reports whether the call asked for detail: compact.
func compactEvents(ctx context.Context) bool {
	compact, _ := ctx.Value(compactEventsContextKey{}).(bool)
	return compact
}

// responseBudgetNote is the response_budget field of a reply that was cut to
// fit max_bytes. A reply without it is complete for its arguments.
type responseBudgetNote struct {
	MaxBytes int                 `json:"max_bytes"`
	Cut      []responseBudgetCut `json:"cut"`
	Hint     string              `json:"hint,omitempty"`
}

// responseBudgetCut says what one cut left out: Returned of Available entries
// of a list, or bytes of a field.
type responseBudgetCut struct {
	Field     string `json:"field"`
	Unit      string `json:"unit"`
	Returned  int    `json:"returned"`
	Available int    `json:"available"`
}

// declareBudgetArguments adds max_bytes to a read tool, on_overflow when the
// tool can return less, and detail when it lists event summaries. The
// descriptions are short because tools/list repeats them for every tool: they
// leave the range and the values to the schema beside them.
func declareBudgetArguments(tool *mcpgo.Tool) {
	if toolClassByName[tool.Name] != readClass {
		return
	}
	plan := budgetPlans[tool.Name]
	overflow := "a larger one is refused with a hint"
	if plan.partial() {
		overflow = "see on_overflow"
	}
	mcpgo.WithNumber("max_bytes",
		mcpgo.Description("Largest reply in bytes; "+overflow+"."),
		integerArgument(), mcpgo.Min(minResponseBudgetBytes), mcpgo.Max(maxResponseBudgetBytes))(tool)
	if plan.partial() {
		mcpgo.WithString("on_overflow",
			mcpgo.Description("partial (default) cuts a reply over max_bytes and says how in response_budget; reject refuses it."),
			mcpgo.Enum(overflowPartial, overflowReject))(tool)
	}
	if plan.detail {
		mcpgo.WithString("detail",
			mcpgo.Description("compact omits the scan and source metadata of each event and cuts long titles (default full)."),
			mcpgo.Enum(detailFull, detailCompact))(tool)
	}
}

// budgetToolResult makes a read tool answer within the max_bytes of a call.
// It wraps the handler inside boundToolResult, so a reply that is cut to its
// budget is never refused for exceeding maxToolResultBytes first.
func budgetToolResult(tool mcpgo.Tool, handler mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	if toolClassByName[tool.Name] != readClass {
		return handler
	}
	plan := budgetPlans[tool.Name]
	hint := resultTooLargeHint(tool)
	return func(ctx context.Context, request mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		if plan.detail && mcpgo.ParseString(request, "detail", detailFull) == detailCompact {
			ctx = context.WithValue(ctx, compactEventsContextKey{}, true)
		}
		budget := responseBudget{
			maxBytes: mcpgo.ParseInt(request, "max_bytes", 0),
			partial:  plan.partial() && mcpgo.ParseString(request, "on_overflow", overflowPartial) == overflowPartial,
		}
		if budget.maxBytes <= 0 {
			return handler(ctx, request)
		}
		ctx = context.WithValue(ctx, responseBudgetContextKey{}, budget)
		result, err := handler(ctx, request)
		if err != nil || result == nil || result.IsError {
			return result, err
		}
		size := resultTextBytes(result)
		if size <= budget.maxBytes {
			return result, nil
		}
		if budget.partial {
			var fitted *mcpgo.CallToolResult
			switch {
			case plan.page != "":
				fitted = cutReplyList(result, plan.page, budget.maxBytes, true)
			case plan.ranked != "":
				fitted = cutReplyList(result, plan.ranked, budget.maxBytes, false)
			case plan.retry != "":
				fitted, err = retryWithLowerLimit(ctx, request, handler, plan, result, budget.maxBytes)
				if err != nil {
					return nil, err
				}
			}
			if fitted != nil {
				return fitted, nil
			}
		}
		message := "Reply exceeds max_bytes"
		if budget.partial {
			message = "Reply exceeds max_bytes and cannot be cut to fit"
		}
		return toolError(message, map[string]interface{}{
			"tool": tool.Name, "response_bytes": size, "max_bytes": budget.maxBytes, "hint": hint,
		}), nil
	}
}

// resultTextBytes is the size max_bytes bounds: the JSON text of a result. A
// tool with an output schema repeats that JSON as structuredContent.
func resultTextBytes(result *mcpgo.CallToolResult) int {
	size := 0
	for _, content := range result.Content {
		if text, ok := content.(mcpgo.TextContent); ok {
			size += len(text.Text)
		}
	}
	return size
}

// replyFields decodes the top-level fields of a result whose text is one JSON
// object.
func replyFields(result *mcpgo.CallToolResult) (map[string]json.RawMessage, bool) {
	if len(result.Content) != 1 {
		return nil, false
	}
	text, ok := result.Content[0].(mcpgo.TextContent)
	if !ok {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text.Text), &fields); err != nil || fields == nil {
		return nil, false
	}
	return fields, true
}

// withReplyFields returns result with fields as its JSON text and, for a tool
// with an output schema, as its structured content.
func withReplyFields(result *mcpgo.CallToolResult, fields map[string]json.RawMessage) (*mcpgo.CallToolResult, int) {
	data, err := json.Marshal(fields)
	if err != nil {
		return nil, 0
	}
	fitted := *result
	fitted.Content = []mcpgo.Content{mcpgo.NewTextContent(string(data))}
	if result.StructuredContent != nil {
		fitted.StructuredContent = json.RawMessage(data)
	}
	return &fitted, len(data)
}

func rawJSON(value any) json.RawMessage {
	data, _ := json.Marshal(value)
	return data
}

// cutReplyList keeps the first entries of the top-level list key that fit
// maxBytes and adds the response_budget note. A paged list also gets the
// paging fields of the shorter page. It returns nil when not even one entry
// fits, or when the reply has no such list.
func cutReplyList(result *mcpgo.CallToolResult, key string, maxBytes int, paged bool) *mcpgo.CallToolResult {
	fields, ok := replyFields(result)
	if !ok {
		return nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(fields[key], &entries); err != nil || len(entries) == 0 {
		return nil
	}
	room := maxBytes - (resultTextBytes(result) - len(fields[key])) - responseBudgetNoteBytes
	kept := 0
	for kept < len(entries) {
		need := len(entries[kept]) + 1
		if need > room {
			break
		}
		room -= need
		kept++
	}
	for ; kept > 0; kept-- {
		note := responseBudgetNote{
			MaxBytes: maxBytes,
			Cut:      []responseBudgetCut{{Field: key, Unit: budgetUnitEntries, Returned: kept, Available: len(entries)}},
			Hint:     "Lower-ranked entries were left out; narrow the call to see them.",
		}
		fields[key] = rawJSON(entries[:kept])
		if _, counted := fields["count"]; counted {
			fields["count"] = rawJSON(kept)
		}
		if paged {
			var offset int
			_ = json.Unmarshal(fields["offset"], &offset)
			fields["has_more"] = rawJSON(true)
			fields["next_offset"] = rawJSON(offset + kept)
			note.Hint = "The page ends early; continue with next_offset."
		}
		fields["response_budget"] = rawJSON(note)
		if fitted, size := withReplyFields(result, fields); fitted != nil && size <= maxBytes {
			return fitted
		}
	}
	return nil
}

// retryWithLowerLimit calls a tool again with a lower limit until its reply
// fits maxBytes, and adds the response_budget note. It returns nil when the
// reply does not fit with any limit it tried, and the tool's own error result
// when a later call fails.
func retryWithLowerLimit(ctx context.Context, request mcpgo.CallToolRequest, handler mcpserver.ToolHandlerFunc, plan budgetPlan, result *mcpgo.CallToolResult, maxBytes int) (*mcpgo.CallToolResult, error) {
	limit := mcpgo.ParseInt(request, plan.retry, plan.retryDefault)
	available := 0
	for attempt := 0; attempt < maxBudgetRetries; attempt++ {
		fields, ok := replyFields(result)
		if !ok {
			return nil, nil
		}
		var listed int
		if err := json.Unmarshal(fields[plan.retryCount], &listed); err != nil {
			return nil, nil
		}
		if attempt == 0 {
			available = listed
		}
		current := min(limit, listed)
		if current <= 1 {
			return nil, nil
		}
		// Scale by the bytes over the budget; 0.9 leaves room for entries
		// that are larger than the average.
		next := int(float64(current) * float64(maxBytes-responseBudgetNoteBytes) / float64(resultTextBytes(result)) * 0.9)
		next = max(1, min(next, current-1))

		arguments := maps.Clone(request.GetArguments())
		arguments[plan.retry] = float64(next)
		for _, name := range plan.retryAlso {
			if given, isNumber := numericValue(arguments[name]); isNumber && given > float64(next) {
				arguments[name] = float64(next)
			}
		}
		request.Params.Arguments = arguments
		var err error
		result, err = handler(ctx, request)
		if err != nil {
			return nil, err
		}
		if result == nil || result.IsError {
			return result, nil
		}
		limit = next
		fields, ok = replyFields(result)
		if !ok {
			return nil, nil
		}
		fields["response_budget"] = rawJSON(responseBudgetNote{
			MaxBytes: maxBytes,
			Cut:      []responseBudgetCut{{Field: plan.retry, Unit: budgetUnitEntries, Returned: next, Available: available}},
			Hint:     fmt.Sprintf("%s was lowered to %d to fit max_bytes; has_more says that entries were left out.", plan.retry, next),
		})
		if fitted, size := withReplyFields(result, fields); fitted != nil && size <= maxBytes {
			return fitted, nil
		}
	}
	return nil, nil
}

// fitResponseBudget is how a handler with a typed reply answers within the
// call's budget: while the JSON of value exceeds max_bytes, it calls shrink
// with the size and the budget. shrink makes value smaller, records what it
// cut in the reply's response_budget, and reports false when nothing is left
// to cut. A reply that stays too large is refused by budgetToolResult. Without
// a budget, or with on_overflow: reject, shrink is not called.
func fitResponseBudget(ctx context.Context, value any, shrink func(size, maxBytes int) bool) {
	budget := responseBudgetFromContext(ctx)
	if budget.maxBytes <= 0 || !budget.partial {
		return
	}
	for step := 0; step < maxBudgetShrinkSteps; step++ {
		data, err := json.Marshal(value)
		if err != nil || len(data) <= budget.maxBytes {
			return
		}
		if !shrink(len(data), budget.maxBytes) {
			return
		}
	}
}

// halvedBudgetLimit is the next lower cap of a list that a shrink step cuts:
// half the current one, and zero after one.
func halvedBudgetLimit(current int) int {
	if current <= 1 {
		return 0
	}
	return current / 2
}

// lowerRawBudgetCap returns the next cap for raw fields that now take
// rawBytes of a reply of size bytes, the longest of them longest bytes: the
// cap at which they would take the room maxBytes leaves them. It reports false
// when the fields are already as short as a cut makes them.
func lowerRawBudgetCap(longest, rawBytes, size, maxBytes int) (int, bool) {
	if longest <= minBudgetRawBytes || rawBytes <= 0 {
		return 0, false
	}
	room := maxBytes - (size - rawBytes) - responseBudgetNoteBytes
	next := minBudgetRawBytes
	if room > 0 {
		next = int(float64(longest) * float64(room) / float64(rawBytes) * 0.9)
	}
	return max(minBudgetRawBytes, min(next, longest-1)), true
}

// jsonStringBytes is the size of value as a JSON string.
func jsonStringBytes(value string) int {
	data, _ := json.Marshal(value)
	return len(data)
}
