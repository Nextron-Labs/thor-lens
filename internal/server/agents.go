package server

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	agentruntime "github.com/NextronSystems/thor-lens/internal/agents/runtime"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/agents/status"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
	"gopkg.in/yaml.v3"
)

// AgentService manages agent execution within the server
type AgentService struct {
	statusStore  *status.StatusStore
	caseDir      string
	scenarioDir  string
	mcpServerURL string
	mcpAuthToken string
	// configPath is the agent configuration file; empty is getConfigPath().
	// SetConfigPath sets it before the service is used.
	configPath  string
	annotations *storage.AnnotationsStore
	// runs are the runs that may attribute annotations; MCP checks them.
	runs     *agentRunRegistry
	workers  map[string]*AgentWorker
	workerWG sync.WaitGroup
	closing  bool // set by BeginClose and Close: no run starts any more
	closed   bool // set by Close
	mu       sync.RWMutex

	// maxActiveRuns caps the active runs (see agent_admission.go), and
	// admittedRuns counts the starts in progress that hold a place.
	maxActiveRuns int
	admittedRuns  int
}

// HasActiveRuns reports whether an agent worker can still read or annotate the
// current case. Evidence-set mutations use this to avoid changing a case below
// an in-flight analysis.
func (s *AgentService) HasActiveRuns() bool {
	return s.ActiveRunCount() > 0
}

// ActiveRunCount reports the number of in-process workers that can still use
// the case. It is exposed in the service MCP status for operator visibility.
func (s *AgentService) ActiveRunCount() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.workers)
}

// ReferencedEventIDs returns evidence retained by the case's AI investigation
// history, independently of whether a worker is currently active.
func (s *AgentService) ReferencedEventIDs() ([]string, error) {
	if s == nil || s.statusStore == nil {
		return nil, nil
	}
	return s.statusStore.ReferencedEventIDs()
}

const (
	restartInterruptionMessage  = "Interrupted by service restart"
	shutdownInterruptionMessage = "Interrupted because the case was closed"
	orphanedWorkerMessage       = "Stopped after worker was no longer available"
)

// Kinds of AgentService errors. The API answers each with its own status (see
// agentErrorStatus); an error without a kind is a server-side failure.
var (
	errAgentInvalidRequest = errors.New("invalid agent request")      // 400
	errAgentNotFound       = errors.New("agent resource not found")   // 404
	errAgentConflict       = errors.New("agent run state conflict")   // 409
	errAgentUnavailable    = errors.New("agent runs are unavailable") // 503
)

// agentError gives err one of the kinds above. Its message stays err's.
type agentError struct {
	kind error
	err  error
}

func (e *agentError) Error() string        { return e.err.Error() }
func (e *agentError) Unwrap() error        { return e.err }
func (e *agentError) Is(target error) bool { return target == e.kind }

// agentErrorf formats an error of the given kind; a nil kind leaves it without one.
func agentErrorf(kind error, format string, args ...interface{}) error {
	err := fmt.Errorf(format, args...)
	if kind == nil {
		return err
	}
	return &agentError{kind: kind, err: err}
}

// agentErrorKind returns the kind of err, or nil when it has none.
func agentErrorKind(err error) error {
	var typed *agentError
	if errors.As(err, &typed) {
		return typed.kind
	}
	return nil
}

// fileErrorKind classifies an error from reading or writing a scenario file:
// a missing file is not found, anything else is a server-side failure.
func fileErrorKind(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return errAgentNotFound
	}
	return nil
}

// NewAgentService creates a new agent service
func NewAgentService(caseDir, scenarioDir string) (*AgentService, error) {
	statusStore, err := status.NewStatusStore(caseDir)
	if err != nil {
		return nil, fmt.Errorf("failed to create status store: %w", err)
	}
	interrupted, err := statusStore.CancelAllActiveRuns(restartInterruptionMessage)
	if err != nil {
		_ = statusStore.Close()
		return nil, fmt.Errorf("failed to reconcile interrupted agent runs: %w", err)
	}
	if interrupted > 0 {
		log.Warn().Int64("runs", interrupted).Msg("Reconciled agent runs interrupted by the previous service process")
	}

	// Scenarios are not case-specific. A service passes the directory that
	// ResolveRuntimePaths resolved; other callers get ./scenarios.
	if scenarioDir == "" {
		scenarioDir = "scenarios"
	}
	absoluteScenarioDir, err := filepath.Abs(scenarioDir)
	if err != nil {
		_ = statusStore.Close()
		return nil, fmt.Errorf("failed to resolve scenario directory: %w", err)
	}
	scenarioDir = absoluteScenarioDir

	return &AgentService{
		statusStore: statusStore,
		caseDir:     caseDir,
		scenarioDir: scenarioDir,
		runs:        newAgentRunRegistry(),
		workers:     make(map[string]*AgentWorker),
	}, nil
}

// BeginClose stops every active run and records it as interrupted by the
// closed service case, without waiting for its worker; no run starts
// afterwards. Closing the service case calls it first: once MCP refuses a
// run's tool calls, every failed call would still cost the run a model call.
func (s *AgentService) BeginClose() {
	s.mu.Lock()
	s.closing = true
	workers := make(map[string]*AgentWorker, len(s.workers))
	for runID, worker := range s.workers {
		workers[runID] = worker
	}
	s.mu.Unlock()

	for runID, worker := range workers {
		s.interruptRun(runID, worker)
	}
}

// interruptRun stops a run because the service case closes and records it as
// interrupted. It cancels the worker's run context as well as its engine stop
// signal; LLM and MCP calls observe the context.
func (s *AgentService) interruptRun(runID string, worker *AgentWorker) {
	worker.StopWithReason(shutdownInterruptionMessage)
	if _, err := s.statusStore.CancelActiveRun(runID, shutdownInterruptionMessage); err != nil {
		log.Warn().Err(err).Str("run_id", runID).Msg("Failed to persist interrupted agent run during shutdown")
	}
}

// Close stops the active runs as BeginClose does, waits for their workers and
// closes the status store.
func (s *AgentService) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()

	// A run that BeginClose has stopped stays as it is. Waiting keeps the case
	// stores alive until each worker goroutine has actually returned.
	s.BeginClose()
	s.workerWG.Wait()

	return s.statusStore.Close()
}

// startAdmittedRun starts a new agent execution (single scenario) that holds
// a place among the active runs (see StartRun).
func (s *AgentService) startAdmittedRun(ctx context.Context, scenarioPath string, agentConfig *config.Config, dryRun bool, maxActions int, seed *eventSeedRequest) (string, error) {
	// Workers reach the case only through MCP; a server started with MCP
	// disabled has no URL to give them.
	s.mu.RLock()
	mcpServerURL := s.mcpServerURL
	mcpAuthToken := s.mcpAuthToken
	annotations := s.annotations
	s.mu.RUnlock()
	if mcpServerURL == "" {
		return "", agentErrorf(errAgentUnavailable, "agent runs need MCP, which is disabled on this server (--mcp-port 0)")
	}
	if agentConfig == nil {
		return "", agentErrorf(errAgentInvalidRequest, "agent configuration is required")
	}
	normalizedConfig := *agentConfig
	config.ApplyDefaults(&normalizedConfig)
	if err := config.Validate(&normalizedConfig); err != nil {
		return "", agentErrorf(errAgentInvalidRequest, "invalid agent configuration: %w", err)
	}
	agentConfig = &normalizedConfig
	if err := checkRunProvider(agentConfig); err != nil {
		return "", err
	}

	resolvedPath, err := s.resolveScenarioPath(scenarioPath)
	if err != nil {
		return "", err
	}
	scenarioPath = resolvedPath

	// Load scenario. A file that cannot be read is the server's problem;
	// content that does not parse is the scenario's.
	sc, err := scenario.LoadScenario(scenarioPath)
	if err != nil {
		kind := errAgentInvalidRequest
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			kind = fileErrorKind(err)
		}
		return "", agentErrorf(kind, "failed to load scenario: %w", err)
	}

	// Validate scenario
	if err := sc.Validate(); err != nil {
		return "", agentErrorf(errAgentInvalidRequest, "scenario validation failed: %w", err)
	}
	if sc.Mission == "" {
		return "", agentErrorf(errAgentInvalidRequest, "step-based scenarios are not implemented; use a mission-based scenario")
	}
	// A scenario that starts from an event gets its candidates from that
	// event, and no other run can start it.
	if seed != nil {
		seeded, err := sc.WithEventSeed(seed.seed, seed.dimensions)
		if err != nil {
			return "", agentErrorf(errAgentInvalidRequest, "%w", err)
		}
		sc = seeded
	} else if sc.EventInvestigation != nil {
		return "", agentErrorf(errAgentInvalidRequest,
			"scenario %q starts from an event: use Investigate in the details of an event", sc.ID)
	}
	if err := agentruntime.ValidateLimits(sc, maxActions, "max_actions"); err != nil {
		return "", agentErrorf(errAgentInvalidRequest, "%w", err)
	}

	// Generate run ID
	runID := generateRunID()

	// Create and start worker
	worker := NewAgentWorker(runID, sc, scenarioPath, agentConfig, s.statusStore, dryRun, maxActions)
	worker.SetMCPServerURL(mcpServerURL)
	worker.SetMCPAuthToken(mcpAuthToken)
	worker.SetAssessmentStore(annotations)
	// The run may attribute annotations while its worker runs; runWorker
	// ends the registration.
	runToken, err := s.runs.register(runID, sc.ID, false)
	if err != nil {
		return "", err
	}
	worker.runToken = runToken
	runCtx, cancelRun := context.WithCancel(ctx)
	worker.SetRunCancel(cancelRun)

	// From here on Close waits for this start as for a worker, so the status
	// store stays open while the run record is written. The record is written
	// without s.mu, which every reader of the service takes.
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		cancelRun()
		s.runs.unregister(runID)
		return "", agentErrorf(errAgentUnavailable, "agent service is closing")
	}
	s.workerWG.Add(1)
	s.mu.Unlock()

	// Create the run record with the exact effective budget the worker will use.
	if err := s.statusStore.CreateRunWithLimits(runID, sc.ID, sc.Name, scenarioPath, dryRun, worker.limits); err != nil {
		s.workerWG.Done()
		cancelRun()
		s.runs.unregister(runID)
		return "", fmt.Errorf("failed to create run record: %w", err)
	}
	s.mu.Lock()
	s.workers[runID] = worker
	closing := s.closing
	s.mu.Unlock()
	if closing {
		// The service began to close while the record was written, so
		// BeginClose did not see this run.
		s.interruptRun(runID, worker)
	}

	// Start execution in goroutine
	go s.runWorker(runCtx, cancelRun, worker, worker.Run)

	return runID, nil
}

// runWorker is the body of a worker goroutine. Whatever happens in run, the
// worker is deregistered and its waiters are released afterwards.
func (s *AgentService) runWorker(ctx context.Context, cancelRun context.CancelFunc, worker *AgentWorker, run func(context.Context)) {
	defer s.workerWG.Done()
	defer worker.markDone()
	defer func() {
		s.mu.Lock()
		delete(s.workers, worker.runID)
		s.mu.Unlock()
	}()
	defer s.runs.unregister(worker.runID)
	defer cancelRun()
	worker.runGuarded(ctx, run)
}

func (s *AgentService) resolveScenarioPath(scenarioPath string) (string, error) {
	if strings.TrimSpace(scenarioPath) == "" {
		return "", agentErrorf(errAgentInvalidRequest, "scenario path is required")
	}
	root, err := filepath.Abs(s.scenarioDir)
	if err != nil {
		return "", fmt.Errorf("resolve scenario directory: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve scenario directory: %w", err)
	}
	candidate := scenarioPath
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	candidate, err = filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve scenario path: %w", err)
	}
	candidate, err = filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", agentErrorf(fileErrorKind(err), "resolve scenario path: %w", err)
	}
	relative, err := filepath.Rel(root, candidate)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", agentErrorf(errAgentInvalidRequest, "scenario path must be inside %s", root)
	}
	extension := strings.ToLower(filepath.Ext(candidate))
	if extension != ".yaml" && extension != ".yml" {
		return "", agentErrorf(errAgentInvalidRequest, "scenario file must have a .yaml or .yml extension")
	}
	return candidate, nil
}

// scenarioClientPath converts a resolved scenario path into the stable,
// slash-separated relative path used by API clients.
func (s *AgentService) scenarioClientPath(resolvedPath string) (string, error) {
	root, err := filepath.Abs(s.scenarioDir)
	if err != nil {
		return "", fmt.Errorf("resolve scenario directory: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve scenario directory: %w", err)
	}
	relative, err := filepath.Rel(root, resolvedPath)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("scenario path must be inside %s", root)
	}
	return filepath.ToSlash(relative), nil
}

// SetMCPServerURL sets the MCP server URL for workers
func (s *AgentService) SetMCPServerURL(url string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcpServerURL = url
}

// SetMCPAuthToken sets the access token the workers send to the MCP server;
// empty for a service without one.
func (s *AgentService) SetMCPAuthToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mcpAuthToken = token
}

// SetAssessmentStore provides the trusted in-process sink used by workers to
// persist structured verdicts. It is deliberately not exposed through MCP.
func (s *AgentService) SetAssessmentStore(annotations *storage.AnnotationsStore) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.annotations = annotations
}

// PauseRun pauses a running agent
func (s *AgentService) PauseRun(runID string) error {
	s.mu.RLock()
	worker, exists := s.workers[runID]
	s.mu.RUnlock()

	if !exists {
		return agentErrorf(errAgentNotFound, "run not found: %s", runID)
	}

	if eng := worker.getEngine(); eng != nil {
		if err := eng.Pause(); err != nil {
			return &agentError{kind: errAgentConflict, err: err}
		}
		return nil
	}

	return agentErrorf(errAgentConflict, "engine not available for run: %s", runID)
}

// ResumeRun resumes a paused agent
func (s *AgentService) ResumeRun(runID string) error {
	s.mu.RLock()
	worker, exists := s.workers[runID]
	s.mu.RUnlock()

	if !exists {
		return agentErrorf(errAgentNotFound, "run not found: %s", runID)
	}

	if eng := worker.getEngine(); eng != nil {
		if err := eng.Resume(); err != nil {
			return &agentError{kind: errAgentConflict, err: err}
		}
		return nil
	}

	return agentErrorf(errAgentConflict, "engine not available for run: %s", runID)
}

// ThinkingLogEntry is one entry of a run's thinking log as the API sends it,
// from the live engine or from the stored trace. Only stored entries have a
// Sequence. The fields are in alphabetical order, the order the API has always
// sent them in.
type ThinkingLogEntry struct {
	Decision    string         `json:"decision"`
	Details     string         `json:"details"`
	EventID     string         `json:"event_id"`
	Kind        string         `json:"kind"`
	Metadata    map[string]any `json:"metadata"`
	Phase       string         `json:"phase"`
	Query       string         `json:"query"`
	ResultCount *int           `json:"result_count,omitempty"`
	Sequence    *int64         `json:"sequence,omitempty"`
	Summary     string         `json:"summary"`
	Timestamp   time.Time      `json:"timestamp"`
	TodoID      string         `json:"todo_id"`
	ToolName    string         `json:"tool_name"`
}

// GetThinkingLog returns the thinking log for a run
func (s *AgentService) GetThinkingLog(runID string, limit int) ([]ThinkingLogEntry, error) {
	if entries, live := s.liveThinkingLog(runID, limit); live {
		return entries, nil
	}

	// Completed workers are removed from memory. Fall back to the durable
	// operational trace so the existing endpoint remains useful after exit.
	page, err := s.GetThinkingLogPage(runID, status.InvestigationTraceQuery{Limit: limit})
	if err != nil {
		return nil, err
	}
	return page.Entries, nil
}

// liveThinkingLog returns the newest limit entries of the thinking log of a
// run whose worker is active, and false for any other run.
func (s *AgentService) liveThinkingLog(runID string, limit int) ([]ThinkingLogEntry, bool) {
	s.mu.RLock()
	worker, exists := s.workers[runID]
	s.mu.RUnlock()
	if !exists {
		return nil, false
	}
	eng := worker.getEngine()
	if eng == nil {
		return nil, false
	}
	entries := eng.GetThinkingLog().GetRecent(limit)
	result := make([]ThinkingLogEntry, 0, len(entries))
	for _, e := range entries {
		result = append(result, ThinkingLogEntry{
			Decision: e.Decision, Details: e.Details, EventID: e.EventID, Kind: e.Kind,
			Metadata: e.Metadata, Phase: string(e.Phase), Query: e.Query, ResultCount: e.ResultCount,
			Summary: e.Summary, Timestamp: e.Timestamp, TodoID: e.TodoID, ToolName: e.ToolName,
		})
	}
	return result, true
}

// GetRunProgress returns the current progress of a run
func (s *AgentService) GetRunProgress(runID string) (map[string]interface{}, error) {
	s.mu.RLock()
	worker, exists := s.workers[runID]
	s.mu.RUnlock()

	if !exists {
		return nil, fmt.Errorf("run not found or completed: %s", runID)
	}

	eng := worker.getEngine()
	if eng == nil {
		return map[string]interface{}{
			"status": "no_engine",
		}, nil
	}

	progress := eng.GetProgress()
	state := eng.GetControlState()

	return map[string]interface{}{
		"control_state":    state,
		"total_discovered": progress.TotalDiscovered,
		"processed":        progress.Processed,
		"pending":          progress.Pending,
		"skipped":          progress.Skipped,
		"failed":           progress.Failed,
		"current_todo":     progress.CurrentTodo,
	}, nil
}

// BatchRunFailure names a scenario of a batch request that did not start.
type BatchRunFailure struct {
	ScenarioPath string `json:"scenario_path"`
	Error        string `json:"error"`
}

// StartBatchRuns starts multiple agent executions in parallel, one for each
// scenario file however often the request names it. The cap of active runs
// admits the batch whole or refuses it whole. It returns the IDs of the runs
// that started and the scenarios that did not; the error is set only when no
// run started.
func (s *AgentService) StartBatchRuns(ctx context.Context, scenarioPaths []string, agentConfig *config.Config, dryRun bool, maxActions int) ([]string, []BatchRunFailure, error) {
	scenarioPaths, err := s.batchScenarioPaths(scenarioPaths)
	if err != nil {
		return nil, nil, err
	}
	admission, err := s.admitBatch(len(scenarioPaths))
	if err != nil {
		return nil, nil, err
	}
	defer admission.releaseAll()

	var runIDs []string
	var startErrors []error
	failed := []BatchRunFailure{}

	for _, scenarioPath := range scenarioPaths {
		runID, err := s.startAdmittedRun(ctx, scenarioPath, agentConfig, dryRun, maxActions, nil)
		admission.releaseOne()
		if err != nil {
			startErrors = append(startErrors, fmt.Errorf("%s: %w", scenarioPath, err))
			failed = append(failed, BatchRunFailure{ScenarioPath: scenarioPath, Error: err.Error()})
			continue
		}
		runIDs = append(runIDs, runID)
	}

	if len(startErrors) > 0 && len(runIDs) == 0 {
		return nil, failed, agentErrorf(batchErrorKind(startErrors), "failed to start any runs: %v", startErrors)
	}

	return runIDs, failed, nil
}

// batchErrorKind returns the kind of a batch in which no run started: the kind
// every start error shares, an invalid request when they differ but all are
// the request's own (400, 404, 409), and otherwise none (a server error).
func batchErrorKind(startErrors []error) error {
	shared := agentErrorKind(startErrors[0])
	allRequestErrors := true
	for _, err := range startErrors {
		kind := agentErrorKind(err)
		if kind != shared {
			shared = nil
		}
		if kind != errAgentInvalidRequest && kind != errAgentNotFound && kind != errAgentConflict {
			allRequestErrors = false
		}
	}
	switch {
	case shared != nil:
		return shared
	case allRequestErrors:
		return errAgentInvalidRequest
	default:
		return nil
	}
}

// StopRun cancels a running agent execution
func (s *AgentService) StopRun(runID string) error {
	s.mu.RLock()
	worker, exists := s.workers[runID]
	s.mu.RUnlock()

	if !exists {
		cancelled, err := s.statusStore.CancelActiveRun(runID, orphanedWorkerMessage)
		if err != nil {
			return err
		}
		if cancelled {
			return nil
		}
		return agentErrorf(errAgentNotFound, "run not found or no longer active: %s", runID)
	}

	worker.Stop()

	// Use the conditional cancellation transition so a worker that completed
	// between the map lookup and this write retains its genuine terminal state.
	if _, err := s.statusStore.CancelActiveRun(runID, "Stopped by user"); err != nil {
		return err
	}

	return nil
}

// GetRunStatus returns current status of a run
func (s *AgentService) GetRunStatus(runID string) (*status.AgentRun, error) {
	return s.statusStore.GetRun(runID)
}

// ListRuns returns list of runs
func (s *AgentService) ListRuns(statusFilter string, limit int) ([]status.AgentRun, error) {
	return s.ListRunsAfter(statusFilter, limit, "")
}

// ListRunsAfter returns the runs after afterRunID, or the newest runs when it
// is empty; see status.StatusStore.ListRunsAfter.
func (s *AgentService) ListRunsAfter(statusFilter string, limit int, afterRunID string) ([]status.AgentRun, error) {
	if limit <= 0 {
		limit = 100
	}
	return s.statusStore.ListRunsAfter(statusFilter, limit, afterRunID)
}

// GetRunSteps returns steps for a run
func (s *AgentService) GetRunSteps(runID string) ([]status.AgentStep, error) {
	return s.statusStore.GetRunSteps(runID)
}

// GetRunStats returns statistics for a run
func (s *AgentService) GetRunStats(runID string) (*status.AgentStats, error) {
	return s.statusStore.GetRunStats(runID)
}

// MarkRunAnnotationsReverted persists the audit state after the case
// annotations for a terminal run have been undone.
func (s *AgentService) MarkRunAnnotationsReverted(runID, revertStatus string) error {
	return s.statusStore.MarkRunAnnotationsReverted(runID, revertStatus)
}

// RevertRunAnnotations undoes the case annotations and assessments
// attributable to one run and records that on the run's record, which keeps
// its trace and provenance for audit. A run without a record (see
// revertableRun) is undone by its provenance alone, and its registration
// ends first, so it can attribute nothing more. It returns "completed", or
// "partial" when annotations were skipped, and what the revert did.
func (s *AgentService) RevertRunAnnotations(runID string) (string, storage.AgentAnnotationRevertResult, error) {
	annotations, run, err := s.revertableRun(runID)
	if err != nil {
		return "", storage.AgentAnnotationRevertResult{}, err
	}
	if run == nil {
		s.runs.unregister(runID)
	}
	result, err := annotations.RevertAgentAnnotations(runID)
	if err != nil {
		return "", storage.AgentAnnotationRevertResult{}, err
	}
	if err := countLegacyRevertSkips(annotations, run, &result); err != nil {
		return "", storage.AgentAnnotationRevertResult{}, err
	}
	revertStatus := "completed"
	if result.Skipped > 0 {
		revertStatus = "partial"
	}
	if run != nil {
		if err := s.MarkRunAnnotationsReverted(runID, revertStatus); err != nil {
			return "", storage.AgentAnnotationRevertResult{}, err
		}
	}
	return revertStatus, result, nil
}

// PreviewRunRevert returns what RevertRunAnnotations would do now, without
// changing anything.
func (s *AgentService) PreviewRunRevert(runID string) (storage.AgentAnnotationRevertResult, error) {
	annotations, run, err := s.revertableRun(runID)
	if err != nil {
		return storage.AgentAnnotationRevertResult{}, err
	}
	result, err := annotations.PreviewAgentAnnotationRevert(runID)
	if err != nil {
		return storage.AgentAnnotationRevertResult{}, err
	}
	if err := countLegacyRevertSkips(annotations, run, &result); err != nil {
		return storage.AgentAnnotationRevertResult{}, err
	}
	return result, nil
}

// revertableRun checks that the changes of runID can be undone now. It returns
// the annotations store and the run's record, or a nil record for a run that
// has none: a run of thorlens-agents or another MCP client, or a deleted one.
// Such a run qualifies by its changes in the case alone.
func (s *AgentService) revertableRun(runID string) (*storage.AnnotationsStore, *status.AgentRun, error) {
	s.mu.RLock()
	annotations := s.annotations
	s.mu.RUnlock()
	if annotations == nil {
		return nil, nil, agentErrorf(errAgentUnavailable, "Annotations store not available")
	}

	run, err := s.GetRunStatus(runID)
	if errors.Is(err, status.ErrRunNotFound) {
		changes, err := annotations.ListAgentRunChanges()
		if err != nil {
			return nil, nil, err
		}
		for _, run := range changes {
			if run.RunID == runID && run.Total() > 0 {
				return annotations, nil, nil
			}
		}
		return nil, nil, agentErrorf(errAgentNotFound, "no run record and no changes in the case for agent run %s", runID)
	}
	if err != nil {
		return nil, nil, err
	}
	if run.Status == "pending" || run.Status == "running" {
		return nil, nil, agentErrorf(errAgentConflict, "stop the agent run before undoing its annotations")
	}
	// A stop records the run as cancelled at once, but its worker can still
	// write annotations until it has returned and left the registry.
	s.mu.RLock()
	_, stopping := s.workers[runID]
	s.mu.RUnlock()
	if stopping {
		return nil, nil, agentErrorf(errAgentConflict, "the agent run is still stopping; undo its annotations once it has ended")
	}
	if run.DryRun {
		return nil, nil, agentErrorf(errAgentInvalidRequest, "dry runs do not change case annotations")
	}
	if run.AnnotationRevertStatus != "" {
		return nil, nil, agentErrorf(errAgentConflict, "annotations for this run have already been undone")
	}
	return annotations, run, nil
}

// countLegacyRevertSkips counts the annotations a run's record says it made
// as skipped when the run left no provenance at all: an earlier version wrote
// them without provenance, and the undo cannot find them. A run with
// provenance whose undo found nothing open has nothing left in the case: the
// analyst removed what it added.
func countLegacyRevertSkips(annotations *storage.AnnotationsStore, run *status.AgentRun, result *storage.AgentAnnotationRevertResult) error {
	observedAnnotations := result.TagsRemoved + result.TagsPreserved + result.CommentsRemoved +
		result.BookmarksRemoved + result.BookmarksRestored + result.BookmarksPreserved + result.Skipped
	if observedAnnotations != 0 || run == nil || run.Stats == nil {
		return nil
	}
	legacyActions := run.Stats.TagsApplied + run.Stats.CommentsAdded + run.Stats.BookmarksSet
	if legacyActions == 0 {
		return nil
	}
	records, err := annotations.GetAnnotationProvenance(storage.AnnotationProvenanceFilter{RunID: run.RunID, Limit: 1})
	if err != nil {
		return err
	}
	if len(records) == 0 {
		result.Skipped = legacyActions
	}
	return nil
}

// AnnotationOnlyRuns lists the runs that still have changes in the case but
// no run record, with what they have there.
func (s *AgentService) AnnotationOnlyRuns() ([]storage.AgentRunChanges, error) {
	s.mu.RLock()
	annotations := s.annotations
	s.mu.RUnlock()
	if annotations == nil {
		return nil, agentErrorf(errAgentUnavailable, "Annotations store not available")
	}
	changes, err := annotations.ListAgentRunChanges()
	if err != nil {
		return nil, err
	}
	runs := []storage.AgentRunChanges{}
	for _, run := range changes {
		if _, err := s.GetRunStatus(run.RunID); errors.Is(err, status.ErrRunNotFound) {
			runs = append(runs, run)
		} else if err != nil {
			return nil, err
		}
	}
	return runs, nil
}

// DeleteRun deletes a run from the database
// If the run is currently active, it will be stopped first
func (s *AgentService) DeleteRun(runID string) error {
	// Check if run is active and stop it if needed
	s.mu.RLock()
	worker, exists := s.workers[runID]
	s.mu.RUnlock()

	if exists {
		// Keep the worker registered until its goroutine has actually returned.
		// This preserves ActiveRunCount/HasActiveRuns as a resource-safety signal
		// and prevents deletion while the worker can still write run state.
		worker.Stop()
		worker.waitDone()
	}

	// Delete from database (CASCADE will clean up related records)
	return s.statusStore.DeleteRun(runID)
}

// getConfigPath returns the agent configuration file of a service without a
// data directory: config/agent_config.yaml in the working directory.
func getConfigPath() string {
	return filepath.Join("config", "agent_config.yaml")
}

// SetConfigPath sets the agent configuration file the service reads and
// saves (see Config.AgentConfigPath). Call it before the service is used.
func (s *AgentService) SetConfigPath(path string) {
	s.configPath = path
}

// ConfigPath returns the agent configuration file the service reads and saves.
func (s *AgentService) ConfigPath() string {
	if s.configPath == "" {
		return getConfigPath()
	}
	return s.configPath
}

// GetConfig returns the agent configuration a run started without one uses, as
// workers use it: ${NAME} references in string values are replaced by the
// environment's values. A file that exists but cannot be loaded is an error:
// the run would otherwise start with other settings than the stored ones.
func (s *AgentService) GetConfig() (*config.Config, error) {
	return loadAgentConfig(s.ConfigPath(), config.LoadConfig, config.LoadDefaultConfig, false)
}

// GetConfigRaw returns the current agent configuration with ${NAME} references
// as written. The settings API reads and rewrites this form, so saving never
// replaces a reference with the secret it stands for.
func (s *AgentService) GetConfigRaw() (*config.Config, error) {
	return loadAgentConfig(s.ConfigPath(), config.LoadConfigRaw, config.LoadDefaultConfigRaw, true)
}

// loadAgentConfig loads the configuration at configPath with one pair of
// loaders (expanding or raw). A missing file falls back to the home-directory
// file and then to the defaults. A file that exists but cannot be loaded falls
// back the same way, with a warning, when fallBack is set, and is an error
// otherwise.
func loadAgentConfig(configPath string, load func(string) (*config.Config, error), loadDefault func() (*config.Config, error), fallBack bool) (*config.Config, error) {
	cfg, err := load(configPath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			if !fallBack {
				return nil, fmt.Errorf("%s: %w", configPath, err)
			}
			// A missing file is the normal first-run state. A file that exists
			// but cannot be loaded is not: the settings shown, and the next
			// save, are built from the fallback below.
			log.Warn().Err(err).Str("path", configPath).
				Msg("Agent configuration could not be loaded; using the home-directory configuration or defaults")
		}
		// Fall back to default config
		cfg, err = loadDefault()
		if err != nil {
			if !fallBack {
				return nil, err
			}
			log.Warn().Err(err).Msg("Home-directory agent configuration could not be loaded; using defaults")
			// If even default fails, return a minimal config with defaults applied
			cfg = &config.Config{}
			config.ApplyDefaults(cfg)
			return cfg, nil
		}
	}
	// Ensure defaults are applied even if loaded from file
	config.ApplyDefaults(cfg)
	return cfg, nil
}

// SaveConfig saves agent configuration to the global config directory
func (s *AgentService) SaveConfig(cfg *config.Config) error {
	configPath := s.ConfigPath()
	config.ApplyDefaults(cfg)
	if err := config.Validate(cfg); err != nil {
		return fmt.Errorf("invalid agent configuration: %w", err)
	}

	// Ensure config directory exists
	configDir := filepath.Dir(configPath)
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	// Marshal to YAML
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	// An existing file that cannot be loaded is about to be replaced by settings
	// built from defaults, so keep what is there.
	if err := backupUnreadableConfig(configPath); err != nil {
		return fmt.Errorf("failed to back up the unreadable config file: %w", err)
	}

	// The file holds API keys: a new one is private, and an existing one is
	// made private first, since the replacement keeps its permission bits.
	if err := restrictExistingFile(configPath, 0o600); err != nil {
		return fmt.Errorf("failed to restrict the config file's permissions: %w", err)
	}
	if err := writeFileAtomic(configPath, data, 0600); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	log.Info().Str("path", configPath).Msg("Agent configuration saved")
	return nil
}

// ScenarioListResult holds the result of listing scenarios, including validation errors
type ScenarioListResult struct {
	Scenarios []ScenarioListEntry
	Errors    []string
	Directory string
}

// ScenarioListEntry is a scenario of the list: its metadata, its id, which
// the runs of it record as scenario_id, and the budget a run of it starts
// with when the request does not override max_actions.
type ScenarioListEntry struct {
	ID string `json:"id"`
	scenario.ScenarioInfo
	EffectiveLimits status.AgentRunLimits `json:"effective_limits"`
}

// ScenarioDocument is the editable representation of a scenario file. Hash
// identifies the content; a save sends it back (see SaveScenario).
type ScenarioDocument struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Hash    string `json:"hash"`
}

// ReadScenario returns the YAML source for a scenario inside the configured directory.
func (s *AgentService) ReadScenario(scenarioPath string) (*ScenarioDocument, error) {
	resolvedPath, err := s.resolveScenarioPath(scenarioPath)
	if err != nil {
		return nil, err
	}
	clientPath, err := s.scenarioClientPath(resolvedPath)
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(resolvedPath)
	if err != nil {
		return nil, agentErrorf(fileErrorKind(err), "failed to read scenario: %w", err)
	}
	return &ScenarioDocument{Path: clientPath, Content: string(content), Hash: scenarioContentHash(content)}, nil
}

// SaveScenario validates and atomically replaces an existing scenario file.
// baseHash is the hash of the content the editor loaded (see ReadScenario): a
// save is refused as a conflict when the file changed since, and an empty
// baseHash saves without that check. A built-in scenario is backed up first.
func (s *AgentService) SaveScenario(scenarioPath, content, baseHash string) (*ScenarioSaveResult, error) {
	resolvedPath, err := s.resolveScenarioPath(scenarioPath)
	if err != nil {
		return nil, err
	}
	clientPath, err := s.scenarioClientPath(resolvedPath)
	if err != nil {
		return nil, err
	}
	parsed, err := scenario.ParseScenario([]byte(content))
	if err != nil {
		return nil, &agentError{kind: errAgentInvalidRequest, err: err}
	}
	if err := parsed.Validate(); err != nil {
		return nil, agentErrorf(errAgentInvalidRequest, "scenario validation failed: %w", err)
	}

	hash, backup, err := s.saveScenarioFile(resolvedPath, clientPath, []byte(content), baseHash)
	if err != nil {
		return nil, err
	}
	return &ScenarioSaveResult{Scenario: parsed, Hash: hash, Backup: backup}, nil
}

// ListScenarios returns available scenarios with validation errors
// Returns empty list (not error) if scenario directory doesn't exist
func (s *AgentService) ListScenarios() (*ScenarioListResult, error) {
	log.Debug().Str("dir", s.scenarioDir).Msg("ListScenarios called")

	loadedScenarios, validationErrors := scenario.LoadDir(s.scenarioDir)
	log.Debug().
		Int("valid_files", len(loadedScenarios)).
		Int("validation_errors", len(validationErrors)).
		Msg("LoadDir result")

	// Convert validation errors to strings for API response
	// Initialize as empty slice (not nil) so JSON marshals to [] not null
	errorStrings := make([]string, 0)
	for _, err := range validationErrors {
		errorMsg := err.Error()
		errorStrings = append(errorStrings, errorMsg)
		log.Warn().Err(err).Msg("Scenario validation error")
	}

	// If directory doesn't exist, LoadDir returns empty list (not error)
	// Log a warning but don't return error
	directoryExists := true
	if len(loadedScenarios) == 0 {
		if _, err := os.Stat(s.scenarioDir); os.IsNotExist(err) {
			directoryExists = false
			log.Warn().Str("dir", s.scenarioDir).Msg("Scenario directory does not exist")
		}
	}

	// Initialize as empty slice (not nil) so JSON marshals to [] not null
	scenarios := make([]ScenarioListEntry, 0)
	loadErrors := make([]string, 0)

	for _, loaded := range loadedScenarios {
		// A link to a file outside the directory, or to one without a YAML
		// extension, loads, but a run cannot start from it.
		file, sc := loaded.Path, loaded.Scenario
		resolvedFile, err := s.resolveScenarioPath(file)
		if err != nil {
			loadErr := fmt.Sprintf("%s: invalid scenario path - %v", file, err)
			loadErrors = append(loadErrors, loadErr)
			log.Warn().Err(err).Str("file", file).Msg("Rejected scenario path")
			continue
		}
		clientPath, err := s.scenarioClientPath(resolvedFile)
		if err != nil {
			loadErr := fmt.Sprintf("%s: invalid scenario path - %v", file, err)
			loadErrors = append(loadErrors, loadErr)
			log.Warn().Err(err).Str("file", file).Msg("Could not create scenario client path")
			continue
		}

		log.Debug().
			Str("file", resolvedFile).
			Str("client_path", clientPath).
			Str("name", sc.Name).
			Str("id", sc.ID).
			Int("steps", len(sc.Steps)).
			Msg("Scenario loaded successfully")

		scenarios = append(scenarios, ScenarioListEntry{
			ID:              sc.ID,
			ScenarioInfo:    sc.Info(clientPath),
			EffectiveLimits: effectiveRunLimits(sc, 0),
		})
	}

	// Combine all errors
	allErrors := append(errorStrings, loadErrors...)

	result := &ScenarioListResult{
		Scenarios: scenarios,
		Errors:    allErrors,
		Directory: s.scenarioDir,
	}

	// If directory doesn't exist, add that to errors
	if !directoryExists {
		result.Errors = append(result.Errors, fmt.Sprintf("Scenario directory does not exist: %s", s.scenarioDir))
	}

	log.Info().
		Int("scenarios_loaded", len(scenarios)).
		Int("errors", len(allErrors)).
		Str("directory", s.scenarioDir).
		Msg("ListScenarios completed")

	return result, nil
}

// generateRunID returns a new run ID: the start time and a random suffix. The
// suffix keeps IDs apart when the wall clock is coarser than the time between
// two starts (microseconds on macOS, up to milliseconds on Windows).
func generateRunID() string {
	var suffix [4]byte
	_, _ = rand.Read(suffix[:]) // crypto/rand.Read never returns an error
	return fmt.Sprintf("run-%d-%x", time.Now().UnixNano(), suffix)
}
