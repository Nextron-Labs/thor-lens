package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/NextronSystems/thor-lens/internal/mcp"
	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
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
	api          *APIHandler
	apiHandler   http.Handler
	mcpHTTP      http.Handler
	mcpSSE       http.Handler
	mcpHandler   *mcp.Handler
	// agentRuns are the runs that may attribute annotations over MCP.
	agentRuns    *agentRunRegistry
	activationID string
	// lock keeps other THOR Lens processes out of the case. Close releases it
	// after the stores are closed. It is nil for runtimes built without
	// activateCase and when the lock could not be taken, see lockCase.
	lock *filelock.Lock

	lifecycleMu       sync.Mutex
	lifecycleCtx      context.Context
	cancelLifecycle   context.CancelFunc
	activeRequests    sync.WaitGroup
	activeMCPRequests atomic.Int64
	closing           bool
	closeOnce         sync.Once
}

func newCaseRuntime(cfg Config, caseDir string) (*caseRuntime, error) {
	meta, err := timeline.LoadCaseMeta(caseDir)
	if err != nil {
		return nil, fmt.Errorf("load case metadata: %w", err)
	}

	queryEngine, err := storage.NewDuckDBEngineWithOptions(caseDir, cfg.QueryOptions())
	if err != nil {
		return nil, fmt.Errorf("failed to initialize query engine: %w", err)
	}

	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		_ = queryEngine.Close()
		return nil, fmt.Errorf("failed to initialize annotations store: %w", err)
	}
	// The scores of the case leave out its muted reasons from the first
	// query on.
	if err := applyMutedReasons(context.Background(), queryEngine, annotations); err != nil {
		_ = annotations.Close()
		_ = queryEngine.Close()
		return nil, fmt.Errorf("failed to apply the muted reasons: %w", err)
	}
	activationID, err := mcpprotocol.NewCaseActivationID()
	if err != nil {
		_ = annotations.Close()
		_ = queryEngine.Close()
		return nil, fmt.Errorf("failed to create case activation ID: %w", err)
	}

	runtime := &caseRuntime{
		caseDir:      caseDir,
		meta:         meta,
		query:        queryEngine,
		annotations:  annotations,
		agentRuns:    newAgentRunRegistry(),
		activationID: activationID,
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
		agentService.SetConfigPath(cfg.AgentConfigPath())
		agentService.SetMaxActiveRuns(cfg.MaxAgentRuns)
		// Built-in runs register where MCP checks run provenance.
		runtime.agentRuns = agentService.runs
		// With MCP disabled the service gets no URL and refuses to start runs.
		if mcpURL, enabled := MCPEndpoint(cfg); enabled {
			agentService.SetMCPServerURL(mcpURL)
			agentService.SetMCPAuthToken(cfg.AuthToken)
			log.Debug().Str("mcp_url", mcpURL).Msg("Agent service configured with MCP URL")
		}
		runtime.agentService = agentService
	}

	api := NewAPIHandler(queryEngine, annotations, caseDir, agentService)
	runtime.api = api
	runtime.apiHandler = newCaseAPIHandler(api, agentService != nil)

	if baseURL, enabled := MCPEndpoint(cfg); enabled {
		mcpHandler, mcpErr := mcp.NewHandlerWithCaseActivationID(queryEngine, annotations, caseDir, activationID)
		if mcpErr != nil {
			return nil, fmt.Errorf("failed to initialize MCP handler: %w", mcpErr)
		}
		mcpHandler.SetAgentRuns(runtime.agentRuns)
		runtime.mcpHTTP = mcpHandler.ServeHTTP()
		runtime.mcpSSE = mcpHandler.ServeSSE()
		runtime.mcpHandler = mcpHandler
		log.Info().Str("base_url", baseURL).Bool("legacy_sse", cfg.MCPLegacySSE).Msg("MCP server enabled")
	}

	cleanupOnError = false
	return runtime, nil
}

// loadMeta returns the case metadata for a caller that holds a lease on
// generation. It shares the case API's cache, so polling the app state does
// not decode meta.json again while it is unchanged.
func (r *caseRuntime) loadMeta(generation uint64) (*timeline.CaseMeta, error) {
	if r.api == nil {
		return timeline.LoadCaseMeta(r.caseDir)
	}
	meta, _, err := r.api.metaCache.load(r.api.caseDir, generation)
	return meta, err
}

// errCaseClosed is the cause of a case request's cancellation when the case
// closes while the request runs. requestCancelled answers it with 503.
var errCaseClosed = errors.New("the case was closed while the request ran")

// caseCloseGrace is how long a closing case lets its requests finish before it
// cuts their connections. The close cancels them first: a query stops at once,
// and what is left is receiving a request body or sending an answer that is
// already complete. Over loopback that takes milliseconds even for megabytes,
// so a request that still runs after caseCloseGrace waits for a client that
// stopped sending or reading, such as a stalled browser tab or a paused MCP
// client, and would otherwise hold Close and Switch case for as long as that
// client stays connected. Two seconds is also the grace a stopping service
// gives its browser imports (importShutdownGrace).
const caseCloseGrace = 2 * time.Second

// acquireRequest keeps the runtime resources alive for the complete request
// while allowing caseHost to release its global runtime lock before invoking a
// handler. The returned request is cancelled when the runtime is closed, which
// lets persistent transports such as MCP SSE stop promptly during a case
// switch. A request that still runs caseCloseGrace after the close has the
// read and write deadlines of its connection set to now: the read or write it
// is blocked in fails, the handler returns, and the server drops the
// connection. w is the request's ResponseWriter.
func (r *caseRuntime) acquireRequest(w http.ResponseWriter, request *http.Request) (*http.Request, func(), bool) {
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

	controller := http.NewResponseController(w)
	// cutMu orders the cut against release: a connection is never cut after
	// its request returned, when it may already serve the next request.
	var cutMu sync.Mutex
	var returned bool
	var cutTimer *time.Timer
	cut := func() {
		cutMu.Lock()
		defer cutMu.Unlock()
		if !returned {
			// A ResponseWriter without deadlines (httptest's) cannot be cut.
			now := time.Now()
			_ = controller.SetReadDeadline(now)
			_ = controller.SetWriteDeadline(now)
		}
	}

	// The close cancels with errCaseClosed as the cause, which a handler tells
	// apart from a client that went away.
	requestCtx, cancelRequest := context.WithCancelCause(request.Context())
	stopCancellation := context.AfterFunc(r.lifecycleCtx, func() {
		cancelRequest(errCaseClosed)
		cutMu.Lock()
		if !returned {
			cutTimer = time.AfterFunc(caseCloseGrace, cut)
		}
		cutMu.Unlock()
	})
	r.activeRequests.Add(1)
	r.lifecycleMu.Unlock()

	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			stopCancellation()
			cutMu.Lock()
			returned = true
			if cutTimer != nil {
				cutTimer.Stop()
			}
			cutMu.Unlock()
			cancelRequest(nil)
			r.activeRequests.Done()
		})
	}
	return request.WithContext(requestCtx), release, true
}

// acquireOperation keeps case-owned resources alive for internal work that has
// no HTTP request context, such as publishing a receiver projection. The
// caller can then release host-level activation locks before waiting on query
// readers, allowing Close to cancel those readers without a lock cycle.
func (r *caseRuntime) acquireOperation() (func(), bool) {
	if r == nil {
		return nil, false
	}
	r.lifecycleMu.Lock()
	if r.closing {
		r.lifecycleMu.Unlock()
		return nil, false
	}
	r.activeRequests.Add(1)
	r.lifecycleMu.Unlock()

	var releaseOnce sync.Once
	return func() {
		releaseOnce.Do(r.activeRequests.Done)
	}, true
}

// beginClose stops the case's agent runs, rejects new case-bound work and
// cancels active HTTP and detached MCP operations. It deliberately does not
// wait or dispose resources, so the server supervisor can release persistent
// HTTP handlers before graceful HTTP shutdown while the normal case-host close
// path retains disposal ownership.
func (r *caseRuntime) beginClose() {
	if r == nil {
		return
	}
	// The runs go first, before MCP refuses their tool calls. Stopping a run
	// records it in the status store, so this is not done under lifecycleMu.
	if r.agentService != nil {
		r.agentService.BeginClose()
	}
	r.lifecycleMu.Lock()
	if r.lifecycleCtx == nil {
		r.lifecycleCtx, r.cancelLifecycle = context.WithCancel(context.Background())
	}
	r.closing = true
	cancelLifecycle := r.cancelLifecycle
	r.lifecycleMu.Unlock()

	cancelLifecycle()
	// Legacy SSE may detach tool work from the outer HTTP request. Cancel that
	// handler-owned work at the same boundary as the transport request.
	if r.mcpHandler != nil {
		r.mcpHandler.BeginClose()
	}
}

func (r *caseRuntime) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.beginClose()
		r.activeRequests.Wait()
		if r.mcpHandler != nil {
			r.mcpHandler.Close()
		}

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
		if err := r.lock.Close(); err != nil {
			log.Warn().Err(err).Msg("Failed to release case lock")
		}
	})
}

// newCaseAPIHandler routes the API of an open case: every route of
// registerCaseAPIRoutes under the request-wide query-generation lease, and
// the routes that must not hold it for as long as they run outside it.
func newCaseAPIHandler(api *APIHandler, agentsAvailable bool) http.Handler {
	apiMux := http.NewServeMux()
	registerCaseAPIRoutes(apiMux, api, agentsAvailable)
	querySnapshotAPI := api.WithQuerySnapshot(jsonRouteErrors(apiMux))
	caseMux := http.NewServeMux()
	// Keep Operations outside the request-wide query-generation lease so its
	// filesystem walk cannot delay a live publication. The optional audit host
	// inference acquires its own short lease around only that DuckDB query.
	caseMux.HandleFunc("GET /api/operations", api.HandleOperations)
	// The case export streams its answer and takes a lease per page itself.
	// registerCaseAPIRoutes lists it as well, so that another method still
	// answers 405.
	caseMux.HandleFunc("GET /api/case-events/export", api.HandleCaseEventsExport)
	// A connection test waits for a model, which may take minutes to load. It
	// reads no evidence, and registerCaseAPIRoutes lists it as well.
	if agentsAvailable {
		caseMux.HandleFunc("POST /api/agents/config/test", api.HandleTestAgentConnection)
	}
	// A change of the muted reasons changes the scores of the case, which is
	// a publication: it waits for the leases of the other requests, so it
	// cannot hold one itself.
	caseMux.HandleFunc("POST /api/muted-reasons", api.HandleAddMutedReason)
	caseMux.HandleFunc("DELETE /api/muted-reasons/{id}", api.HandleRemoveMutedReason)
	caseMux.HandleFunc("PUT /api/muted-reasons/paused", api.HandleSetMutedReasonsPaused)
	caseMux.Handle("/", querySnapshotAPI)
	return caseMux
}

// jsonRouteErrors answers a request that mux has no route for as the API
// answers its other errors, with a JSON body: 404 for an unknown path, and 405
// with the Allow header for a method the path does not take.
func jsonRouteErrors(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(&routeErrorWriter{ResponseWriter: w}, r)
	})
}

// routeErrorWriter replaces the plain-text 404 and 405 answers of a
// ServeMux with JSON ones.
type routeErrorWriter struct {
	http.ResponseWriter
	replaced bool
}

func (w *routeErrorWriter) WriteHeader(status int) {
	switch status {
	case http.StatusNotFound:
		writeError(w.ResponseWriter, status, "API endpoint not found")
	case http.StatusMethodNotAllowed:
		writeError(w.ResponseWriter, status, "method not allowed")
	default:
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.replaced = true
}

func (w *routeErrorWriter) Write(data []byte) (int, error) {
	if w.replaced {
		return len(data), nil
	}
	return w.ResponseWriter.Write(data)
}

func registerCaseAPIRoutes(mux *http.ServeMux, api *APIHandler, agentsAvailable bool) {
	// Case data.
	mux.HandleFunc("GET /api/meta", api.HandleMeta)
	mux.HandleFunc("GET /api/buckets", api.HandleBuckets)
	mux.HandleFunc("GET /api/buckets-by-type", api.HandleBucketsByType)
	mux.HandleFunc("GET /api/buckets-by-score", api.HandleBucketsByScore)
	mux.HandleFunc("GET /api/tags", api.HandleListAllTags)
	mux.HandleFunc("DELETE /api/tags", api.HandleClearAllTags)
	mux.HandleFunc("POST /api/tags/merge", api.HandleMergeTags)
	mux.HandleFunc("POST /api/tags/merge/{id}/undo", api.HandleUndoTagMerge)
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
	mux.HandleFunc("GET /api/event/{id}/process-tree", api.HandleProcessTree)
	mux.HandleFunc("GET /api/event/{id}/process", api.HandleProcessDetail)
	mux.HandleFunc("GET /api/event/{id}/system-location", api.HandleSystemLocation)
	mux.HandleFunc("GET /api/event/{id}/investigation", api.HandleEventInvestigation)
	mux.HandleFunc("GET /api/systems", api.HandleSystems)
	mux.HandleFunc("GET /api/system-tree", api.HandleSystemTree)
	mux.HandleFunc("GET /api/system-sections", api.HandleSystemSections)
	mux.HandleFunc("GET /api/system-list", api.HandleSystemList)

	// Annotations.
	mux.HandleFunc("GET /api/event/{id}/tags", api.HandleGetTags)
	mux.HandleFunc("POST /api/event/{id}/tags", api.HandleAddTag)
	mux.HandleFunc("DELETE /api/event/{id}/tags/{tag}", api.HandleDeleteTag)
	mux.HandleFunc("PUT /api/event/{id}/case-disposition", api.HandleSetCaseDisposition)
	mux.HandleFunc("DELETE /api/event/{id}/case-disposition", api.HandleRestoreCaseEvent)
	mux.HandleFunc("POST /api/case-dispositions", api.HandleSetCaseDispositions)
	mux.HandleFunc("GET /api/event/{id}/comments", api.HandleGetComments)
	mux.HandleFunc("POST /api/event/{id}/comments", api.HandleAddComment)
	mux.HandleFunc("DELETE /api/event/{id}/comments/{commentId}", api.HandleDeleteComment)
	mux.HandleFunc("POST /api/event/{id}/comments/{commentId}/restore", api.HandleRestoreComment)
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
	mux.HandleFunc("GET /api/muted-reasons", api.HandleGetMutedReasons)
	mux.HandleFunc("GET /api/reason-rules", api.HandleReasonRules)
	mux.HandleFunc("GET /api/rules", api.HandleRules)
	mux.HandleFunc("GET /api/rules/objects", api.HandleRuleObjects)
	mux.HandleFunc("GET /api/rules/detail", api.HandleRuleDetail)
	mux.HandleFunc("GET /api/exclusion-filters", api.HandleGetExclusionFilters)
	mux.HandleFunc("POST /api/exclusion-filters", api.HandleAddExclusionFilter)
	mux.HandleFunc("DELETE /api/exclusion-filters/{id}", api.HandleRemoveExclusionFilter)
	mux.HandleFunc("GET /api/exclusion-filters/preview", api.HandlePreviewExclusionFilter)
	mux.HandleFunc("GET /api/exclusion-filters/hidden", api.HandleExclusionFiltersHidden)

	if !agentsAvailable {
		// The agent store did not open (see newCaseRuntime). Say so on every
		// agent route instead of answering it as an unknown path.
		mux.HandleFunc("/api/agents/", func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, http.StatusServiceUnavailable, "AI agents are not available for this case; the server log says why")
		})
		return
	}
	mux.HandleFunc("GET /api/agents/runs", api.HandleListAgentRuns)
	mux.HandleFunc("GET /api/agents/runs/{run_id}", api.HandleGetAgentRun)
	mux.HandleFunc("POST /api/agents/runs", api.HandleStartAgentRun)
	mux.HandleFunc("POST /api/agents/runs/batch", api.HandleStartBatchAgentRuns)
	mux.HandleFunc("POST /api/agents/runs/{run_id}/stop", api.HandleStopAgentRun)
	mux.HandleFunc("POST /api/agents/runs/{run_id}/pause", api.HandlePauseAgentRun)
	mux.HandleFunc("POST /api/agents/runs/{run_id}/resume", api.HandleResumeAgentRun)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/steps", api.HandleGetAgentRunSteps)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/stats", api.HandleGetAgentRunStats)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/thinking", api.HandleGetAgentThinking)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/annotations", api.HandleGetAgentRunAnnotations)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/outcome", api.HandleGetAgentRunOutcome)
	mux.HandleFunc("POST /api/agents/runs/{run_id}/revert-annotations", api.HandleRevertAgentRunAnnotations)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/revert-preview", api.HandleGetAgentRunRevertPreview)
	mux.HandleFunc("GET /api/agents/annotation-runs", api.HandleListAnnotationOnlyAgentRuns)
	mux.HandleFunc("GET /api/agents/run-outcomes", api.HandleGetAgentRunOutcomes)
	mux.HandleFunc("GET /api/agents/runs/{run_id}/progress", api.HandleGetAgentProgress)
	mux.HandleFunc("DELETE /api/agents/runs/{run_id}", api.HandleDeleteAgentRun)
	mux.HandleFunc("GET /api/agents/config", api.HandleGetAgentConfig)
	mux.HandleFunc("POST /api/agents/config", api.HandleSaveAgentConfig)
	mux.HandleFunc("POST /api/agents/config/test", api.HandleTestAgentConnection)
	mux.HandleFunc("GET /api/agents/scenarios", api.HandleListScenarios)
	mux.HandleFunc("GET /api/agents/scenarios/content", api.HandleGetScenario)
	mux.HandleFunc("PUT /api/agents/scenarios/content", api.HandleSaveScenario)
	log.Info().Msg("Agent API endpoints enabled")
}
