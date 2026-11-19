package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"
)

const mcpDataVersionField = "thor_lens_data_version"

// defaultToolTimeout bounds one tool call. A call holds a query-generation
// lease until it returns, and a waiting live publication blocks every later
// lease behind it, so a query that never finishes would otherwise stall
// ingestion, the web UI and every other tool call.
const defaultToolTimeout = 120 * time.Second

// errToolTimeout is the cancellation cause of a call's own deadline, which
// distinguishes it from a caller deadline or a case deactivation.
var errToolTimeout = errors.New("tool call timed out")

type mcpSnapshotContextKey struct{}

type mcpQuerySnapshot struct {
	meta       *timeline.CaseMeta
	scanStates *storage.ScanStateResolver
	generation uint64
	lease      *storage.QueryGenerationLease
}

type populationContext struct {
	DataVersion               uint64         `json:"data_version"`
	ScanEvidenceStatus        string         `json:"scan_evidence_status"`
	ObservedHosts             int            `json:"observed_hosts"`
	ObservedScans             int            `json:"observed_scans"`
	TrackedScans              int            `json:"tracked_scans"`
	UntrackedScans            int            `json:"untracked_scans"`
	ScanStates                map[string]int `json:"scan_states"`
	PopulationEligibleScans   int            `json:"population_eligible_scans"`
	PopulationIneligibleScans int            `json:"population_ineligible_scans"`
	HostsWithMultipleScans    int            `json:"hosts_with_multiple_scans"`
	// ThunderstormCollections and ThunderstormServices count the tracked
	// scans that a Thunderstorm service sent: the findings of the files one
	// host submitted, and the service's own records. ObservedHosts leaves out
	// the ThunderstormServiceHosts, which hold nothing but a service.
	ThunderstormCollections  int        `json:"thunderstorm_collections,omitempty"`
	ThunderstormServices     int        `json:"thunderstorm_services,omitempty"`
	ThunderstormServiceHosts int        `json:"thunderstorm_service_hosts,omitempty"`
	IngestionLifecycle       string     `json:"ingestion_lifecycle,omitempty"`
	DatasetChanging          bool       `json:"dataset_changing"`
	LastDataReceivedAt       *time.Time `json:"last_data_received_at,omitempty"`
	DenominatorScope         string     `json:"denominator_scope"`
	DenominatorUnit          string     `json:"denominator_unit"`
	Warning                  string     `json:"warning"`
}

func (h *Handler) populationContext(ctx context.Context) populationContext {
	result := populationContext{
		ScanEvidenceStatus: "unavailable",
		ScanStates: map[string]int{
			string(storage.ScanStateReceiving): 0,
			string(storage.ScanStateComplete):  0,
			string(storage.ScanStatePartial):   0,
			string(storage.ScanStateUnknown):   0,
		},
		DenominatorScope: "completed_population_eligible_scans_only",
		DenominatorUnit:  "scan",
		Warning:          "Receiving and partial scans are incomplete populations; absence of a finding in them is not negative evidence. Aggregate counts are timeline-row counts unless stated otherwise.",
	}
	snapshot, err := h.querySnapshot(ctx)
	if err != nil || snapshot.meta == nil {
		return result
	}
	list, err := h.query.ListPopulationScansWithLeaseContext(ctx, snapshot.lease, snapshot.meta.Ingestion)
	if err != nil || list == nil {
		list = &storage.PopulationScanList{DataVersion: snapshot.generation, Scans: storage.ListPopulationScans(snapshot.meta.Ingestion)}
		result = populationContextFromScanList(snapshot, list)
		result.ScanEvidenceStatus = "metadata_only_degraded"
		result.DenominatorScope = "not_available_due_to_scan_evidence_query_failure"
		result.Warning = "Queryable scan evidence could not be loaded. Counts in this population context are metadata-only and must not be used for prevalence or absence conclusions."
		return result
	}
	return populationContextFromScanList(snapshot, list)
}

func populationContextFromScanList(snapshot *mcpQuerySnapshot, list *storage.PopulationScanList) populationContext {
	result := populationContext{
		ScanEvidenceStatus: "unavailable",
		ScanStates: map[string]int{
			string(storage.ScanStateReceiving): 0,
			string(storage.ScanStateComplete):  0,
			string(storage.ScanStatePartial):   0,
			string(storage.ScanStateUnknown):   0,
		},
		DenominatorScope: "completed_population_eligible_scans_only",
		DenominatorUnit:  "scan",
		Warning:          "Receiving, partial, complete-ineligible, and unknown scans are positive-evidence-only populations. Their non-matches are not negative evidence. Timeline-row and source-record counts are different units.",
	}
	if snapshot == nil || snapshot.meta == nil {
		result.DenominatorScope = "not_available"
		return result
	}
	if list != nil {
		result.ScanEvidenceStatus = "queryable"
	}
	result.DataVersion = snapshot.generation
	if list != nil && list.DataVersion != 0 {
		result.DataVersion = list.DataVersion
	}
	// serviceOnly holds each host that has a Thunderstorm service and, as far
	// as the scans say, nothing else: the server that scanned the samples.
	serviceOnly := make(map[string]bool)
	hostScans := make(map[string]map[string]struct{})
	for _, hostname := range snapshot.meta.Hostnames {
		key := strings.ToLower(strings.TrimSpace(hostname))
		if key != "" {
			if hostScans[key] == nil {
				hostScans[key] = make(map[string]struct{})
			}
		}
	}
	if list != nil {
		result.ObservedScans = len(list.Scans)
		for _, scan := range list.Scans {
			state := scan.ScanState
			if !storage.ValidScanState(state) {
				state = string(storage.ScanStateUnknown)
			}
			result.ScanStates[state]++
			hostKey := strings.ToLower(strings.TrimSpace(scan.Hostname))
			if hostKey != "" {
				if hostScans[hostKey] == nil {
					hostScans[hostKey] = make(map[string]struct{})
				}
				hostScans[hostKey][strings.TrimSpace(scan.ScanID)] = struct{}{}
				isService := scan.Tracked && scan.Kind == timeline.ScanKindThunderstormService
				if only, seen := serviceOnly[hostKey]; !seen || only {
					serviceOnly[hostKey] = isService
				}
			}
			switch {
			case !scan.Tracked:
			case scan.Kind == timeline.ScanKindThunderstormService:
				result.ThunderstormServices++
			case scan.Kind == timeline.ScanKindThunderstormCollection:
				result.ThunderstormCollections++
			}
			if scan.Tracked {
				result.TrackedScans++
				if scan.ScanState == string(storage.ScanStateComplete) && scan.PopulationEligible {
					result.PopulationEligibleScans++
				} else {
					result.PopulationIneligibleScans++
				}
			} else {
				result.UntrackedScans++
			}
		}
	}
	for _, only := range serviceOnly {
		if only {
			result.ThunderstormServiceHosts++
		}
	}
	result.ObservedHosts = len(hostScans) - result.ThunderstormServiceHosts
	for _, scans := range hostScans {
		if len(scans) > 1 {
			result.HostsWithMultipleScans++
		}
	}
	if result.ThunderstormCollections > 0 {
		result.Warning += " A Thunderstorm collection (kind thunderstorm_collection) holds the findings of the files one host submitted to a Thunderstorm service: it covers those files, not the host, files without a finding leave no record, and its end cannot be observed. It is never a denominator element."
	}
	if snapshot.meta.Ingestion != nil {
		meta := snapshot.meta.Ingestion
		result.IngestionLifecycle = strings.TrimSpace(meta.Lifecycle)
		result.DatasetChanging = strings.EqualFold(result.IngestionLifecycle, "open") || strings.EqualFold(result.IngestionLifecycle, "finalizing")
		result.LastDataReceivedAt = meta.LastReceivedAt
	}
	if snapshot.meta.Ingestion == nil || result.TrackedScans == 0 {
		result.DenominatorScope = "not_available"
		return result
	}
	return result
}

// addTool rejects calls pinned to another case activation and calls whose
// arguments do not match the tool's input schema, then pins each accepted
// invocation (rather than each SQL statement) to one data generation and
// bounds its run time with toolCallTimeout.
func (h *Handler) addTool(tool mcpgo.Tool, handler mcpserver.ToolHandlerFunc) {
	h.registerTool(tool, handler, true)
}

// addAnnotationTool registers a tool that only reads or deletes rows of the
// SQLite annotation sidecar. It keeps the case-activation pin, the request
// lifecycle (a middleware, so Close still drains the call before the store
// closes) and the run-time bound of addTool, but takes no query-generation
// lease. The evidence view is never read, so there is no generation to pin, and
// a lease would only queue the call behind a pending live publication: a
// sync.RWMutex admits no new reader once a writer waits, and that writer waits
// for the slowest running query.
//
// Its handler may use only h.annotations; a test enforces that. A tool that
// validates event IDs against DuckDB or records a new event reference must use
// addTool instead: a scan removal inspects the saved references while it holds
// the exclusive lease, and the lease is what keeps such writers from adding one
// between that check and the removal.
func (h *Handler) addAnnotationTool(tool mcpgo.Tool, handler mcpserver.ToolHandlerFunc) {
	h.registerTool(tool, handler, false)
}

// registerTool is the shared implementation of addTool and addAnnotationTool.
// It publishes the hints of the tool's class (applyToolClass).
func (h *Handler) registerTool(tool mcpgo.Tool, handler mcpserver.ToolHandlerFunc, pinGeneration bool) {
	applyToolClass(&tool)
	declareBudgetArguments(&tool)
	handler = boundToolResult(tool, budgetToolResult(tool, handler))
	arguments := compileToolArguments(tool.InputSchema)
	h.server.AddTool(tool, func(ctx context.Context, request mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		timeout := h.toolCallTimeout()
		ctx, cancel := context.WithTimeoutCause(ctx, timeout, errToolTimeout)
		defer cancel()

		// Reading the current generation takes the gate's read lock, so a call
		// that is not pinned to evidence must not do it even to report a rejection.
		currentGeneration := func() uint64 {
			if !pinGeneration {
				return 0
			}
			return h.query.CurrentQueryGeneration()
		}
		expectedActivationID, err := requestedMCPCaseActivationID(request)
		if err != nil {
			return h.withMCPResultMetadata(toolError(err.Error()), currentGeneration()), nil
		}
		if expectedActivationID != "" && expectedActivationID != h.caseActivationID {
			return h.withMCPResultMetadata(toolError("active case changed; reconnect before retrying"), currentGeneration()), nil
		}
		decoded, invalid := arguments.decode(request.Params.Arguments)
		if invalid != nil {
			return h.withMCPResultMetadata(invalid, currentGeneration()), nil
		}
		request.Params.Arguments = decoded
		if !pinGeneration {
			result, err := handler(ctx, request)
			result, err = toolTimeoutResult(ctx, timeout, result, err)
			return h.withMCPResultMetadata(result, 0), err
		}

		expected, err := requestedMCPDataVersion(request)
		if err != nil {
			return h.withMCPResultMetadata(toolError(err.Error()), h.query.CurrentQueryGeneration()), nil
		}
		lease, err := h.query.AcquireQueryGeneration(expected)
		if err != nil {
			if errors.Is(err, storage.ErrQueryGenerationChanged) {
				return h.withMCPResultMetadata(toolError("case data changed; refresh and retry", map[string]interface{}{
					mcpDataVersionField: h.query.CurrentQueryGeneration(),
				}), h.query.CurrentQueryGeneration()), nil
			}
			return h.withMCPResultMetadata(toolError("case data is unavailable"), h.query.CurrentQueryGeneration()), nil
		}
		defer lease.Release()

		meta, err := timeline.LoadCaseMeta(h.caseDir)
		if err != nil {
			return h.withMCPResultMetadata(toolError("case metadata is unavailable"), lease.Generation()), nil
		}
		snapshot := &mcpQuerySnapshot{
			meta: meta, scanStates: storage.NewScanStateResolver(meta.Ingestion), generation: lease.Generation(), lease: lease,
		}
		result, err := handler(context.WithValue(ctx, mcpSnapshotContextKey{}, snapshot), request)
		result, err = toolTimeoutResult(ctx, timeout, result, err)
		return h.withMCPResultMetadata(result, snapshot.generation), err
	})
}

func (h *Handler) toolCallTimeout() time.Duration {
	if h.toolTimeout > 0 {
		return h.toolTimeout
	}
	return defaultToolTimeout
}

// toolTimeoutResult replaces a failed outcome with a narrowing hint when the
// call's own deadline expired, because the handler only reports the interrupted
// query as a storage failure. A result that did finish is returned unchanged:
// write tools may already have committed, and the caller must learn that.
func toolTimeoutResult(ctx context.Context, timeout time.Duration, result *mcpgo.CallToolResult, err error) (*mcpgo.CallToolResult, error) {
	if !errors.Is(context.Cause(ctx), errToolTimeout) || (err == nil && result != nil && !result.IsError) {
		return result, err
	}
	limit := timeout.String()
	if timeout%time.Second == 0 {
		limit = fmt.Sprintf("%ds", int64(timeout/time.Second))
	}
	return toolError(fmt.Sprintf("tool call exceeded %s; narrow the query (time range, min_score, object_type, smaller limit)", limit)), nil
}

// withMCPResultMetadata adds the case activation identity and, unless the call
// was not pinned to a generation (zero), the data version to a result.
func (h *Handler) withMCPResultMetadata(result *mcpgo.CallToolResult, generation uint64) *mcpgo.CallToolResult {
	if result == nil {
		return nil
	}
	if result.Meta == nil {
		result.Meta = &mcpgo.Meta{}
	}
	if result.Meta.AdditionalFields == nil {
		result.Meta.AdditionalFields = make(map[string]any)
	}
	if generation != 0 {
		result.Meta.AdditionalFields[mcpDataVersionField] = generation
	}
	result.Meta.AdditionalFields[mcpprotocol.CaseActivationIDMetaField] = h.caseActivationID
	return result
}

func requestedMCPCaseActivationID(request mcpgo.CallToolRequest) (string, error) {
	headerValue := strings.TrimSpace(request.Header.Get(mcpprotocol.CaseActivationIDHeader))
	metaValue := ""
	if request.Params.Meta != nil && request.Params.Meta.AdditionalFields != nil {
		if raw, present := request.Params.Meta.AdditionalFields[mcpprotocol.CaseActivationIDMetaField]; present {
			value, ok := raw.(string)
			if !ok || strings.TrimSpace(value) == "" {
				return "", fmt.Errorf("%s must be a non-empty string", mcpprotocol.CaseActivationIDMetaField)
			}
			metaValue = strings.TrimSpace(value)
		}
	}
	if headerValue != "" && metaValue != "" && headerValue != metaValue {
		return "", fmt.Errorf("conflicting MCP case activation IDs")
	}
	if headerValue != "" {
		return headerValue, nil
	}
	return metaValue, nil
}

func requestedMCPDataVersion(request mcpgo.CallToolRequest) (uint64, error) {
	if request.Params.Meta == nil || request.Params.Meta.AdditionalFields == nil {
		return 0, nil
	}
	raw, ok := request.Params.Meta.AdditionalFields[mcpDataVersionField]
	if !ok || raw == nil {
		return 0, nil
	}
	var text string
	switch value := raw.(type) {
	case string:
		text = value
	case json.Number:
		text = value.String()
	case float64:
		if value <= 0 || value != float64(uint64(value)) {
			return 0, fmt.Errorf("%s must be a positive integer", mcpDataVersionField)
		}
		text = strconv.FormatUint(uint64(value), 10)
	case int:
		text = strconv.Itoa(value)
	case int64:
		text = strconv.FormatInt(value, 10)
	case uint64:
		text = strconv.FormatUint(value, 10)
	default:
		return 0, fmt.Errorf("%s must be a positive integer", mcpDataVersionField)
	}
	version, err := strconv.ParseUint(strings.TrimSpace(text), 10, 64)
	if err != nil || version == 0 {
		return 0, fmt.Errorf("%s must be a positive integer", mcpDataVersionField)
	}
	return version, nil
}

// errNoQuerySnapshot reports a handler run outside addTool and the case-info
// resource, the only callers that pin a query generation.
var errNoQuerySnapshot = errors.New("the call holds no query-generation lease")

// querySnapshot returns the case metadata and query-generation lease that
// addTool or the case-info resource pinned for this call.
func (h *Handler) querySnapshot(ctx context.Context) (*mcpQuerySnapshot, error) {
	if snapshot, ok := ctx.Value(mcpSnapshotContextKey{}).(*mcpQuerySnapshot); ok && snapshot != nil && snapshot.lease != nil {
		return snapshot, nil
	}
	return nil, errNoQuerySnapshot
}
