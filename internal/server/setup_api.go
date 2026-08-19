package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

const (
	setupRequestHeader            = "X-THOR-Lens-Request"
	maxSetupFieldBytes      int64 = 4 << 10
	maxDiagnosticPreview          = 500
	maxRawDiagnosticPreview       = 8 << 10
)

type caseSummary struct {
	Name         string    `json:"name"`
	ImportTime   time.Time `json:"import_time,omitempty"`
	InputLines   int64     `json:"input_lines,omitempty"`
	TimelineRows int64     `json:"timeline_rows,omitempty"`
	SourceFiles  []string  `json:"source_files,omitempty"`
}

type serverAppState struct {
	Mode         string        `json:"mode"`
	ActiveCase   *caseSummary  `json:"active_case,omitempty"`
	ActiveImport *importJobDTO `json:"active_import,omitempty"`
}

type importJobDTO struct {
	ID             string        `json:"id"`
	Status         string        `json:"status"`
	Phase          string        `json:"phase"`
	CaseName       string        `json:"case_name"`
	FileName       string        `json:"file_name"`
	TotalBytes     int64         `json:"total_bytes"`
	ProcessedBytes int64         `json:"processed_bytes"`
	InputLines     int64         `json:"input_lines"`
	TimelineRows   int64         `json:"timeline_rows"`
	Diagnostics    int64         `json:"diagnostics"`
	Error          string        `json:"error,omitempty"`
	Result         *importResult `json:"result,omitempty"`
}

type importResult struct {
	InputLines           int64              `json:"input_lines"`
	ImportedNormally     int64              `json:"imported_normally"`
	ImportedWithWarnings int64              `json:"imported_with_warnings"`
	Unparsed             int64              `json:"unparsed"`
	Lost                 int64              `json:"lost"`
	TimelineRows         int64              `json:"timeline_rows"`
	UntimedRows          int64              `json:"untimed_rows"`
	Diagnostics          int64              `json:"diagnostics"`
	DurationMS           int64              `json:"duration_ms"`
	FileResults          []importFileResult `json:"file_results"`
}

type importFileResult struct {
	FileName     string `json:"file_name"`
	Format       string `json:"format"`
	InputLines   int64  `json:"input_lines"`
	TimelineRows int64  `json:"timeline_rows"`
	UntimedRows  int64  `json:"untimed_rows"`
	Unparsed     int64  `json:"unparsed"`
}

type importJobState struct {
	mu sync.RWMutex

	job         importJobDTO
	uploadDir   string
	sourcePath  string
	caseDir     string
	logTimezone string
	startedAt   time.Time
}

func (s *importJobState) snapshot() importJobDTO {
	s.mu.RLock()
	defer s.mu.RUnlock()
	copy := s.job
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

func (h *caseHost) handleAppState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, h.appState())
}

func (h *caseHost) appState() serverAppState {
	state := serverAppState{Mode: "setup"}

	h.runtimeMu.RLock()
	if h.runtime != nil {
		state.Mode = "ready"
		summary := summaryFromMeta(filepath.Base(h.runtime.caseDir), h.runtime.meta)
		state.ActiveCase = &summary
	}
	h.runtimeMu.RUnlock()

	h.jobsMu.RLock()
	activeImport := h.jobs[h.activeImportID]
	h.jobsMu.RUnlock()
	if activeImport != nil {
		snapshot := activeImport.snapshot()
		state.ActiveImport = &snapshot
	}
	return state
}

func (h *caseHost) handleListCases(w http.ResponseWriter, _ *http.Request) {
	cases, err := h.listCases()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, cases)
}

func (h *caseHost) listCases() ([]caseSummary, error) {
	entries, err := os.ReadDir(h.casesDir)
	if err != nil {
		return nil, fmt.Errorf("read cases directory: %w", err)
	}
	cases := make([]caseSummary, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if err := validateCaseName(entry.Name()); err != nil {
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
		cases = append(cases, summaryFromMeta(entry.Name(), meta))
	}
	sort.Slice(cases, func(i, j int) bool {
		if cases[i].ImportTime.Equal(cases[j].ImportTime) {
			return cases[i].Name < cases[j].Name
		}
		return cases[i].ImportTime.After(cases[j].ImportTime)
	})
	return cases, nil
}

func summaryFromMeta(directoryName string, meta *timeline.CaseMeta) caseSummary {
	return caseSummary{
		// The directory name is the stable launcher identifier. Metadata can be
		// older than a manually renamed case directory.
		Name:         directoryName,
		ImportTime:   meta.ImportTime,
		InputLines:   meta.InputLines,
		TimelineRows: meta.TimelineRows,
		SourceFiles:  append([]string(nil), meta.SourceFiles...),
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

	h.importAdmission.Lock()
	defer h.importAdmission.Unlock()

	h.runtimeMu.RLock()
	hasRuntime := h.runtime != nil
	h.runtimeMu.RUnlock()
	if hasRuntime {
		writeError(w, http.StatusConflict, "a case is already active")
		return
	}
	if h.hasActiveImport() {
		writeError(w, http.StatusConflict, "a case import is already running")
		return
	}

	multipartReader, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "request must be multipart form data")
		return
	}

	uploadRoot := filepath.Join(h.casesDir, ".uploads")
	if err := os.MkdirAll(uploadRoot, 0o700); err != nil {
		writeError(w, http.StatusInternalServerError, "could not create upload directory")
		return
	}
	uploadDir, err := os.MkdirTemp(uploadRoot, "upload-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create upload staging directory")
		return
	}
	keepUpload := false
	defer func() {
		if !keepUpload {
			_ = os.RemoveAll(uploadDir)
		}
	}()

	var caseName, logTimezone, sourcePath, sourceName string
	var sourceBytes int64
	for {
		part, nextErr := multipartReader.NextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			writeError(w, http.StatusBadRequest, "could not read multipart upload")
			return
		}

		fieldName := part.FormName()
		if fieldName == "file" && part.FileName() != "" {
			if sourcePath != "" {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, "only one source file can be imported at a time")
				return
			}
			sourceName = filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
			if sourceName == "" || sourceName == "." || !utf8.ValidString(sourceName) || strings.ContainsRune(sourceName, 0) {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, "uploaded file name is invalid")
				return
			}
			sourcePath = filepath.Join(uploadDir, sourceName)
			output, createErr := os.OpenFile(sourcePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if createErr != nil {
				_ = part.Close()
				writeError(w, http.StatusInternalServerError, "could not stage uploaded file")
				return
			}
			sourceBytes, err = io.CopyBuffer(output, part, make([]byte, 1<<20))
			closeErr := output.Close()
			_ = part.Close()
			if err != nil || closeErr != nil {
				writeError(w, http.StatusBadRequest, "upload was interrupted before the file was complete")
				return
			}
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
			caseName = value
		case "log_timezone":
			logTimezone = value
		}
	}

	caseName = strings.TrimSpace(caseName)
	if err := validateCaseName(caseName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if sourcePath == "" {
		writeError(w, http.StatusBadRequest, "source file is required")
		return
	}
	if sourceBytes == 0 {
		writeError(w, http.StatusBadRequest, "source file is empty")
		return
	}
	if strings.TrimSpace(logTimezone) == "" {
		logTimezone = importer.DefaultLogTimezone
	}
	if _, err := time.LoadLocation(logTimezone); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid log timezone %q", logTimezone))
		return
	}

	caseDir, err := h.caseDirForName(caseName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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
			FileName:   sourceName,
			TotalBytes: sourceBytes,
		},
		uploadDir:   uploadDir,
		sourcePath:  sourcePath,
		caseDir:     caseDir,
		logTimezone: logTimezone,
		startedAt:   time.Now(),
	}
	h.jobsMu.Lock()
	h.jobs[jobID] = job
	h.activeImportID = jobID
	h.jobsMu.Unlock()
	keepUpload = true

	go h.runImport(job)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(job.snapshot())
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

func (h *caseHost) hasActiveImport() bool {
	h.jobsMu.RLock()
	job := h.jobs[h.activeImportID]
	h.jobsMu.RUnlock()
	if job == nil {
		return false
	}
	snapshot := job.snapshot()
	return snapshot.Status == "queued" || snapshot.Status == "importing" || snapshot.Status == "activating"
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
		LogPaths:    []string{job.sourcePath},
		CaseName:    job.job.CaseName,
		CaseDir:     job.caseDir,
		EventsDir:   filepath.Join(job.caseDir, "events"),
		Workers:     4,
		Replace:     false,
		LogTimezone: job.logTimezone,
		Progress: func(progress importer.Progress) {
			job.update(func(current *importJobDTO) {
				current.Phase = string(progress.Phase)
				current.ProcessedBytes = progress.ProcessedBytes
				if progress.TotalBytes > 0 {
					current.TotalBytes = progress.TotalBytes
				}
				current.InputLines = progress.InputLines
				current.TimelineRows = progress.TimelineRows
				current.Diagnostics = progress.Diagnostics
			})
		},
	})
	if err != nil {
		job.update(func(current *importJobDTO) {
			current.Status = "failed"
			current.Phase = "failed"
			current.Error = fmt.Sprintf("import failed: %v", err)
		})
		log.Error().Err(err).Str("case", job.job.CaseName).Msg("Browser import failed")
		return
	}

	job.update(func(current *importJobDTO) {
		current.Status = "activating"
		current.Phase = "activating"
		current.ProcessedBytes = current.TotalBytes
		current.InputLines = result.InputLines
		current.TimelineRows = result.TimelineRows
		current.Diagnostics = result.Diagnostics
	})
	webResult := buildImportResult(result, time.Since(job.startedAt))
	if err := h.activateCase(job.caseDir); err != nil {
		job.update(func(current *importJobDTO) {
			current.Status = "failed"
			current.Phase = "activation_failed"
			current.Error = fmt.Sprintf("case was imported but could not be opened: %v", err)
			current.Result = webResult
		})
		log.Error().Err(err).Str("case", job.job.CaseName).Msg("Imported case could not be activated")
		return
	}

	job.update(func(current *importJobDTO) {
		current.Status = "completed"
		current.Phase = "completed"
		current.Result = webResult
	})
	log.Info().Str("case", job.job.CaseName).Dur("duration", time.Since(job.startedAt)).Msg("Browser import complete")
}

func buildImportResult(result *importer.Result, duration time.Duration) *importResult {
	counts := importer.CalculateOutcomeCounts(result)
	fileResults := make([]importFileResult, 0, len(result.FileResults))
	for _, file := range result.FileResults {
		fileResults = append(fileResults, importFileResult{
			FileName:     filepath.Base(file.Path),
			Format:       file.Format.String(),
			InputLines:   file.InputLines,
			TimelineRows: file.TimelineRows,
			UntimedRows:  file.UntimedRows,
			Unparsed:     file.FallbackLines,
		})
	}
	return &importResult{
		InputLines:           result.InputLines,
		ImportedNormally:     counts.ImportedNormally,
		ImportedWithWarnings: counts.ImportedWithWarnings,
		Unparsed:             counts.Unparsed,
		Lost:                 counts.Lost,
		TimelineRows:         result.TimelineRows,
		UntimedRows:          result.UntimedRows,
		Diagnostics:          result.Diagnostics,
		DurationMS:           duration.Milliseconds(),
		FileResults:          fileResults,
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
