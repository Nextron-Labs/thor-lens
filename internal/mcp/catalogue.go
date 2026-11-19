package mcp

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// A client holds the whole tools/list response in every prompt of its model.
// A client whose model has a small context window therefore names a shorter
// catalogue in the URL of the endpoint it configures: /mcp?catalogue=triage.
// The client says so, as with max_bytes, because only the client knows its
// window; one service answers a small model and a large one side by side.
//
// A catalogue is a listing. It changes what tools/list publishes and nothing
// else: every tool stays registered, checks its arguments and answers
// tools/call, whatever the URL says. The built-in agents call tools by name
// and never list them. A catalogue is therefore not access control.
const (
	catalogueParameter = "catalogue"

	// catalogueFull lists every tool with its output schema. It is the
	// catalogue of a URL without the parameter, and of stdio.
	catalogueFull = "full"
	// catalogueRead lists the tools that change nothing.
	catalogueRead = "read"
	// catalogueTriage lists the read tools a first pass over a case needs.
	catalogueTriage = "triage"
)

// catalogueNames are the values of the catalogue parameter, in the order an
// error lists them.
var catalogueNames = []string{catalogueFull, catalogueRead, catalogueTriage}

// triageCatalogue is the triage catalogue: the overview, the event queries,
// the population tools and three counts. Its descriptions name no tool
// outside it, so a model that reads only this catalogue is not sent to a
// tool it was not shown.
var triageCatalogue = map[string]bool{
	"get_case_info": true,
	"get_schema":    true,

	"search_events":             true,
	"get_high_score_events":     true,
	"get_event":                 true,
	"get_events_by_ids":         true,
	"get_events_around_time":    true,
	"find_related_events":       true,
	"get_log_line_neighborhood": true,

	"get_event_statistics": true,
	"count_conditions":     true,
	"find_hosts":           true,
	"get_hosts":            true,
	"get_host":             true,
	"list_scans":           true,

	"get_hostname_counts":    true,
	"get_object_type_counts": true,
	"get_time_buckets":       true,
	"get_top_entities":       true,
}

// catalogueLists reports whether the catalogue lists the tool.
func catalogueLists(catalogue, tool string) bool {
	switch catalogue {
	case catalogueRead:
		return toolClassByName[tool] == readClass
	case catalogueTriage:
		return triageCatalogue[tool]
	default:
		return true
	}
}

type catalogueContextKey struct{}

// selectCatalogue reads the catalogue parameter of a request's URL for
// publishCatalogue. A value that names no catalogue is answered with 400
// instead of the full catalogue, which a client with a small context window
// would notice only as a prompt that no longer fits. The value matches
// case-insensitively, as an enumerated tool argument does, and an empty one
// means "not given".
func selectCatalogue(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values, given := r.URL.Query()[catalogueParameter]
		if !given {
			next.ServeHTTP(w, r)
			return
		}
		catalogue := catalogueFull
		for index, value := range values {
			name := strings.ToLower(strings.TrimSpace(value))
			if name == "" {
				name = catalogueFull
			}
			known := false
			for _, candidate := range catalogueNames {
				known = known || name == candidate
			}
			if !known || index > 0 && name != catalogue {
				writeTransportError(w, http.StatusBadRequest, fmt.Sprintf("the %s parameter of the MCP endpoint URL must be one of %s", catalogueParameter, strings.Join(catalogueNames, ", ")))
				return
			}
			catalogue = name
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), catalogueContextKey{}, catalogue)))
	})
}

// publishCatalogue shortens the result of tools/list. For a catalogue other
// than the full one it keeps the listed tools and leaves their output schemas
// out: the population tools return the same JSON text and structuredContent,
// which a client that was given no schema does not validate. A request
// without a catalogue, as over stdio, gets every tool.
//
// It runs as a hook after tools/list and not as a tool filter of mcp-go,
// which the server would also apply to tools/call and so refuse every tool
// that a catalogue leaves out.
func publishCatalogue(ctx context.Context, _ any, _ *mcpgo.ListToolsRequest, result *mcpgo.ListToolsResult) {
	catalogue, _ := ctx.Value(catalogueContextKey{}).(string)
	if result == nil || catalogue == "" || catalogue == catalogueFull {
		return
	}
	listed := make([]mcpgo.Tool, 0, len(result.Tools))
	for _, tool := range result.Tools {
		if !catalogueLists(catalogue, tool.Name) {
			continue
		}
		tool.OutputSchema = mcpgo.ToolOutputSchema{}
		tool.RawOutputSchema = nil
		listed = append(listed, tool)
	}
	result.Tools = listed
}

// catalogueHooks are the server hooks that publish a catalogue.
func catalogueHooks() *server.Hooks {
	hooks := &server.Hooks{}
	hooks.AddAfterListTools(publishCatalogue)
	return hooks
}
