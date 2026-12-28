package server

import (
	"net/http"
	"path/filepath"
	"strings"
	"time"

	thormcp "github.com/NextronSystems/thor-lens/internal/mcp"
	"github.com/NextronSystems/thor-lens/internal/version"
)

const (
	setupRequestHeader            = "X-THOR-Lens-Request"
	maxSetupFieldBytes      int64 = 4 << 10
	maxSetupImportFiles           = 256
	maxDiagnosticPreview          = 500
	maxRawDiagnosticPreview       = 8 << 10
	caseRemovalTokenTTL           = 30 * time.Minute
	maxCaseRemovalTokens          = 2048
)

type serverAppState struct {
	Mode string `json:"mode"`
	// Mode is ModeWorkstation or ModeService, see Config.Mode.
	OperatingMode string              `json:"operating_mode"`
	ActiveCase    *caseSummary        `json:"active_case,omitempty"`
	ActiveImport  *importJobDTO       `json:"active_import,omitempty"`
	Ingestion     ingestionServiceDTO `json:"ingestion"`
	MCP           mcpSetupDTO         `json:"mcp"`
	// ExclusionFiltersVersion changes whenever an exclusion filter of the
	// active case is added or removed, from any tab or MCP client, so an open
	// tab knows when to load the filters again.
	ExclusionFiltersVersion string `json:"exclusion_filters_version,omitempty"`
	// CasesElsewhere names release folders with cases next to this one, when
	// the case list was empty at start (see FindCasesElsewhere).
	CasesElsewhere []CasesElsewhere `json:"cases_elsewhere,omitempty"`
}

// mcpSetupDTO exposes only safe service routing and activity metadata. It
// contains no case evidence or credentials and is safe before activation.
type mcpSetupDTO struct {
	Enabled          bool   `json:"enabled"`
	Available        bool   `json:"available"`
	Endpoint         string `json:"endpoint"`
	Transport        string `json:"transport"`
	LocalOnly        bool   `json:"local_only"`
	Authentication   string `json:"authentication"`
	ServerName       string `json:"server_name"`
	Version          string `json:"version"`
	ToolCount        int    `json:"tool_count"`
	ResourceCount    int    `json:"resource_count"`
	ActiveCase       string `json:"active_case"`
	BindingMode      string `json:"binding_mode,omitempty"`
	StatusReason     string `json:"status_reason,omitempty"`
	ActiveRequests   int64  `json:"active_requests"`
	ActiveAgentRuns  int    `json:"active_agent_runs"`
	CaseActivationID string `json:"case_activation_id,omitempty"`
}

func (h *caseHost) handleAppState(w http.ResponseWriter, r *http.Request) {
	lists, err := requestedIngestionLists(r, appStateIngestionLists)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, h.appStateWithLists(lists))
}

func (h *caseHost) appState() serverAppState {
	return h.appStateWithLists(appStateIngestionLists)
}

func (h *caseHost) appStateWithLists(lists ingestionLists) serverAppState {
	state := serverAppState{
		Mode:           "setup",
		OperatingMode:  h.cfg.OperatingMode(),
		Ingestion:      lists.applyToReceiver(h.ingestionState()),
		MCP:            mcpSetupState(h.cfg),
		CasesElsewhere: h.casesElsewhere,
	}

	h.runtimeMu.RLock()
	runtime := h.runtime
	closingRuntime := false
	if runtime != nil {
		releaseRuntime, acquired := runtime.acquireOperation()
		if acquired {
			defer releaseRuntime()
		} else {
			closingRuntime = true
			runtime = nil
		}
	}
	// A pending publication blocks new query leases. Release the host lock
	// before waiting so deactivation can cancel existing readers and let the
	// publication finish; the lifecycle reference keeps these resources alive.
	h.runtimeMu.RUnlock()
	if runtime != nil {
		state.Mode = "ready"
		meta := runtime.meta
		if runtime.query != nil {
			if lease, err := runtime.query.AcquireQueryGeneration(0); err == nil {
				if fresh, loadErr := runtime.loadMeta(lease.Generation()); loadErr == nil {
					meta = fresh
				}
				lease.Release()
			}
		}
		summary := summaryFromMeta(filepath.Base(runtime.caseDir), meta, lists)
		state.ActiveCase = &summary
		state.MCP.Available = runtime.mcpHTTP != nil
		state.MCP.ActiveCase = summary.Name
		state.MCP.CaseActivationID = runtime.activationID
		if runtime.mcpHandler != nil {
			state.MCP.ActiveRequests = runtime.mcpHandler.ActiveRequestCount()
		} else {
			// Tests and deliberately minimal runtimes may supply only an HTTP
			// handler. Production runtimes use the transport-independent handler
			// counter above, which also covers detached legacy SSE work.
			state.MCP.ActiveRequests = runtime.activeMCPRequests.Load()
		}
		if runtime.agentService != nil {
			state.MCP.ActiveAgentRuns = runtime.agentService.ActiveRunCount()
		}
		if runtime.annotations != nil {
			// One aggregate over a table of a few rows. Without it the tab
			// keeps the filters it has and asks again at the next poll.
			if version, err := runtime.annotations.ExclusionFiltersVersion(); err == nil {
				state.ExclusionFiltersVersion = version
			}
		}
	}
	state.MCP.BindingMode, state.MCP.StatusReason = mcpBindingState(h.serviceCaseView(runtime, closingRuntime))

	h.jobsMu.RLock()
	activeImport := h.jobs[h.activeImportID]
	h.jobsMu.RUnlock()
	if activeImport != nil {
		snapshot := activeImport.snapshot()
		state.ActiveImport = &snapshot
	}
	return state
}

func mcpSetupState(cfg Config) mcpSetupDTO {
	endpoint, enabled := MCPEndpoint(cfg)
	return mcpSetupDTO{
		Enabled:        enabled,
		Endpoint:       endpoint,
		Transport:      "streamable_http",
		LocalOnly:      !cfg.listensBeyondLoopback(),
		Authentication: mcpAuthentication(cfg),
		ServerName:     thormcp.ServerName,
		Version:        version.Version,
		ToolCount:      thormcp.RegisteredToolCount,
		ResourceCount:  thormcp.RegisteredResourceCount,
	}
}

// mcpAuthentication names what an MCP client must send: "none", or "token"
// for the access token as a bearer token. It never returns the token.
func mcpAuthentication(cfg Config) string {
	if strings.TrimSpace(cfg.AuthToken) == "" {
		return "none"
	}
	return "token"
}

func requireSetupRequest(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get(setupRequestHeader) != "1" {
		writeError(w, http.StatusForbidden, "missing setup request header")
		return false
	}
	return true
}
