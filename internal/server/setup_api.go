package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/NextronSystems/thor-lens/internal/importer"
	thormcp "github.com/NextronSystems/thor-lens/internal/mcp"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/rs/zerolog/log"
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

type caseSummary struct {
	Name                          string                  `json:"name"`
	ImportTime                    time.Time               `json:"import_time,omitempty"`
	InputLines                    int64                   `json:"input_lines,omitempty"`
	TimelineRows                  int64                   `json:"timeline_rows,omitempty"`
	SourceRecords                 int64                   `json:"source_records,omitempty"`
	TimelineTimedRows             int64                   `json:"timeline_timed_rows,omitempty"`
	ObservationOnlyRows           int64                   `json:"observation_only_rows,omitempty"`
	FullyUntimedRows              int64                   `json:"fully_untimed_rows,omitempty"`
	AssessmentSourceRecords       int64                   `json:"assessment_source_records,omitempty"`
	TimedAssessmentRecords        int64                   `json:"timed_assessment_records,omitempty"`
	DetectionBearingSourceRecords int64                   `json:"detection_bearing_source_records,omitempty"`
	SourceFiles                   []string                `json:"source_files,omitempty"`
	Hostnames                     []string                `json:"hostnames,omitempty"`
	RemovalToken                  string                  `json:"removal_token,omitempty"`
	Ingestion                     *timeline.IngestionMeta `json:"ingestion,omitempty"`
}

type caseRemovalToken struct {
	Name      string
	Info      os.FileInfo
	CreatedAt time.Time
	ExpiresAt time.Time
}

type serverAppState struct {
	Mode         string              `json:"mode"`
	ActiveCase   *caseSummary        `json:"active_case,omitempty"`
	ActiveImport *importJobDTO       `json:"active_import,omitempty"`
	Ingestion    ingestionServiceDTO `json:"ingestion"`
	MCP          mcpSetupDTO         `json:"mcp"`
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

type importJobDTO struct {
	ID                            string        `json:"id"`
	Status                        string        `json:"status"`
	Phase                         string        `json:"phase"`
	CaseName                      string        `json:"case_name"`
	FileName                      string        `json:"file_name"`
	FileNames                     []string      `json:"file_names"`
	FileCount                     int           `json:"file_count"`
	CurrentFile                   string        `json:"current_file,omitempty"`
	CurrentFileIndex              int           `json:"current_file_index,omitempty"`
	TotalBytes                    int64         `json:"total_bytes"`
	ProcessedBytes                int64         `json:"processed_bytes"`
	InputLines                    int64         `json:"input_lines"`
	TimelineRows                  int64         `json:"timeline_rows"`
	SourceRecords                 int64         `json:"source_records"`
	TimelineTimedRows             int64         `json:"timeline_timed_rows"`
	ObservationOnlyRows           int64         `json:"observation_only_rows"`
	FullyUntimedRows              int64         `json:"fully_untimed_rows"`
	AssessmentSourceRecords       int64         `json:"assessment_source_records"`
	TimedAssessmentRecords        int64         `json:"timed_assessment_records"`
	DetectionBearingSourceRecords int64         `json:"detection_bearing_source_records"`
	Diagnostics                   int64         `json:"diagnostics"`
	Error                         string        `json:"error,omitempty"`
	Result                        *importResult `json:"result,omitempty"`
}

type importResult struct {
	InputLines                    int64              `json:"input_lines"`
	ImportedNormally              int64              `json:"imported_normally"`
	ImportedWithWarnings          int64              `json:"imported_with_warnings"`
	Unparsed                      int64              `json:"unparsed"`
	Lost                          int64              `json:"lost"`
	TimelineRows                  int64              `json:"timeline_rows"`
	UntimedRows                   int64              `json:"untimed_rows"`
	SourceRecords                 int64              `json:"source_records"`
	TimelineTimedRows             int64              `json:"timeline_timed_rows"`
	ObservationOnlyRows           int64              `json:"observation_only_rows"`
	FullyUntimedRows              int64              `json:"fully_untimed_rows"`
	AssessmentSourceRecords       int64              `json:"assessment_source_records"`
	TimedAssessmentRecords        int64              `json:"timed_assessment_records"`
	DetectionBearingSourceRecords int64              `json:"detection_bearing_source_records"`
	Diagnostics                   int64              `json:"diagnostics"`
	DurationMS                    int64              `json:"duration_ms"`
	FileResults                   []importFileResult `json:"file_results"`
}

type importFileResult struct {
	FileName                      string `json:"file_name"`
	Format                        string `json:"format"`
	InputLines                    int64  `json:"input_lines"`
	TimelineRows                  int64  `json:"timeline_rows"`
	UntimedRows                   int64  `json:"untimed_rows"`
	SourceRecords                 int64  `json:"source_records"`
	TimelineTimedRows             int64  `json:"timeline_timed_rows"`
	ObservationOnlyRows           int64  `json:"observation_only_rows"`
	FullyUntimedRows              int64  `json:"fully_untimed_rows"`
	AssessmentSourceRecords       int64  `json:"assessment_source_records"`
	TimedAssessmentRecords        int64  `json:"timed_assessment_records"`
	DetectionBearingSourceRecords int64  `json:"detection_bearing_source_records"`
	Unparsed                      int64  `json:"unparsed"`
}

type importJobState struct {
	mu sync.RWMutex

	job         importJobDTO
	uploadDir   string
	sourcePaths []string
	sourceNames []string
	caseDir     string
	logTimezone string
	startedAt   time.Time
}

func (s *importJobState) snapshot() importJobDTO {
	s.mu.RLock()
	defer s.mu.RUnlock()
	copy := s.job
	copy.FileNames = append([]string(nil), s.job.FileNames...)
	if s.job.Result != nil {
		resultCopy := *s.job.Result
		resultCopy.FileResults = append([]importFileResult(nil), s.job.Result.FileResults...)
		copy.Result = &resultCopy
	}
	return copy
}

func (s *importJobState) update(update func(*importJobDTO)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	update(&s.job)
}

func (s *importJobState) applyProgress(progress importer.Progress) {
	s.update(func(current *importJobDTO) {
		current.Phase = string(progress.Phase)
		current.FileCount = progress.FileCount
		current.CurrentFile = ""
		current.CurrentFileIndex = 0
		if progress.CurrentFile != "" && progress.FileIndex > 0 && progress.FileIndex <= len(s.sourceNames) {
			current.CurrentFile = s.sourceNames[progress.FileIndex-1]
			current.CurrentFileIndex = progress.FileIndex
		}
		current.ProcessedBytes = progress.ProcessedBytes
		if progress.TotalBytes > 0 {
			current.TotalBytes = progress.TotalBytes
		}
		current.InputLines = progress.InputLines
		current.TimelineRows = progress.TimelineRows
		current.SourceRecords = progress.SourceRecords
		current.TimelineTimedRows = progress.TimelineTimedRows
		current.ObservationOnlyRows = progress.ObservationOnlyRows
		current.FullyUntimedRows = progress.FullyUntimedRows
		current.AssessmentSourceRecords = progress.AssessmentSourceRecords
		current.TimedAssessmentRecords = progress.TimedAssessmentRecords
		current.DetectionBearingSourceRecords = progress.DetectionBearingSourceRecords
		current.Diagnostics = progress.Diagnostics
	})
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
		Mode:      "setup",
		Ingestion: h.ingestionState(),
		MCP:       mcpSetupState(h.cfg),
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
	}
	state.MCP.BindingMode, state.MCP.StatusReason = h.mcpBindingState(runtime)
	if closingRuntime {
		state.MCP.StatusReason = mcpStatusDeactivated
	}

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
	port, enabled := configuredMCPPort(cfg)
	endpoint := ""
	if enabled {
		endpoint = fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
	}
	return mcpSetupDTO{
		Enabled:        enabled,
		Endpoint:       endpoint,
		Transport:      "streamable_http",
		LocalOnly:      true,
		Authentication: "none",
		ServerName:     thormcp.ServerName,
		Version:        version.Version,
		ToolCount:      thormcp.RegisteredToolCount,
		ResourceCount:  thormcp.RegisteredResourceCount,
	}
}

func (h *caseHost) handleListCases(w http.ResponseWriter, r *http.Request) {
	lists, err := requestedIngestionLists(r, caseListIngestionLists)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cases, err := h.listCasesWithLists(lists)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, cases)
}

type removeCaseResponse struct {
	RemovedCase string `json:"removed_case"`
}

func (h *caseHost) handleRemoveCase(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}

	// Case removal is a launcher mutation. Keep it mutually exclusive with
	// activation, closing, and multipart upload admission, and refuse removal
	// while background work may still hold or publish case files.
	h.importAdmission.Lock()
	defer h.importAdmission.Unlock()

	h.runtimeMu.RLock()
	hasRuntime := h.runtime != nil
	h.runtimeMu.RUnlock()
	if hasRuntime {
		writeError(w, http.StatusConflict, "a case is currently active")
		return
	}
	if h.hasActiveImport() {
		writeError(w, http.StatusConflict, "a case import is currently running")
		return
	}

	name := r.PathValue("name")
	if _, err := h.caseDirForName(name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.reservesIngestionCase(name) {
		writeError(w, http.StatusConflict, "this case is bound to the active network ingestion session and cannot be removed while the receiver service is running")
		return
	}

	// Root-relative operations make the containment guarantee hold at the
	// filesystem boundary as well as in caseDirForName's lexical validation.
	// In particular, a case-name symlink cannot redirect recursive removal to a
	// directory outside the configured cases directory.
	root, err := os.OpenRoot(h.casesDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not open cases directory")
		return
	}
	defer root.Close()

	info, err := root.Lstat(name)
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "case not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not inspect case")
		return
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusBadRequest, "case is not a regular case directory")
		return
	}

	caseRoot, err := root.OpenRoot(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "case is not a valid case directory")
		return
	}
	valid := isRemovableCase(caseRoot)
	_ = caseRoot.Close()
	if !valid {
		writeError(w, http.StatusBadRequest, "case is not a valid case directory")
		return
	}
	removalToken, ok := parseCaseRemovalPrecondition(r.Header.Get("If-Match"))
	if !ok {
		writeError(w, http.StatusPreconditionRequired, "case removal requires a current case-list confirmation token; refresh the case list and try again")
		return
	}
	if !h.validateCaseRemovalToken(removalToken, name, info) {
		writeError(w, http.StatusPreconditionFailed, "case changed after it was listed; refresh the case list and confirm removal again")
		return
	}

	tombstone, changed, err := quarantineCaseForRemoval(root, name, info)
	if err != nil {
		log.Error().Err(err).Str("case", name).Str("tombstone", tombstone).Msg("Could not prepare exact case for removal")
		if changed {
			writeError(w, http.StatusInternalServerError, "case changed during removal and could not be restored automatically")
		} else {
			writeError(w, http.StatusInternalServerError, "could not prepare case removal")
		}
		return
	}
	if changed {
		writeError(w, http.StatusConflict, "case changed while removal was being prepared; no case data was deleted")
		return
	}
	h.invalidateCaseRemovalTokens(name)

	if err := h.removeCaseTree(root, tombstone); err != nil {
		log.Error().Err(err).Str("case", name).Str("tombstone", tombstone).Msg("Case cleanup incomplete after removal")
		writeError(w, http.StatusInternalServerError, "case was removed from the case list, but some files could not be deleted; manual cleanup may be required")
		return
	}
	log.Info().Str("case", name).Msg("Case removed")
	writeJSON(w, removeCaseResponse{RemovedCase: name})
}

// quarantineCaseForRemoval atomically captures the directory entry that was
// validated by the caller. The returned name is hidden from case listings and
// is safe to delete without resolving the user-visible case name a second
// time. changed reports a benign conflict; changed plus an error means the
// captured entry could not be restored automatically.
func quarantineCaseForRemoval(root *os.Root, name string, expectedInfo os.FileInfo) (tombstone string, changed bool, err error) {
	removalID, err := newImportJobID()
	if err != nil {
		return "", false, fmt.Errorf("generate removal identifier: %w", err)
	}
	tombstone = removalTombstonePrefix + removalID
	if err := root.Rename(name, tombstone); err != nil {
		if os.IsNotExist(err) {
			return "", true, nil
		}
		return "", false, fmt.Errorf("quarantine case: %w", err)
	}

	renamedInfo, infoErr := root.Lstat(tombstone)
	renamedRoot, openErr := root.OpenRoot(tombstone)
	renamedValid := openErr == nil && isRemovableCase(renamedRoot)
	if renamedRoot != nil {
		_ = renamedRoot.Close()
	}
	if infoErr == nil && os.SameFile(expectedInfo, renamedInfo) && renamedValid {
		return tombstone, false, nil
	}

	if restoreErr := restoreQuarantinedCase(root, tombstone, name); restoreErr != nil {
		return tombstone, true, restoreErr
	}
	return "", true, nil
}

func restoreQuarantinedCase(root *os.Root, tombstone, name string) error {
	if _, err := root.Lstat(name); err == nil {
		return fmt.Errorf("case name %q is already occupied", name)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect original case name: %w", err)
	}
	if err := root.Rename(tombstone, name); err != nil {
		return fmt.Errorf("restore original case name: %w", err)
	}
	return nil
}

func parseCaseRemovalPrecondition(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) < 3 || value[0] != '"' || value[len(value)-1] != '"' {
		return "", false
	}
	token := value[1 : len(value)-1]
	if token == "" || strings.ContainsAny(token, `"\`) {
		return "", false
	}
	return token, true
}

func (h *caseHost) issueCaseRemovalToken(name string, info os.FileInfo) (string, error) {
	token, err := newImportJobID()
	if err != nil {
		return "", err
	}
	now := time.Now()

	h.removalTokensMu.Lock()
	defer h.removalTokensMu.Unlock()
	for candidate, entry := range h.removalTokens {
		if !entry.ExpiresAt.After(now) {
			delete(h.removalTokens, candidate)
		}
	}
	for len(h.removalTokens) >= maxCaseRemovalTokens {
		var oldestToken string
		var oldestTime time.Time
		for candidate, entry := range h.removalTokens {
			if oldestToken == "" || entry.CreatedAt.Before(oldestTime) {
				oldestToken = candidate
				oldestTime = entry.CreatedAt
			}
		}
		delete(h.removalTokens, oldestToken)
	}
	h.removalTokens[token] = caseRemovalToken{
		Name:      name,
		Info:      info,
		CreatedAt: now,
		ExpiresAt: now.Add(caseRemovalTokenTTL),
	}
	return token, nil
}

func (h *caseHost) validateCaseRemovalToken(token, name string, info os.FileInfo) bool {
	h.removalTokensMu.Lock()
	entry, ok := h.removalTokens[token]
	h.removalTokensMu.Unlock()
	return ok && entry.Name == name && entry.ExpiresAt.After(time.Now()) && os.SameFile(entry.Info, info)
}

func (h *caseHost) invalidateCaseRemovalTokens(name string) {
	h.removalTokensMu.Lock()
	defer h.removalTokensMu.Unlock()
	for token, entry := range h.removalTokens {
		if entry.Name == name {
			delete(h.removalTokens, token)
		}
	}
}

func isRemovableCase(caseRoot *os.Root) bool {
	eventsInfo, err := caseRoot.Lstat("events")
	if err != nil || !eventsInfo.IsDir() || eventsInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	metaInfo, err := caseRoot.Lstat("meta.json")
	if err != nil || !metaInfo.Mode().IsRegular() || metaInfo.Mode()&os.ModeSymlink != 0 {
		return false
	}
	data, err := caseRoot.ReadFile("meta.json")
	if err != nil {
		return false
	}
	var meta timeline.CaseMeta
	return json.Unmarshal(data, &meta) == nil
}

func (h *caseHost) listCases() ([]caseSummary, error) {
	return h.listCasesWithLists(caseListIngestionLists)
}

func (h *caseHost) listCasesWithLists(lists ingestionLists) ([]caseSummary, error) {
	entries, err := os.ReadDir(h.casesDir)
	if err != nil {
		return nil, fmt.Errorf("read cases directory: %w", err)
	}
	cases := make([]caseSummary, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if err := timeline.ValidateCaseName(entry.Name()); err != nil {
			continue
		}
		caseDir := filepath.Join(h.casesDir, entry.Name())
		info, statErr := os.Lstat(caseDir)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if eventsInfo, eventsErr := os.Stat(filepath.Join(caseDir, "events")); eventsErr != nil || !eventsInfo.IsDir() {
			continue
		}
		meta, metaErr := timeline.LoadCaseMeta(caseDir)
		if metaErr != nil {
			continue
		}
		summary := summaryFromMeta(entry.Name(), meta, lists)
		removalToken, tokenErr := h.issueCaseRemovalToken(entry.Name(), info)
		if tokenErr != nil {
			return nil, fmt.Errorf("create case removal token: %w", tokenErr)
		}
		summary.RemovalToken = removalToken
		cases = append(cases, summary)
	}
	sort.Slice(cases, func(i, j int) bool {
		if cases[i].ImportTime.Equal(cases[j].ImportTime) {
			return cases[i].Name < cases[j].Name
		}
		return cases[i].ImportTime.After(cases[j].ImportTime)
	})
	return cases, nil
}

func summaryFromMeta(directoryName string, meta *timeline.CaseMeta, lists ingestionLists) caseSummary {
	sourceRecords := meta.SourceRecords
	if sourceRecords == 0 && meta.InputLines > 0 {
		sourceRecords = meta.InputLines - meta.BlankLines
	}
	timelineTimedRows := meta.TimelineTimedRows
	fullyUntimedRows := meta.FullyUntimedRows
	if timelineTimedRows == 0 && meta.ObservationOnlyRows == 0 && fullyUntimedRows == 0 && meta.TimelineRows > 0 {
		timelineTimedRows = meta.TimelineRows - meta.UntimedRows
		fullyUntimedRows = meta.UntimedRows
	}
	return caseSummary{
		// The directory name is the stable launcher identifier. Metadata can be
		// older than a manually renamed case directory.
		Name:                          directoryName,
		ImportTime:                    meta.ImportTime,
		InputLines:                    meta.InputLines,
		TimelineRows:                  meta.TimelineRows,
		SourceRecords:                 sourceRecords,
		TimelineTimedRows:             timelineTimedRows,
		ObservationOnlyRows:           meta.ObservationOnlyRows,
		FullyUntimedRows:              fullyUntimedRows,
		AssessmentSourceRecords:       meta.AssessmentSourceRecords,
		TimedAssessmentRecords:        meta.TimedAssessmentRecords,
		DetectionBearingSourceRecords: meta.DetectionBearingSourceRecords,
		SourceFiles:                   append([]string(nil), meta.SourceFiles...),
		Hostnames:                     append([]string(nil), meta.Hostnames...),
		Ingestion:                     lists.apply(meta.Ingestion),
	}
}

func (h *caseHost) handleActivateCase(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}

	// Serialize launcher mutations so a case cannot be activated while a
	// multipart upload is still being admitted, and vice versa.
	h.importAdmission.Lock()
	defer h.importAdmission.Unlock()

	h.runtimeMu.RLock()
	alreadyActive := h.runtime != nil
	h.runtimeMu.RUnlock()
	if alreadyActive {
		writeError(w, http.StatusConflict, "a case is already active")
		return
	}
	if h.hasActiveImport() {
		writeError(w, http.StatusConflict, "a case import is currently running")
		return
	}

	name := r.PathValue("name")
	caseDir, err := h.caseDirForName(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := os.Lstat(caseDir)
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "case not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusBadRequest, "case is not a regular case directory")
		return
	}
	if err := h.activateCase(caseDir); err != nil {
		var openElsewhere *caseOpenElsewhereError
		if errors.As(err, &openElsewhere) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, h.appState())
}

func (h *caseHost) handleCloseCase(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}

	// Serialize this launcher mutation with case activation and upload
	// admission. deactivateCase separately holds activationMu while detaching
	// and closing the runtime, so a replacement cannot overlap the old case.
	h.importAdmission.Lock()
	defer h.importAdmission.Unlock()

	h.runtimeMu.RLock()
	runtime := h.runtime
	h.runtimeMu.RUnlock()
	if runtime == nil {
		// Closing an already empty slot is idempotent, but it is not an
		// operator decision to suppress future receiver auto-activation.
		writeJSON(w, h.appState())
		return
	}
	expectedActivationID, ok := parseCaseRemovalPrecondition(r.Header.Get("If-Match"))
	if !ok {
		writeError(w, http.StatusPreconditionRequired, "deactivating a service case requires its current activation identity; refresh the service state and confirm again")
		return
	}
	if expectedActivationID != runtime.activationID {
		writeError(w, http.StatusPreconditionFailed, "the active service case changed after confirmation; refresh the service state and confirm again")
		return
	}
	h.markServiceCaseDeactivated()

	// An explicit close is an operator override. Do this before detaching the
	// runtime so the projection loop cannot reclaim the empty slot immediately
	// after this request releases import admission.
	h.suppressReceiverCaseAutoActivation()
	if h.deactivateCase() {
		// A completed browser import is retained for direct job/diagnostic API
		// access, but it must no longer be advertised as the setup page's active
		// import after its case is explicitly closed.
		h.jobsMu.Lock()
		h.activeImportID = ""
		h.jobsMu.Unlock()
	}
	writeJSON(w, h.appState())
}

func (h *caseHost) handleCreateImport(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}

	// Refuse before reading the body when no upload could be admitted. The
	// admission lock is held only for decisions, never while files arrive.
	h.importAdmission.Lock()
	status, message := h.uploadAdmissionConflict()
	h.importAdmission.Unlock()
	if status != 0 {
		writeError(w, status, message)
		return
	}

	multipartReader, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "request must be multipart form data")
		return
	}
	// A stop must not wait for an upload to arrive. Reading the body fails
	// once the service begins to stop, and the deferred cleanup below removes
	// what was staged.
	stopInterrupting := h.interruptReadsOnShutdown(w)
	defer stopInterrupting()

	// The upload is reserved from its case_name field until its import is
	// registered or the request ends, and released after its staging is
	// removed.
	reserved := false
	defer func() {
		if reserved {
			h.releaseUploadCase()
		}
	}()
	var uploadDir string
	keepUpload := false
	defer func() {
		if !keepUpload && uploadDir != "" {
			_ = os.RemoveAll(uploadDir)
		}
	}()

	var caseName, logTimezone string
	caseNameSet := false
	sourcePaths := make([]string, 0, 4)
	sourceNames := make([]string, 0, 4)
	logicalSourceNames := make(map[string]string)
	var totalSourceBytes int64
	for {
		part, nextErr := multipartReader.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			h.writeUploadReadError(w, "could not read multipart upload")
			return
		}

		fieldName := part.FormName()
		if fieldName == "file" && part.FileName() != "" {
			if !caseNameSet {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, "case_name must be provided before source files")
				return
			}
			if len(sourcePaths) >= maxSetupImportFiles {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d source files can be imported at a time", maxSetupImportFiles))
				return
			}
			sourceName, logicalName, nameErr := validateUploadedSourceName(part.FileName())
			if nameErr != nil {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, nameErr.Error())
				return
			}
			if previous, exists := logicalSourceNames[logicalName]; exists {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, fmt.Sprintf(
					"source files %q and %q refer to the same logical source; use unique file names and upload only one plain, gzip, or Zstandard copy",
					previous,
					sourceName,
				))
				return
			}

			if uploadDir == "" {
				uploadRoot := filepath.Join(h.casesDir, uploadStagingDir)
				if err := os.MkdirAll(uploadRoot, 0o700); err != nil {
					_ = part.Close()
					h.writeUploadStorageError(w, err, "could not create upload directory")
					return
				}
				uploadDir, err = os.MkdirTemp(uploadRoot, uploadStagingPattern)
				if err != nil {
					_ = part.Close()
					h.writeUploadStorageError(w, err, "could not create upload staging directory")
					return
				}
			}

			sourcePath := filepath.Join(uploadDir, sourceName)
			output, createErr := os.OpenFile(sourcePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if createErr != nil {
				_ = part.Close()
				h.writeUploadStorageError(w, createErr, "could not stage uploaded file")
				return
			}
			sourceBytes, writeErr, readErr := copyUpload(output, part)
			writeErr = errors.Join(writeErr, output.Close())
			_ = part.Close()
			if writeErr != nil {
				h.writeUploadStorageError(w, writeErr, "could not stage uploaded file")
				return
			}
			if readErr != nil {
				h.writeUploadReadError(w, "upload was interrupted before the file was complete")
				return
			}
			if sourceBytes == 0 {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("source file %q is empty", sourceName))
				return
			}
			if totalSourceBytes > int64(^uint64(0)>>1)-sourceBytes {
				writeError(w, http.StatusBadRequest, "combined source files are too large")
				return
			}
			totalSourceBytes += sourceBytes
			sourcePaths = append(sourcePaths, sourcePath)
			sourceNames = append(sourceNames, sourceName)
			logicalSourceNames[logicalName] = sourceName
			continue
		}

		value, fieldErr := readSetupField(part)
		_ = part.Close()
		if fieldErr != nil {
			writeError(w, http.StatusBadRequest, fieldErr.Error())
			return
		}
		switch fieldName {
		case "case_name":
			if caseNameSet {
				writeError(w, http.StatusBadRequest, "case_name must be provided exactly once")
				return
			}
			caseName = strings.TrimSpace(value)
			if err := timeline.ValidateNewCaseName(caseName); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			// The files follow this field: decide before any of them arrives.
			if status, message := h.reserveUploadCase(caseName); status != 0 {
				writeError(w, status, message)
				return
			}
			reserved = true
			caseNameSet = true
		case "log_timezone":
			if strings.TrimSpace(value) != "" {
				if _, err := time.LoadLocation(value); err != nil {
					writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid log timezone %q", value))
					return
				}
			}
			logTimezone = value
		}
	}

	if err := timeline.ValidateCaseName(caseName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(sourcePaths) == 0 {
		writeError(w, http.StatusBadRequest, "at least one source file is required")
		return
	}
	if strings.TrimSpace(logTimezone) == "" {
		logTimezone = importer.DefaultLogTimezone
	}

	caseDir, err := h.caseDirForName(caseName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Decide again under admission. The reservation kept this process from
	// activating a case or creating this one while the files arrived, but
	// another process that shares the cases directory may have created it.
	h.importAdmission.Lock()
	defer h.importAdmission.Unlock()
	h.runtimeMu.RLock()
	hasRuntime := h.runtime != nil
	h.runtimeMu.RUnlock()
	if hasRuntime {
		writeError(w, http.StatusConflict, "a case is already active")
		return
	}
	if _, err := os.Lstat(caseDir); err == nil {
		writeError(w, http.StatusConflict, "a case with this name already exists")
		return
	} else if !os.IsNotExist(err) {
		writeError(w, http.StatusInternalServerError, "could not inspect destination case")
		return
	}

	jobID, err := newImportJobID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create import job")
		return
	}
	job := &importJobState{
		job: importJobDTO{
			ID:         jobID,
			Status:     "queued",
			Phase:      "queued",
			CaseName:   caseName,
			FileName:   sourceNames[0],
			FileNames:  append([]string(nil), sourceNames...),
			FileCount:  len(sourceNames),
			TotalBytes: totalSourceBytes,
		},
		uploadDir:   uploadDir,
		sourcePaths: append([]string(nil), sourcePaths...),
		sourceNames: append([]string(nil), sourceNames...),
		caseDir:     caseDir,
		logTimezone: logTimezone,
		startedAt:   time.Now(),
	}
	h.jobsMu.Lock()
	if h.shutdownContext().Err() != nil {
		h.jobsMu.Unlock()
		writeError(w, http.StatusServiceUnavailable, uploadDiscardedOnShutdown)
		return
	}
	h.jobs[jobID] = job
	h.activeImportID = jobID
	// The job replaces the reservation in one critical section, so that
	// hasActiveImport sees one of them at every moment.
	h.uploadReserved = false
	reserved = false
	h.importWorkers.Add(1)
	h.jobsMu.Unlock()
	keepUpload = true

	go func() {
		defer h.importWorkers.Done()
		h.runImport(job)
	}()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(job.snapshot())
}

// uploadAdmissionConflict reports why no browser upload can be admitted now,
// or returns 0. The caller holds importAdmission.
func (h *caseHost) uploadAdmissionConflict() (int, string) {
	h.runtimeMu.RLock()
	hasRuntime := h.runtime != nil
	h.runtimeMu.RUnlock()
	if hasRuntime {
		return http.StatusConflict, "a case is already active"
	}
	if h.hasActiveImport() {
		return http.StatusConflict, "a case import is already running"
	}
	return 0, ""
}

// reserveUploadCase admits a browser upload for caseName before its files
// are received. It returns the status and message of a refusal, or 0 once
// the upload is reserved. The upload's import job replaces the reservation
// when it is registered; otherwise releaseUploadCase ends it.
func (h *caseHost) reserveUploadCase(caseName string) (int, string) {
	h.importAdmission.Lock()
	defer h.importAdmission.Unlock()
	if status, message := h.uploadAdmissionConflict(); status != 0 {
		return status, message
	}
	if h.reservesIngestionCase(caseName) {
		return http.StatusConflict, "this case name is reserved by the active network ingestion session"
	}
	caseDir, err := h.caseDirForName(caseName)
	if err != nil {
		return http.StatusBadRequest, err.Error()
	}
	if _, err := os.Lstat(caseDir); err == nil {
		return http.StatusConflict, "a case with this name already exists"
	} else if !os.IsNotExist(err) {
		return http.StatusInternalServerError, "could not inspect destination case"
	}
	h.jobsMu.Lock()
	h.uploadReserved = true
	h.jobsMu.Unlock()
	return 0, ""
}

func (h *caseHost) releaseUploadCase() {
	h.jobsMu.Lock()
	h.uploadReserved = false
	h.jobsMu.Unlock()
}

// copyUpload copies an uploaded file to its staging file. It reports a failed
// write, which the cases directory caused, apart from a failed read, which the
// client caused, so that a full disk is not reported as an interrupted upload.
func copyUpload(staging io.Writer, upload io.Reader) (written int64, writeErr, readErr error) {
	tracked := &stagingWriter{Writer: staging}
	written, err := io.CopyBuffer(tracked, upload, make([]byte, 1<<20))
	if tracked.err != nil {
		return written, tracked.err, nil
	}
	return written, nil, err
}

// stagingWriter keeps the first write error.
type stagingWriter struct {
	io.Writer
	err error
}

func (w *stagingWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err != nil && w.err == nil {
		w.err = err
	}
	return n, err
}

// uploadDiskFull answers an upload that the cases directory has no room for.
const uploadDiskFull = "not enough disk space in the cases directory to store the upload"

// writeUploadStorageError answers an upload that could not be stored in the
// cases directory. A full disk is named, since only the operator can fix it.
func (h *caseHost) writeUploadStorageError(w http.ResponseWriter, err error, message string) {
	log.Error().Err(err).Str("cases_dir", h.casesDir).Msg("Could not store a browser upload")
	if isDiskFull(err) {
		writeError(w, http.StatusInsufficientStorage, uploadDiskFull)
		return
	}
	writeError(w, http.StatusInternalServerError, message)
}

// uploadDiscardedOnShutdown answers an upload that a stopping service cut off.
const uploadDiscardedOnShutdown = "THOR Lens is stopping; the upload was discarded"

// interruptReadsOnShutdown makes reads of the request body fail once the
// service begins to stop, including a read that is waiting for the client. The
// returned function ends this and must be called before the handler returns,
// as the connection may serve another request afterwards.
func (h *caseHost) interruptReadsOnShutdown(w http.ResponseWriter) func() {
	controller := http.NewResponseController(w)
	var mu sync.Mutex
	handlerReturned := false
	stop := context.AfterFunc(h.shutdownContext(), func() {
		mu.Lock()
		defer mu.Unlock()
		if !handlerReturned {
			// A ResponseWriter without deadlines (httptest's) reads to the end.
			_ = controller.SetReadDeadline(time.Now())
		}
	})
	return func() {
		stop()
		mu.Lock()
		handlerReturned = true
		mu.Unlock()
	}
}

// writeUploadReadError answers an upload whose body could not be read. When
// the service is stopping, the stop is the reason.
func (h *caseHost) writeUploadReadError(w http.ResponseWriter, message string) {
	if h.shutdownContext().Err() != nil {
		writeError(w, http.StatusServiceUnavailable, uploadDiscardedOnShutdown)
		return
	}
	writeError(w, http.StatusBadRequest, message)
}

func validateUploadedSourceName(uploadedName string) (string, string, error) {
	sourceName := filepath.Base(strings.ReplaceAll(uploadedName, "\\", "/"))
	if sourceName == "" || sourceName == "." || sourceName == ".." ||
		!utf8.ValidString(sourceName) || strings.ContainsRune(sourceName, 0) {
		return "", "", fmt.Errorf("uploaded file name is invalid")
	}
	logicalName := importer.StripCompressionSuffix(sourceName)
	if logicalName == "" || logicalName == "." || logicalName == ".." {
		return "", "", fmt.Errorf("uploaded file name is invalid")
	}
	// Source provenance is a case-insensitive filename concept for the browser
	// importer. This also keeps admission behavior consistent across Linux,
	// macOS, and Windows filesystems.
	return sourceName, strings.ToLower(logicalName), nil
}

func readSetupField(reader io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxSetupFieldBytes+1))
	if err != nil {
		return "", fmt.Errorf("could not read form field")
	}
	if int64(len(data)) > maxSetupFieldBytes {
		return "", fmt.Errorf("form field is too large")
	}
	return string(data), nil
}

func newImportJobID() (string, error) {
	var bytes [12]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes[:]), nil
}

// hasActiveImport reports whether a browser upload is being received or an
// import has not finished.
func (h *caseHost) hasActiveImport() bool {
	h.jobsMu.RLock()
	uploading := h.uploadReserved
	h.jobsMu.RUnlock()
	return uploading || len(h.runningImports()) > 0
}

// runningImports returns the import jobs that have not finished.
func (h *caseHost) runningImports() []*importJobState {
	h.jobsMu.RLock()
	jobs := make([]*importJobState, 0, len(h.jobs))
	for _, job := range h.jobs {
		jobs = append(jobs, job)
	}
	h.jobsMu.RUnlock()
	running := jobs[:0]
	for _, job := range jobs {
		snapshot := job.snapshot()
		if snapshot.Status == "queued" || snapshot.Status == "importing" || snapshot.Status == "activating" {
			running = append(running, job)
		}
	}
	return running
}

func (h *caseHost) runImport(job *importJobState) {
	defer func() {
		if err := os.RemoveAll(job.uploadDir); err != nil {
			log.Warn().Err(err).Str("upload_dir", job.uploadDir).Msg("Could not remove completed upload staging directory")
		}
	}()

	job.update(func(current *importJobDTO) {
		current.Status = "importing"
		current.Phase = string(importer.ProgressPhaseStarting)
	})
	result, err := importer.Run(importer.Config{
		LogPaths:    append([]string(nil), job.sourcePaths...),
		CaseName:    job.job.CaseName,
		CaseDir:     job.caseDir,
		EventsDir:   filepath.Join(job.caseDir, "events"),
		Workers:     4,
		Replace:     false,
		LogTimezone: job.logTimezone,
		Progress: func(progress importer.Progress) {
			job.applyProgress(progress)
		},
	})
	if err != nil {
		job.update(func(current *importJobDTO) {
			current.Status = "failed"
			current.Phase = "failed"
			current.Error = fmt.Sprintf("import failed: %s", publicImportError(err, job))
		})
		log.Error().Err(err).Str("case", job.job.CaseName).Msg("Browser import failed")
		return
	}

	job.update(func(current *importJobDTO) {
		current.Status = "activating"
		current.Phase = "activating"
		current.CurrentFile = ""
		current.CurrentFileIndex = 0
		current.ProcessedBytes = current.TotalBytes
		current.InputLines = result.InputLines
		current.TimelineRows = result.TimelineRows
		current.SourceRecords = result.SourceRecords
		current.TimelineTimedRows = result.TimelineTimedRows
		current.ObservationOnlyRows = result.ObservationOnlyRows
		current.FullyUntimedRows = result.FullyUntimedRows
		current.AssessmentSourceRecords = result.AssessmentSourceRecords
		current.TimedAssessmentRecords = result.TimedAssessmentRecords
		current.DetectionBearingSourceRecords = result.DetectionBearingSourceRecords
		current.Diagnostics = result.Diagnostics
	})
	webResult := buildImportResult(result, time.Since(job.startedAt))

	if err := h.publishImportedCase(job, webResult); err != nil {
		log.Error().Err(err).Str("case", job.job.CaseName).Msg("Imported case could not be activated")
		return
	}
	log.Info().Str("case", job.job.CaseName).Dur("duration", time.Since(job.startedAt)).Msg("Browser import complete")
}

func publicImportError(err error, job *importJobState) string {
	message := err.Error()
	for index, sourcePath := range job.sourcePaths {
		displayName := "uploaded source file"
		if index < len(job.sourceNames) {
			displayName = job.sourceNames[index]
		}
		message = strings.ReplaceAll(message, sourcePath, displayName)
		message = strings.ReplaceAll(message, filepath.ToSlash(sourcePath), displayName)
	}
	if job.uploadDir != "" {
		message = strings.ReplaceAll(message, job.uploadDir, "upload staging directory")
		message = strings.ReplaceAll(message, filepath.ToSlash(job.uploadDir), "upload staging directory")
	}
	if job.caseDir != "" {
		stagePrefix := "." + filepath.Base(job.caseDir) + ".import-"
		stagePattern := regexp.MustCompile(regexp.QuoteMeta(stagePrefix) + `[A-Za-z0-9]+`)
		message = stagePattern.ReplaceAllString(message, "case import staging")

		caseRoot := filepath.Dir(job.caseDir)
		message = strings.ReplaceAll(message, caseRoot, "case storage")
		message = strings.ReplaceAll(message, filepath.ToSlash(caseRoot), "case storage")
	}
	return message
}

func (h *caseHost) publishImportedCase(job *importJobState, webResult *importResult) error {
	// Publishing a browser import is one launcher mutation. Holding the same
	// admission lock used by activation, close, upload admission, and removal
	// prevents another request from observing the impossible intermediate state
	// of a newly installed runtime whose import job already looks terminal.
	h.importAdmission.Lock()
	defer h.importAdmission.Unlock()

	if err := h.activateCase(job.caseDir); err != nil {
		job.update(func(current *importJobDTO) {
			current.Status = "failed"
			current.Phase = "activation_failed"
			current.Error = fmt.Sprintf("case was imported but could not be opened: %v", err)
			current.Result = webResult
		})
		return err
	}

	job.update(func(current *importJobDTO) {
		current.Status = "completed"
		current.Phase = "completed"
		current.Result = webResult
	})
	return nil
}

func buildImportResult(result *importer.Result, duration time.Duration) *importResult {
	counts := importer.CalculateOutcomeCounts(result)
	fileResults := make([]importFileResult, 0, len(result.FileResults))
	for _, file := range result.FileResults {
		fileResults = append(fileResults, importFileResult{
			FileName:                      filepath.Base(file.Path),
			Format:                        file.Format.String(),
			InputLines:                    file.InputLines,
			TimelineRows:                  file.TimelineRows,
			UntimedRows:                   file.UntimedRows,
			SourceRecords:                 file.SourceRecords,
			TimelineTimedRows:             file.TimelineTimedRows,
			ObservationOnlyRows:           file.ObservationOnlyRows,
			FullyUntimedRows:              file.FullyUntimedRows,
			AssessmentSourceRecords:       file.AssessmentSourceRecords,
			TimedAssessmentRecords:        file.TimedAssessmentRecords,
			DetectionBearingSourceRecords: file.DetectionBearingSourceRecords,
			Unparsed:                      file.FallbackLines,
		})
	}
	return &importResult{
		InputLines:                    result.InputLines,
		ImportedNormally:              counts.ImportedNormally,
		ImportedWithWarnings:          counts.ImportedWithWarnings,
		Unparsed:                      counts.Unparsed,
		Lost:                          counts.Lost,
		TimelineRows:                  result.TimelineRows,
		UntimedRows:                   result.UntimedRows,
		SourceRecords:                 result.SourceRecords,
		TimelineTimedRows:             result.TimelineTimedRows,
		ObservationOnlyRows:           result.ObservationOnlyRows,
		FullyUntimedRows:              result.FullyUntimedRows,
		AssessmentSourceRecords:       result.AssessmentSourceRecords,
		TimedAssessmentRecords:        result.TimedAssessmentRecords,
		DetectionBearingSourceRecords: result.DetectionBearingSourceRecords,
		Diagnostics:                   result.Diagnostics,
		DurationMS:                    duration.Milliseconds(),
		FileResults:                   fileResults,
	}
}

func (h *caseHost) handleGetImport(w http.ResponseWriter, r *http.Request) {
	job := h.importJob(r.PathValue("id"))
	if job == nil {
		writeError(w, http.StatusNotFound, "import job not found")
		return
	}
	writeJSON(w, job.snapshot())
}

func (h *caseHost) importJob(id string) *importJobState {
	h.jobsMu.RLock()
	defer h.jobsMu.RUnlock()
	return h.jobs[id]
}

type importDiagnosticPreview struct {
	SourceFile   string `json:"source_file"`
	Format       string `json:"format"`
	Line         int64  `json:"line"`
	Kind         string `json:"kind"`
	Error        string `json:"error"`
	Preserved    bool   `json:"preserved"`
	Fallback     bool   `json:"fallback"`
	EventID      string `json:"event_id,omitempty"`
	RawSHA256    string `json:"raw_sha256"`
	RawLine      string `json:"raw_line"`
	RawTruncated bool   `json:"raw_truncated,omitempty"`
}

type importDiagnosticsResponse struct {
	Items []importDiagnosticPreview `json:"items"`
	Total int64                     `json:"total"`
}

func (h *caseHost) handleImportDiagnostics(w http.ResponseWriter, r *http.Request) {
	job := h.importJob(r.PathValue("id"))
	if job == nil {
		writeError(w, http.StatusNotFound, "import job not found")
		return
	}
	snapshot := job.snapshot()
	if snapshot.Status == "queued" || snapshot.Status == "importing" || snapshot.Status == "activating" {
		writeError(w, http.StatusConflict, "import diagnostics are available after the import finishes")
		return
	}
	limit := 100
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > maxDiagnosticPreview {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", maxDiagnosticPreview))
			return
		}
		limit = parsed
	}

	response := importDiagnosticsResponse{
		Items: make([]importDiagnosticPreview, 0),
		Total: snapshot.Diagnostics,
	}
	if snapshot.Diagnostics == 0 {
		writeJSON(w, response)
		return
	}
	reportPath := filepath.Join(job.caseDir, "import_diagnostics.jsonl")
	file, err := os.Open(reportPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, response)
			return
		}
		writeError(w, http.StatusInternalServerError, "could not read import diagnostics")
		return
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	for len(response.Items) < limit {
		var record importer.ImportDiagnosticRecord
		if err := decoder.Decode(&record); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			writeError(w, http.StatusInternalServerError, "could not parse import diagnostics")
			return
		}
		rawLine := record.RawLine
		rawTruncated := false
		if len(rawLine) > maxRawDiagnosticPreview {
			rawLine = rawLine[:maxRawDiagnosticPreview]
			rawTruncated = true
		}
		response.Items = append(response.Items, importDiagnosticPreview{
			SourceFile:   filepath.Base(record.SourceFile),
			Format:       record.Format,
			Line:         record.Line,
			Kind:         record.Kind,
			Error:        record.Error,
			Preserved:    record.Preserved,
			Fallback:     record.Fallback,
			EventID:      record.EventID,
			RawSHA256:    record.RawSHA256,
			RawLine:      rawLine,
			RawTruncated: rawTruncated,
		})
	}
	writeJSON(w, response)
}

func requireSetupRequest(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get(setupRequestHeader) != "1" {
		writeError(w, http.StatusForbidden, "missing setup request header")
		return false
	}
	return true
}
