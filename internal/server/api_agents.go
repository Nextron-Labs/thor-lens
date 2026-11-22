package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

// Agent API handlers. registerCaseAPIRoutes adds their routes only when the
// case has an agent service, and a {run_id} wildcard never matches an empty
// path segment, so the handlers check neither.

// agentErrorStatus returns the HTTP status for an AgentService error. Errors
// without a kind are server-side failures.
func agentErrorStatus(err error) int {
	switch {
	case errors.Is(err, errAgentInvalidRequest):
		return http.StatusBadRequest
	case errors.Is(err, errAgentNotFound), errors.Is(err, status.ErrRunNotFound), errors.Is(err, status.ErrStatsNotFound):
		return http.StatusNotFound
	case errors.Is(err, errAgentConflict):
		return http.StatusConflict
	case errors.Is(err, errAgentTooManyRuns):
		// The request is valid and succeeds unchanged once a run has ended.
		return http.StatusTooManyRequests
	case errors.Is(err, errAgentUnavailable):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// writeAgentError answers an AgentService error. An error with a kind is the
// client's to act on, and its text says how. Any other is a failure on the
// server's side: see writeInternalError.
func writeAgentError(w http.ResponseWriter, r *http.Request, msg string, err error) {
	code := agentErrorStatus(err)
	if code == http.StatusInternalServerError {
		writeInternalError(w, r, msg, err)
		return
	}
	writeError(w, code, err.Error())
}

// writeAgentConfigFileError answers a stored configuration file that does not
// load or cannot be saved. The file and what is wrong with it are the analyst's
// to fix, and no driver is involved, so the answer keeps err's text.
func writeAgentConfigFileError(w http.ResponseWriter, r *http.Request, msg string, err error) {
	logInternalError(r, msg, err)
	writeError(w, http.StatusInternalServerError, fmt.Sprintf("%s: %v", msg, err))
}

// HandleListAgentRuns lists agent runs, newest first. after_run, the ID of
// the last run of a page, lists the runs after it.
func (h *APIHandler) HandleListAgentRuns(w http.ResponseWriter, r *http.Request) {
	statusFilter := r.URL.Query().Get("status")
	limit := 500 // Increased default to show more historical runs
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	afterRun := r.URL.Query().Get("after_run")
	runs, err := h.agentService.ListRunsAfter(statusFilter, limit, afterRun)
	if errors.Is(err, status.ErrRunNotFound) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("after_run names no run: %s; list from the start", afterRun))
		return
	}
	if err != nil {
		writeInternalError(w, r, "Failed to list agent runs", err)
		return
	}

	writeJSON(w, runs)
}

// HandleGetAgentRun gets a single agent run
func (h *APIHandler) HandleGetAgentRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")

	run, err := h.agentService.GetRunStatus(runID)
	if err != nil {
		writeAgentError(w, r, "Failed to load agent run", err)
		return
	}

	// Enrich with steps and stats. A run from before stats rows existed has
	// none; any other failure is the store's.
	steps, err := h.agentService.GetRunSteps(runID)
	if err != nil {
		writeAgentError(w, r, "Failed to load agent run steps", err)
		return
	}
	stats, err := h.agentService.GetRunStats(runID)
	if err != nil && !errors.Is(err, status.ErrStatsNotFound) {
		writeAgentError(w, r, "Failed to load agent run statistics", err)
		return
	}

	response := map[string]interface{}{
		"run_id":                   run.RunID,
		"scenario_id":              run.ScenarioID,
		"scenario_name":            run.ScenarioName,
		"scenario_path":            run.ScenarioPath,
		"llm_provider":             run.LLMProvider,
		"llm_model":                run.LLMModel,
		"status":                   run.Status,
		"started_at":               run.StartedAt,
		"dry_run":                  run.DryRun,
		"annotation_revert_status": run.AnnotationRevertStatus,
		"steps":                    steps,
		"stats":                    stats,
	}
	if run.Limits != nil {
		response["limits"] = run.Limits
	}
	if run.TraceEntriesTrimmed > 0 {
		response["trace_entries_trimmed"] = run.TraceEntriesTrimmed
	}

	if run.CompletedAt != nil {
		response["completed_at"] = run.CompletedAt
	}
	if run.ErrorMessage != "" {
		response["error_message"] = run.ErrorMessage
	}
	if run.AnnotationsRevertedAt != nil {
		response["annotations_reverted_at"] = run.AnnotationsRevertedAt
	}

	writeJSON(w, response)
}

// inlineAgentConfigRefused answers a run start that carries "config". A run
// uses the stored configuration only, so that a request cannot send case
// evidence, or the stored key, to an endpoint the operator never configured.
const inlineAgentConfigRefused = "config is not accepted: a run uses the stored agent configuration " +
	"(Agent Management, Configure LLM, or POST /api/agents/config)"

// HandleStartAgentRun starts a new agent run
func (h *APIHandler) HandleStartAgentRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ScenarioPath string          `json:"scenario_path"`
		DryRun       bool            `json:"dry_run"`
		MaxActions   int             `json:"max_actions,omitempty"`
		Config       json.RawMessage `json:"config,omitempty"`
		// SeedEventID starts an event investigation: the run starts from this
		// event, along Dimensions (folder, user, rule). Without the field
		// every dimension the event has is searched; an empty list searches
		// none and investigates the event alone. The scenario is then the
		// built-in event investigation unless scenario_path names another
		// that starts from an event.
		SeedEventID string   `json:"seed_event_id,omitempty"`
		Dimensions  []string `json:"dimensions"`
	}

	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, fmt.Sprintf("Invalid request: %v", err))
		return
	}
	if req.Config != nil {
		writeError(w, http.StatusBadRequest, inlineAgentConfigRefused)
		return
	}
	seedEventID := strings.TrimSpace(req.SeedEventID)
	if seedEventID != "" && req.ScenarioPath == "" {
		req.ScenarioPath = eventInvestigationScenarioPath
	}
	if seedEventID == "" && len(req.Dimensions) > 0 {
		writeError(w, http.StatusBadRequest, "dimensions need seed_event_id: the event the investigation starts from")
		return
	}

	if req.ScenarioPath == "" {
		writeError(w, http.StatusBadRequest, "scenario_path is required")
		return
	}

	agentConfig, err := h.agentService.GetConfig()
	if err != nil {
		writeAgentConfigFileError(w, r, "Failed to load config", err)
		return
	}
	if err := agentconfig.Validate(agentConfig); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid agent configuration: %v", err))
		return
	}

	// Use background context since the agent runs asynchronously after HTTP response
	var runID string
	if seedEventID != "" {
		seed, _, ok := h.eventInvestigationSeed(w, r, seedEventID)
		if !ok {
			return
		}
		runID, err = h.agentService.StartEventInvestigation(context.Background(), req.ScenarioPath, agentConfig, req.DryRun, req.MaxActions, seed, req.Dimensions)
	} else {
		runID, err = h.agentService.StartRun(context.Background(), req.ScenarioPath, agentConfig, req.DryRun, req.MaxActions)
	}
	if err != nil {
		writeAgentError(w, r, "Failed to start agent run", err)
		return
	}

	writeJSON(w, map[string]string{"run_id": runID})
}

// HandleStartBatchAgentRuns starts multiple agent runs in parallel
func (h *APIHandler) HandleStartBatchAgentRuns(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ScenarioPaths []string        `json:"scenario_paths"`
		DryRun        bool            `json:"dry_run"`
		MaxActions    int             `json:"max_actions,omitempty"`
		Config        json.RawMessage `json:"config,omitempty"`
	}

	if err := decodeJSONBody(w, r, &req); err != nil {
		writeBodyError(w, err, fmt.Sprintf("Invalid request: %v", err))
		return
	}
	if req.Config != nil {
		writeError(w, http.StatusBadRequest, inlineAgentConfigRefused)
		return
	}

	if len(req.ScenarioPaths) == 0 {
		writeError(w, http.StatusBadRequest, "scenario_paths is required")
		return
	}

	agentConfig, err := h.agentService.GetConfig()
	if err != nil {
		writeAgentConfigFileError(w, r, "Failed to load config", err)
		return
	}
	if err := agentconfig.Validate(agentConfig); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid agent configuration: %v", err))
		return
	}

	// Use background context since agents run asynchronously after HTTP response
	runIDs, failed, err := h.agentService.StartBatchRuns(context.Background(), req.ScenarioPaths, agentConfig, req.DryRun, req.MaxActions)
	if err != nil {
		writeAgentError(w, r, "Failed to start agent runs", err)
		return
	}

	// "failed" lists the scenarios that did not start, so a partly started
	// batch is not reported as a complete one.
	writeJSON(w, map[string]interface{}{"run_ids": runIDs, "failed": failed})
}

// HandleStopAgentRun stops a running agent
func (h *APIHandler) HandleStopAgentRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")

	if err := h.agentService.StopRun(runID); err != nil {
		writeAgentError(w, r, "Failed to stop agent run", err)
		return
	}

	writeJSON(w, map[string]string{"status": "ok"})
}

// HandlePauseAgentRun pauses a running agent
func (h *APIHandler) HandlePauseAgentRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")

	if err := h.agentService.PauseRun(runID); err != nil {
		writeAgentError(w, r, "Failed to pause agent run", err)
		return
	}

	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleResumeAgentRun resumes a paused agent
func (h *APIHandler) HandleResumeAgentRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")

	if err := h.agentService.ResumeRun(runID); err != nil {
		writeAgentError(w, r, "Failed to resume agent run", err)
		return
	}

	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleGetAgentThinking gets the thinking log for a run: the newest entries
// of an active worker's live log, or a page of the stored trace. after and
// before page through the stored trace by sequence number; phase, kind and q
// narrow it. Each of them reads the stored trace, also of an active run.
func (h *APIHandler) HandleGetAgentThinking(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")

	query, paged, err := parseTraceQuery(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !paged {
		if entries, live := h.agentService.liveThinkingLog(runID, query.Limit); live {
			writeJSON(w, map[string]interface{}{
				"entries": entries,
				"count":   len(entries),
			})
			return
		}
	}

	page, err := h.agentService.GetThinkingLogPage(runID, query)
	if err != nil {
		writeAgentError(w, r, "Failed to load agent run thinking", err)
		return
	}
	answer := map[string]interface{}{
		"entries":     page.Entries,
		"count":       len(page.Entries),
		"total":       page.Total,
		"more_before": page.MoreBefore,
		"more_after":  page.MoreAfter,
	}
	if page.TrimmedEntries > 0 {
		answer["trimmed_entries"] = page.TrimmedEntries
	}
	writeJSON(w, answer)
}

// HandleGetAgentRunAnnotations returns the annotations attributed to one
// durable run in ID order. The optional type query parameter accepts tag,
// comment, or bookmark; limit defaults to 1000 and is capped by the storage
// layer. truncated reports that more records follow; after_id, the last ID
// returned, reads them.
func (h *APIHandler) HandleGetAgentRunAnnotations(w http.ResponseWriter, r *http.Request) {
	if h.annotations == nil {
		writeError(w, http.StatusServiceUnavailable, "Annotations store not available")
		return
	}

	runID := r.PathValue("run_id")
	if _, err := h.agentService.GetRunStatus(runID); err != nil {
		writeAgentError(w, r, "Failed to load agent run", err)
		return
	}

	limit := 1000
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = parsed
	}
	var afterID int64
	if value := r.URL.Query().Get("after_id"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "after_id must be a non-negative integer")
			return
		}
		afterID = parsed
	}
	annotationType := r.URL.Query().Get("type")
	if annotationType != "" && annotationType != "tag" && annotationType != "comment" && annotationType != "bookmark" {
		writeError(w, http.StatusBadRequest, "type must be tag, comment, or bookmark")
		return
	}
	filter := storage.AnnotationProvenanceFilter{
		RunID:          runID,
		AnnotationType: annotationType,
		AfterID:        afterID,
		Limit:          limit,
	}
	records, err := h.annotations.GetAnnotationProvenance(filter)
	if err != nil {
		writeInternalError(w, r, "Failed to load agent run annotations", err)
		return
	}
	truncated := false
	if len(records) > 0 {
		filter.AfterID, filter.Limit = records[len(records)-1].ID, 1
		more, err := h.annotations.GetAnnotationProvenance(filter)
		if err != nil {
			writeInternalError(w, r, "Failed to load agent run annotations", err)
			return
		}
		truncated = len(more) > 0
	}
	writeJSON(w, map[string]interface{}{
		"run_id":      runID,
		"annotations": records,
		"count":       len(records),
		"truncated":   truncated,
	})
}

// HandleRevertAgentRunAnnotations undoes the case annotations attributable to
// one terminal live run while retaining its trace and provenance for audit.
func (h *APIHandler) HandleRevertAgentRunAnnotations(w http.ResponseWriter, r *http.Request) {
	revertStatus, result, err := h.agentService.RevertRunAnnotations(r.PathValue("run_id"))
	if err != nil {
		writeAgentError(w, r, "Failed to undo agent run annotations", err)
		return
	}

	writeJSON(w, map[string]interface{}{
		"status": revertStatus,
		"result": result,
	})
}

// HandleGetAgentRunRevertPreview answers what undoing one run's changes would
// withdraw now, kind by kind as the undo reports it, and the Case lanes its
// events would leave. It changes nothing.
func (h *APIHandler) HandleGetAgentRunRevertPreview(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")
	result, err := h.agentService.PreviewRunRevert(runID)
	if err != nil {
		writeAgentError(w, r, "Failed to preview the undo of agent run changes", err)
		return
	}
	laneExits, err := h.revertLaneExits(runID)
	if err != nil {
		writeInternalError(w, r, "Failed to preview the undo of agent run changes", err)
		return
	}
	writeJSON(w, map[string]interface{}{
		"run_id":     runID,
		"result":     result,
		"lane_exits": laneExits,
	})
}

// revertLaneExits counts, by the Case lane they are in now, the events that
// would leave their lane once the assessments of runID are withdrawn: their
// lane is recomputed from the assessments that would then be effective.
func (h *APIHandler) revertLaneExits(runID string) (map[string]int, error) {
	runEvents, err := h.annotations.GetAgentRunEvents(runID)
	if err != nil {
		return nil, err
	}
	eventIDs := make([]string, 0, len(runEvents.Assessments))
	for _, assessment := range runEvents.Assessments {
		if !assessment.DryRun {
			eventIDs = append(eventIDs, assessment.EventID)
		}
	}
	exits := map[string]int{}
	if len(eventIDs) == 0 {
		return exits, nil
	}
	before, err := h.annotations.GetEffectiveAIAssessmentsBatch(eventIDs)
	if err != nil {
		return nil, err
	}
	after, err := h.annotations.GetEffectiveAIAssessmentsBatchWithoutRun(eventIDs, runID)
	if err != nil {
		return nil, err
	}
	dispositions, err := h.annotations.GetCaseDispositions()
	if err != nil {
		return nil, err
	}
	humanEventIDs, err := h.caseAnnotationEventIDs([]string{"comment", "tag", "bookmark"}, []string{storage.AnnotationCategoryHuman})
	if err != nil {
		return nil, err
	}
	human := stringSet(humanEventIDs)
	// A benign verdict clears only an event scored below the Warning band, so
	// the lanes before and after the undo need the events' scores, as the Case
	// view's do.
	scores, err := h.query.EventScoresContext(context.Background(), eventIDs)
	if err != nil {
		return nil, fmt.Errorf("load scores of the run's events: %w", err)
	}
	for _, eventID := range eventIDs {
		isHuman := hasStringSetValue(human, eventID)
		lane, _ := classifyCaseLane(dispositions[eventID], isHuman, before[eventID], scores[eventID])
		if afterLane, _ := classifyCaseLane(dispositions[eventID], isHuman, after[eventID], scores[eventID]); afterLane != lane {
			exits[lane]++
		}
	}
	return exits, nil
}

// HandleListAnnotationOnlyAgentRuns lists the runs that still have changes in
// the case but no run record: runs of thorlens-agents or another MCP client,
// and deleted runs. Their changes can be undone by run ID.
func (h *APIHandler) HandleListAnnotationOnlyAgentRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := h.agentService.AnnotationOnlyRuns()
	if err != nil {
		writeAgentError(w, r, "Failed to list agent runs found in annotations", err)
		return
	}
	writeJSON(w, map[string]interface{}{"runs": runs})
}

// HandleGetAgentProgress gets the current progress of a run
func (h *APIHandler) HandleGetAgentProgress(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")

	progress, err := h.agentService.GetRunProgress(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	writeJSON(w, progress)
}

// HandleDeleteAgentRun deletes an agent run and all associated data
func (h *APIHandler) HandleDeleteAgentRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")

	if err := h.agentService.DeleteRun(runID); err != nil {
		writeAgentError(w, r, "Failed to delete agent run", err)
		return
	}

	writeJSON(w, map[string]string{"status": "deleted"})
}

// HandleGetAgentRunSteps gets steps for a run: 404 for a run that does not
// exist, an empty list for a run without steps.
func (h *APIHandler) HandleGetAgentRunSteps(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")
	// The steps query finds nothing for an unknown run, so look the run up.
	if _, err := h.agentService.GetRunStatus(runID); err != nil {
		writeAgentError(w, r, "Failed to load agent run", err)
		return
	}

	steps, err := h.agentService.GetRunSteps(runID)
	if err != nil {
		writeAgentError(w, r, "Failed to load agent run steps", err)
		return
	}
	if steps == nil {
		steps = []status.AgentStep{}
	}

	writeJSON(w, steps)
}

// HandleGetAgentRunStats gets statistics for a run
func (h *APIHandler) HandleGetAgentRunStats(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("run_id")

	stats, err := h.agentService.GetRunStats(runID)
	if err != nil {
		writeAgentError(w, r, "Failed to load agent run statistics", err)
		return
	}

	writeJSON(w, stats)
}

// agentConfigResponse is the body of GET /api/agents/config: the configuration
// with blank API keys, has_key per provider and, when the stored file exists
// but does not load, the file and the reason. The settings are then the
// fallback, and saving them replaces that file. Saves reject load_error: it is
// not a setting.
type agentConfigResponse struct {
	agentconfig.Config
	LoadError string `json:"load_error,omitempty"`
}

// agentConfigSaveResponse is the body of POST /api/agents/config.
// cleared_api_keys names the providers whose stored key the save removed
// because their base URL now reaches another scheme, host or port.
type agentConfigSaveResponse struct {
	Status         string   `json:"status"`
	ClearedAPIKeys []string `json:"cleared_api_keys,omitempty"`
}

// HandleGetAgentConfig gets agent configuration
func (h *APIHandler) HandleGetAgentConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.agentService.GetConfigRaw()
	if err != nil {
		writeInternalError(w, r, "Failed to load agent configuration", err)
		return
	}

	redacted := agentConfigResponse{Config: *cfg}
	for _, provider := range redacted.Providers.Named() {
		hasKey := provider.Settings.APIKey != ""
		provider.Settings.HasKey = &hasKey
		provider.Settings.APIKey = ""
	}
	configPath := h.agentService.ConfigPath()
	if loadErr := storedConfigLoadError(configPath); loadErr != nil {
		redacted.LoadError = fmt.Sprintf("%s: %v", configPath, loadErr)
	}
	writeJSON(w, &redacted)
}

// HandleSaveAgentConfig saves agent configuration
func (h *APIHandler) HandleSaveAgentConfig(w http.ResponseWriter, r *http.Request) {
	var cfg agentconfig.Config
	if err := decodeJSONBody(w, r, &cfg); err != nil {
		writeBodyError(w, err, fmt.Sprintf("Invalid request: %v", err))
		return
	}
	agentconfig.ApplyDefaults(&cfg)
	if err := agentconfig.Validate(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid agent configuration: %v", err))
		return
	}
	existing, err := h.agentService.GetConfigRaw()
	if err != nil {
		writeInternalError(w, r, "Failed to load existing configuration", err)
		return
	}
	cleared, err := applyStoredAPIKeys(&cfg, existing)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid agent configuration: %v", err))
		return
	}

	if err := h.agentService.SaveConfig(&cfg); err != nil {
		writeAgentConfigFileError(w, r, "Failed to save agent configuration", err)
		return
	}

	writeJSON(w, agentConfigSaveResponse{Status: "ok", ClearedAPIKeys: cleared})
}

// applyStoredAPIKeys completes a save against the stored configuration and
// returns the providers whose stored key it cleared. A base URL that the save
// sets or changes must pass ValidateBaseURL; an unchanged one is the
// operator's and stays. A key in the save is stored without the blanks around
// it. A blank key keeps the stored one, unless the save sends has_key false,
// which removes it, or moves the provider to another scheme, host or port: the
// stored key is then cleared rather than sent to the new endpoint.
func applyStoredAPIKeys(cfg, existing *agentconfig.Config) ([]string, error) {
	var cleared []string
	stored := existing.Providers.Named()
	for i, provider := range cfg.Providers.Named() {
		settings, previous := provider.Settings, stored[i].Settings
		removeKey := settings.HasKey != nil && !*settings.HasKey
		settings.HasKey = nil
		if settings.BaseURL != previous.BaseURL {
			if err := agentconfig.ValidateBaseURL(settings.BaseURL); err != nil {
				return nil, fmt.Errorf("providers.%s.base_url %w", provider.Name, err)
			}
		}
		if key := strings.TrimSpace(settings.APIKey); key != "" {
			if err := agentconfig.ValidateAPIKey(key); err != nil {
				return nil, fmt.Errorf("providers.%s.api_key %w", provider.Name, err)
			}
			settings.APIKey = key
			continue
		}
		settings.APIKey = ""
		switch {
		case removeKey || previous.APIKey == "":
		case agentconfig.SameEndpoint(provider.Name, previous.BaseURL, settings.BaseURL):
			settings.APIKey = previous.APIKey
		default:
			cleared = append(cleared, provider.Name)
		}
	}
	return cleared, nil
}

// HandleListScenarios lists available scenarios
func (h *APIHandler) HandleListScenarios(w http.ResponseWriter, r *http.Request) {
	log.Debug().Msg("HandleListScenarios called")

	result, err := h.agentService.ListScenarios()
	if err != nil {
		writeInternalError(w, r, "Failed to list scenarios", err)
		return
	}

	// Include scenario directory info and validation errors in response
	// max_active_runs is the most scenarios a batch may name: Start Agent
	// offers no more.
	response := map[string]interface{}{
		"scenarios":       result.Scenarios,
		"directory":       result.Directory,
		"count":           len(result.Scenarios),
		"errors":          result.Errors,
		"max_active_runs": h.agentService.MaxActiveRuns(),
	}

	log.Debug().
		Int("scenarios", len(result.Scenarios)).
		Int("errors", len(result.Errors)).
		Str("directory", result.Directory).
		Msg("Returning scenarios response")

	writeJSON(w, response)
}

// HandleGetScenario returns the editable YAML source of one scenario.
func (h *APIHandler) HandleGetScenario(w http.ResponseWriter, r *http.Request) {
	scenarioPath := r.URL.Query().Get("path")
	if scenarioPath == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	document, err := h.agentService.ReadScenario(scenarioPath)
	if err != nil {
		writeAgentError(w, r, "Failed to read scenario", err)
		return
	}
	writeJSON(w, document)
}

// HandleSaveScenario validates and saves the YAML source of one scenario.
func (h *APIHandler) HandleSaveScenario(w http.ResponseWriter, r *http.Request) {
	scenarioPath := r.URL.Query().Get("path")
	if scenarioPath == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	// base_hash is the hash of the content the editor loaded; without it the
	// save does not check whether the file changed since.
	var request struct {
		Content  string `json:"content"`
		BaseHash string `json:"base_hash,omitempty"`
	}
	if err := decodeJSONBody(w, r, &request); err != nil {
		writeBodyError(w, err, fmt.Sprintf("Invalid request: %v", err))
		return
	}
	saved, err := h.agentService.SaveScenario(scenarioPath, request.Content, request.BaseHash)
	if err != nil {
		writeAgentError(w, r, "Failed to save scenario", err)
		return
	}
	parsed := saved.Scenario
	response := map[string]interface{}{
		"status":      "ok",
		"id":          parsed.ID,
		"name":        parsed.Name,
		"description": parsed.Description,
		"version":     parsed.Version,
		"hash":        saved.Hash,
	}
	if saved.Backup != nil {
		response["backup"] = saved.Backup
	}
	writeJSON(w, response)
}
