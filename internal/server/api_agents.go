package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

// Agent API handlers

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
	case errors.Is(err, errAgentUnavailable):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// HandleListAgentRuns lists agent runs
func (h *APIHandler) HandleListAgentRuns(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	statusFilter := r.URL.Query().Get("status")
	limit := 500 // Increased default to show more historical runs
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	runs, err := h.agentService.ListRuns(statusFilter, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, runs)
}

// HandleGetAgentRun gets a single agent run
func (h *APIHandler) HandleGetAgentRun(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	run, err := h.agentService.GetRunStatus(runID)
	if err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	// Enrich with steps and stats
	steps, _ := h.agentService.GetRunSteps(runID)
	stats, _ := h.agentService.GetRunStats(runID)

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

// HandleStartAgentRun starts a new agent run
func (h *APIHandler) HandleStartAgentRun(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	var req struct {
		ScenarioPath string              `json:"scenario_path"`
		DryRun       bool                `json:"dry_run"`
		MaxActions   int                 `json:"max_actions,omitempty"`
		Config       *agentconfig.Config `json:"config,omitempty"`
	}

	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid request: %v", err))
		return
	}

	if req.ScenarioPath == "" {
		writeError(w, http.StatusBadRequest, "scenario_path is required")
		return
	}

	// Load config if not provided
	agentConfig := req.Config
	if agentConfig == nil {
		var err error
		agentConfig, err = h.agentService.GetConfig()
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to load config: %v", err))
			return
		}
	} else {
		agentconfig.ApplyDefaults(agentConfig)
	}
	if err := agentconfig.Validate(agentConfig); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid agent configuration: %v", err))
		return
	}

	// Use background context since the agent runs asynchronously after HTTP response
	runID, err := h.agentService.StartRun(context.Background(), req.ScenarioPath, agentConfig, req.DryRun, req.MaxActions)
	if err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	writeJSON(w, map[string]string{"run_id": runID})
}

// HandleStartAllScenarios starts a single agent that processes all scenarios sequentially
func (h *APIHandler) HandleStartAllScenarios(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	writeError(w, http.StatusNotImplemented, "All-scenarios mode is not implemented; use batch runs")
}

// HandleStartBatchAgentRuns starts multiple agent runs in parallel
func (h *APIHandler) HandleStartBatchAgentRuns(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	var req struct {
		ScenarioPaths []string            `json:"scenario_paths"`
		DryRun        bool                `json:"dry_run"`
		MaxActions    int                 `json:"max_actions,omitempty"`
		Config        *agentconfig.Config `json:"config,omitempty"`
	}

	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid request: %v", err))
		return
	}

	if len(req.ScenarioPaths) == 0 {
		writeError(w, http.StatusBadRequest, "scenario_paths is required")
		return
	}

	// Load config if not provided
	agentConfig := req.Config
	if agentConfig == nil {
		var err error
		agentConfig, err = h.agentService.GetConfig()
		if err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("Failed to load config: %v", err))
			return
		}
	} else {
		agentconfig.ApplyDefaults(agentConfig)
	}
	if err := agentconfig.Validate(agentConfig); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid agent configuration: %v", err))
		return
	}

	// Use background context since agents run asynchronously after HTTP response
	runIDs, failed, err := h.agentService.StartBatchRuns(context.Background(), req.ScenarioPaths, agentConfig, req.DryRun, req.MaxActions)
	if err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	// "failed" lists the scenarios that did not start, so a partly started
	// batch is not reported as a complete one.
	writeJSON(w, map[string]interface{}{"run_ids": runIDs, "failed": failed})
}

// HandleStopAgentRun stops a running agent
func (h *APIHandler) HandleStopAgentRun(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	if err := h.agentService.StopRun(runID); err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	writeJSON(w, map[string]string{"status": "ok"})
}

// HandlePauseAgentRun pauses a running agent
func (h *APIHandler) HandlePauseAgentRun(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	if err := h.agentService.PauseRun(runID); err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleResumeAgentRun resumes a paused agent
func (h *APIHandler) HandleResumeAgentRun(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	if err := h.agentService.ResumeRun(runID); err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleGetAgentThinking gets the thinking log for a run
func (h *APIHandler) HandleGetAgentThinking(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	limit := 50
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}

	entries, err := h.agentService.GetThinkingLog(runID, limit)
	if err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	writeJSON(w, map[string]interface{}{
		"entries": entries,
		"count":   len(entries),
	})
}

// HandleGetAgentRunAnnotations returns the annotations attributed to one
// durable run. The optional type query parameter accepts tag, comment, or
// bookmark; limit defaults to 1000 and is capped by the storage layer.
func (h *APIHandler) HandleGetAgentRunAnnotations(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}
	if h.annotations == nil {
		writeError(w, http.StatusServiceUnavailable, "Annotations store not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}
	if _, err := h.agentService.GetRunStatus(runID); err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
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
	annotationType := r.URL.Query().Get("type")
	if annotationType != "" && annotationType != "tag" && annotationType != "comment" && annotationType != "bookmark" {
		writeError(w, http.StatusBadRequest, "type must be tag, comment, or bookmark")
		return
	}
	records, err := h.annotations.GetAnnotationProvenance(storage.AnnotationProvenanceFilter{
		RunID:          runID,
		AnnotationType: annotationType,
		Limit:          limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]interface{}{
		"run_id":      runID,
		"annotations": records,
		"count":       len(records),
	})
}

// HandleRevertAgentRunAnnotations undoes the case annotations attributable to
// one terminal live run while retaining its trace and provenance for audit.
func (h *APIHandler) HandleRevertAgentRunAnnotations(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}
	if h.annotations == nil {
		writeError(w, http.StatusServiceUnavailable, "Annotations store not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}
	run, err := h.agentService.GetRunStatus(runID)
	if err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}
	if run.Status == "pending" || run.Status == "running" {
		writeError(w, http.StatusConflict, "stop the agent run before undoing its annotations")
		return
	}
	if run.DryRun {
		writeError(w, http.StatusBadRequest, "dry runs do not change case annotations")
		return
	}
	if run.AnnotationRevertStatus != "" {
		writeError(w, http.StatusConflict, "annotations for this run have already been undone")
		return
	}

	result, err := h.annotations.RevertAgentAnnotations(runID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	observedAnnotations := result.TagsRemoved + result.TagsPreserved + result.CommentsRemoved +
		result.BookmarksRemoved + result.BookmarksRestored + result.BookmarksPreserved + result.Skipped
	if observedAnnotations == 0 && run.Stats != nil {
		legacyActions := run.Stats.TagsApplied + run.Stats.CommentsAdded + run.Stats.BookmarksSet
		if legacyActions > 0 {
			result.Skipped = legacyActions
		}
	}
	revertStatus := "completed"
	if result.Skipped > 0 {
		revertStatus = "partial"
	}
	if err := h.agentService.MarkRunAnnotationsReverted(runID, revertStatus); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, map[string]interface{}{
		"status": revertStatus,
		"result": result,
	})
}

// HandleGetAgentProgress gets the current progress of a run
func (h *APIHandler) HandleGetAgentProgress(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	progress, err := h.agentService.GetRunProgress(runID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	writeJSON(w, progress)
}

// HandleDeleteAgentRun deletes an agent run and all associated data
func (h *APIHandler) HandleDeleteAgentRun(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	if err := h.agentService.DeleteRun(runID); err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	writeJSON(w, map[string]string{"status": "deleted"})
}

// HandleGetAgentRunSteps gets steps for a run
func (h *APIHandler) HandleGetAgentRunSteps(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	steps, err := h.agentService.GetRunSteps(runID)
	if err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	writeJSON(w, steps)
}

// HandleGetAgentRunStats gets statistics for a run
func (h *APIHandler) HandleGetAgentRunStats(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	runID := r.PathValue("run_id")
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run_id is required")
		return
	}

	stats, err := h.agentService.GetRunStats(runID)
	if err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}

	writeJSON(w, stats)
}

// HandleGetAgentConfig gets agent configuration
func (h *APIHandler) HandleGetAgentConfig(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	cfg, err := h.agentService.GetConfigRaw()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	redacted := *cfg
	redacted.Providers.OpenAI.APIKey = ""
	redacted.Providers.Anthropic.APIKey = ""
	redacted.Providers.OpenRouter.APIKey = ""
	redacted.Providers.Gemini.APIKey = ""
	redacted.Providers.Ollama.APIKey = ""
	writeJSON(w, &redacted)
}

// HandleSaveAgentConfig saves agent configuration
func (h *APIHandler) HandleSaveAgentConfig(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	var cfg agentconfig.Config
	if err := decodeJSONBody(w, r, &cfg); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid request: %v", err))
		return
	}
	agentconfig.ApplyDefaults(&cfg)
	if err := agentconfig.Validate(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid agent configuration: %v", err))
		return
	}
	existing, err := h.agentService.GetConfigRaw()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to load existing configuration")
		return
	}
	if cfg.Providers.OpenAI.APIKey == "" {
		cfg.Providers.OpenAI.APIKey = existing.Providers.OpenAI.APIKey
	}
	if cfg.Providers.Anthropic.APIKey == "" {
		cfg.Providers.Anthropic.APIKey = existing.Providers.Anthropic.APIKey
	}
	if cfg.Providers.OpenRouter.APIKey == "" {
		cfg.Providers.OpenRouter.APIKey = existing.Providers.OpenRouter.APIKey
	}
	if cfg.Providers.Gemini.APIKey == "" {
		cfg.Providers.Gemini.APIKey = existing.Providers.Gemini.APIKey
	}
	if cfg.Providers.Ollama.APIKey == "" {
		cfg.Providers.Ollama.APIKey = existing.Providers.Ollama.APIKey
	}

	if err := h.agentService.SaveConfig(&cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, map[string]string{"status": "ok"})
}

// HandleListScenarios lists available scenarios
func (h *APIHandler) HandleListScenarios(w http.ResponseWriter, r *http.Request) {
	log.Debug().Msg("HandleListScenarios called")

	if h.agentService == nil {
		log.Error().Msg("Agent service not available")
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}

	result, err := h.agentService.ListScenarios()
	if err != nil {
		log.Error().Err(err).Msg("ListScenarios failed")
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Include scenario directory info and validation errors in response
	response := map[string]interface{}{
		"scenarios": result.Scenarios,
		"directory": result.Directory,
		"count":     len(result.Scenarios),
		"errors":    result.Errors,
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
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}
	scenarioPath := r.URL.Query().Get("path")
	if scenarioPath == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	document, err := h.agentService.ReadScenario(scenarioPath)
	if err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}
	writeJSON(w, document)
}

// HandleSaveScenario validates and saves the YAML source of one scenario.
func (h *APIHandler) HandleSaveScenario(w http.ResponseWriter, r *http.Request) {
	if h.agentService == nil {
		writeError(w, http.StatusServiceUnavailable, "Agent service not available")
		return
	}
	scenarioPath := r.URL.Query().Get("path")
	if scenarioPath == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	var request struct {
		Content string `json:"content"`
	}
	if err := decodeJSONBody(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid request: %v", err))
		return
	}
	parsed, err := h.agentService.SaveScenario(scenarioPath, request.Content)
	if err != nil {
		writeError(w, agentErrorStatus(err), err.Error())
		return
	}
	writeJSON(w, map[string]interface{}{
		"status":      "ok",
		"id":          parsed.ID,
		"name":        parsed.Name,
		"description": parsed.Description,
		"version":     parsed.Version,
	})
}
