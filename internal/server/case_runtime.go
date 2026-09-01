package server

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"github.com/NextronSystems/thor-lens/internal/mcp"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

// caseRuntime owns every resource that is tied to one imported case. Keeping
// it separate from the listening HTTP server lets the launcher come up before
// a case exists and activate one after a browser import has completed.
type caseRuntime struct {
	caseDir      string
	meta         *timeline.CaseMeta
	query        *storage.DuckDBEngine
	annotations  *storage.AnnotationsStore
	agentService *AgentService
	apiHandler   http.Handler
	mcpHTTP      http.Handler
	mcpSSE       http.Handler

	lifecycleMu     sync.Mutex
	lifecycleCtx    context.Context
	cancelLifecycle context.CancelFunc
	activeRequests  sync.WaitGroup
	closing         bool
	closeOnce       sync.Once
}

func newCaseRuntime(cfg Config, caseDir string) (*caseRuntime, error) {
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		return nil, fmt.Errorf("load case metadata: %w", err)
	}

	queryEngine, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize query engine: %w", err)
	}

	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		_ = queryEngine.Close()
		return nil, fmt.Errorf("failed to initialize annotations store: %w", err)
	}

	runtime := &caseRuntime{
		caseDir:     caseDir,
		meta:        meta,
		query:       queryEngine,
		annotations: annotations,
	}
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			runtime.Close()
		}
	}()

	agentService, agentErr := NewAgentService(caseDir, cfg.ScenarioDir)
	if agentErr != nil {
		log.Warn().Err(agentErr).Msg("Failed to initialize agent service (agents will not be available)")
	} else {
		agentService.SetAssessmentStore(annotations)
		mcpPort := cfg.Port
		if cfg.MCPPort > 0 {
			mcpPort = cfg.MCPPort
		}
		mcpURL := fmt.Sprintf("http://127.0.0.1:%d/mcp", mcpPort)
		agentService.SetMCPServerURL(mcpURL)
		runtime.agentService = agentService
		log.Debug().Str("mcp_url", mcpURL).Msg("Agent service configured with MCP URL")
	}

	api := NewAPIHandler(queryEngine, annotations, caseDir, agentService)
	apiMux := http.NewServeMux()
	registerCaseAPIRoutes(apiMux, api, agentService != nil)
	runtime.apiHandler = api.WithQuerySnapshot(apiMux)

	if cfg.MCPPort != 0 {
		mcpHandler, mcpErr := mcp.NewHandler(queryEngine, annotations, caseDir)
		if mcpErr != nil {
			return nil, fmt.Errorf("failed to initialize MCP handler: %w", mcpErr)
		}
		mcpPort := cfg.Port
		if cfg.MCPPort > 0 {
			mcpPort = cfg.MCPPort
		}
		baseURL := fmt.Sprintf("http://127.0.0.1:%d/mcp", mcpPort)
		runtime.mcpHTTP = mcpHandler.ServeHTTP()
		runtime.mcpSSE = mcpHandler.ServeSSE(baseURL)
		log.Info().Str("base_url", baseURL).Msg("MCP server enabled (HTTP + SSE transport)")
	}

	cleanupOnError = false
	return runtime, nil
}

// acquireRequest keeps the runtime resources alive for the complete request
// while allowing caseHost to release its global runtime lock before invoking a
// handler. The returned request is cancelled when the runtime is closed, which
// lets persistent transports such as MCP SSE stop promptly during a case
// switch.
func (r *caseRuntime) acquireRequest(request *http.Request) (*http.Request, func(), bool) {
	if r == nil {
		return nil, nil, false
	}

	r.lifecycleMu.Lock()
	if r.lifecycleCtx == nil {
		r.lifecycleCtx, r.cancelLifecycle = context.WithCancel(context.Background())
	}
	if r.closing {
		r.lifecycleMu.Unlock()
		return nil, nil, false
	}

	requestCtx, cancelRequest := context.WithCancel(request.Context())
	stopCancellation := context.AfterFunc(r.lifecycleCtx, cancelRequest)
	r.activeRequests.Add(1)
	r.lifecycleMu.Unlock()

	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			stopCancellation()
			cancelRequest()
			r.activeRequests.Done()
		})
	}
	return request.WithContext(requestCtx), release, true
}

func (r *caseRuntime) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.lifecycleMu.Lock()
		if r.lifecycleCtx == nil {
			r.lifecycleCtx, r.cancelLifecycle = context.WithCancel(context.Background())
		}
		r.closing = true
		cancelLifecycle := r.cancelLifecycle
		r.lifecycleMu.Unlock()

		cancelLifecycle()
		r.activeRequests.Wait()

		if r.agentService != nil {
			if err := r.agentService.Close(); err != nil {
				log.Warn().Err(err).Msg("Failed to close agent service")
			}
		}
		if r.annotations != nil {
			if err := r.annotations.Close(); err != nil {
				log.Warn().Err(err).Msg("Failed to close annotations store")
			}
		}
		if r.query != nil {
			if err := r.query.Close(); err != nil {
				log.Warn().Err(err).Msg("Failed to close query engine")
			}
		}
	})
}

func registerCaseAPIRoutes(mux *http.ServeMux, api *APIHandler, agentsAvailable bool) {
	// Case data.
	mux.HandleFunc("GET /api/meta", api.HandleMeta)
	mux.HandleFunc("GET /api/buckets", api.HandleBuckets)
	mux.HandleFunc("GET /api/buckets-by-type", api.HandleBucketsByType)
	mux.HandleFunc("GET /api/buckets-by-score", api.HandleBucketsByScore)
	mux.HandleFunc("GET /api/tags", api.HandleListAllTags)
	mux.HandleFunc("DELETE /api/tags", api.HandleClearAllTags)
	mux.HandleFunc("GET /api/time-kinds", api.HandleTimeKinds)
	mux.HandleFunc("GET /api/hostname-counts", api.HandleHostnameCounts)
	mux.HandleFunc("GET /api/filtered-counts", api.HandleFilteredCounts)
	mux.HandleFunc("GET /api/config", api.HandleGetConfig)
	mux.HandleFunc("POST /api/config", api.HandleSetConfig)
	mux.HandleFunc("GET /api/events", api.HandleEvents)
	mux.HandleFunc("GET /api/reference-targets", api.HandleReferenceTargets)
	mux.HandleFunc("GET /api/case-events", api.HandleCaseEvents)
	mux.HandleFunc("GET /api/case-events/export", api.HandleCaseEventsExport)
	mux.HandleFunc("GET /api/event/{id}", api.HandleEventDetail)

	// Annotations.
	mux.HandleFunc("GET /api/event/{id}/tags", api.HandleGetTags)
	mux.HandleFunc("POST /api/event/{id}/tags", api.HandleAddTag)
	mux.HandleFunc("DELETE /api/event/{id}/tags/{tag}", api.HandleDeleteTag)
	mux.HandleFunc("PUT /api/event/{id}/case-disposition", api.HandleDismissCaseEvent)
	mux.HandleFunc("DELETE /api/event/{id}/case-disposition", api.HandleRestoreCaseEvent)
	mux.HandleFunc("GET /api/event/{id}/comments", api.HandleGetComments)
	mux.HandleFunc("POST /api/event/{id}/comments", api.HandleAddComment)
	mux.HandleFunc("PUT /api/event/{id}/bookmark", api.HandleSetBookmark)
	mux.HandleFunc("DELETE /api/event/{id}/bookmark", api.HandleDeleteBookmark)

	// Selections and exports.
	mux.HandleFunc("GET /api/selections", api.HandleListSelections)
	mux.HandleFunc("POST /api/selections", api.HandleCreateSelection)
	mux.HandleFunc("GET /api/selections/{id}/events", api.HandleGetSelectionEvents)
	mux.HandleFunc("POST /api/selections/{id}/events", api.HandleAddToSelection)
	mux.HandleFunc("DELETE /api/selections/{id}/events/{eventId}", api.HandleRemoveFromSelection)
	mux.HandleFunc("POST /api/export/selection/{id}", api.HandleExportSelection)
	mux.HandleFunc("POST /api/export/query", api.HandleExportQuery)

	// Exclusion filters.
	mux.HandleFunc("GET /api/exclusion-filters", api.HandleGetExclusionFilters)
	mux.HandleFunc("POST /api/exclusion-filters", api.HandleAddExclusionFilter)
	mux.HandleFunc("DELETE /api/exclusion-filters/{id}", api.HandleRemoveExclusionFilter)

	if !agentsAvailable {
		return
	}
	mux.HandleFunc("GET /api/agents/runs", api.HandleListAgentRuns)
	mux.HandleFunc("GET /api/agents/runs/{run_id}", api.HandleGetAgentRun)
	mux.HandleFunc("POST /api/agents/runs", api.HandleStartAgentRun)
	mux.HandleFunc("POST /api/agents/runs/all", api.HandleStartAllScenarios)
	mux.HandleFunc("POST /api/agents/runs/batch", api.HandleStartBatchAgentRuns)
	mux.HandleFunc("POST /api/agents/runs/{run_id}/stop", api.HandleStopAgentRun)
	mux.HandleFunc("POST /api/agents/runs/{run_id}/pause", api.HandlePauseAgentRun)
	mux.HandleFunc("POST /api/agents/runs/{run_id}/resume", api.HandleResumeAgentRun)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/steps", api.HandleGetAgentRunSteps)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/stats", api.HandleGetAgentRunStats)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/thinking", api.HandleGetAgentThinking)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/annotations", api.HandleGetAgentRunAnnotations)
	mux.HandleFunc("POST /api/agents/runs/{run_id}/revert-annotations", api.HandleRevertAgentRunAnnotations)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/progress", api.HandleGetAgentProgress)
	mux.HandleFunc("DELETE /api/agents/runs/{run_id}", api.HandleDeleteAgentRun)
	mux.HandleFunc("GET /api/agents/config", api.HandleGetAgentConfig)
	mux.HandleFunc("POST /api/agents/config", api.HandleSaveAgentConfig)
	mux.HandleFunc("GET /api/agents/scenarios", api.HandleListScenarios)
	mux.HandleFunc("GET /api/agents/scenarios/content", api.HandleGetScenario)
	mux.HandleFunc("PUT /api/agents/scenarios/content", api.HandleSaveScenario)
	log.Info().Msg("Agent API endpoints enabled")
}
