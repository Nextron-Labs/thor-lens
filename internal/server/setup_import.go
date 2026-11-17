package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/NextronSystems/thor-lens/internal/filelock"
	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
)

type importJobDTO struct {
	ID               string   `json:"id"`
	Status           string   `json:"status"`
	Phase            string   `json:"phase"`
	CaseName         string   `json:"case_name"`
	FileName         string   `json:"file_name"`
	FileNames        []string `json:"file_names"`
	FileCount        int      `json:"file_count"`
	CurrentFile      string   `json:"current_file,omitempty"`
	CurrentFileIndex int      `json:"current_file_index,omitempty"`
	TotalBytes       int64    `json:"total_bytes"`
	ProcessedBytes   int64    `json:"processed_bytes"`
	InputLines       int64    `json:"input_lines"`
	TimelineRows     int64    `json:"timeline_rows"`
	sourceCounts
	Diagnostics int64         `json:"diagnostics"`
	Error       string        `json:"error,omitempty"`
	Result      *importResult `json:"result,omitempty"`
	// CancelRequested is set once the import was asked to cancel. It may
	// still complete: a cancel that arrives after its case was published
	// changes nothing.
	CancelRequested bool `json:"cancel_requested,omitempty"`
}

type importResult struct {
	InputLines           int64 `json:"input_lines"`
	ImportedNormally     int64 `json:"imported_normally"`
	ImportedWithWarnings int64 `json:"imported_with_warnings"`
	Unparsed             int64 `json:"unparsed"`
	Lost                 int64 `json:"lost"`
	TimelineRows         int64 `json:"timeline_rows"`
	UntimedRows          int64 `json:"untimed_rows"`
	sourceCounts
	Diagnostics int64              `json:"diagnostics"`
	DurationMS  int64              `json:"duration_ms"`
	FileResults []importFileResult `json:"file_results"`
}

type importFileResult struct {
	FileName     string `json:"file_name"`
	Format       string `json:"format"`
	InputLines   int64  `json:"input_lines"`
	TimelineRows int64  `json:"timeline_rows"`
	UntimedRows  int64  `json:"untimed_rows"`
	sourceCounts
	Unparsed int64 `json:"unparsed"`
}

// sourceCounts are the source-record counts that an import job, its result
// and its file results report under the same keys. Each embeds them right
// after its timeline row counts, which keeps every key of its encoding in
// place. A case summary omits zero counts and declares its own.
type sourceCounts struct {
	SourceRecords                 int64 `json:"source_records"`
	TimelineTimedRows             int64 `json:"timeline_timed_rows"`
	ObservationOnlyRows           int64 `json:"observation_only_rows"`
	FullyUntimedRows              int64 `json:"fully_untimed_rows"`
	AssessmentSourceRecords       int64 `json:"assessment_source_records"`
	TimedAssessmentRecords        int64 `json:"timed_assessment_records"`
	DetectionBearingSourceRecords int64 `json:"detection_bearing_source_records"`
}

func countersSourceCounts(counters importer.Counters) sourceCounts {
	return sourceCounts{
		SourceRecords:                 counters.SourceRecords,
		TimelineTimedRows:             counters.TimelineTimedRows,
		ObservationOnlyRows:           counters.ObservationOnlyRows,
		FullyUntimedRows:              counters.FullyUntimedRows,
		AssessmentSourceRecords:       counters.AssessmentSourceRecords,
		TimedAssessmentRecords:        counters.TimedAssessmentRecords,
		DetectionBearingSourceRecords: counters.DetectionBearingSourceRecords,
	}
}

func progressSourceCounts(progress importer.Progress) sourceCounts {
	return sourceCounts{
		SourceRecords:                 progress.SourceRecords,
		TimelineTimedRows:             progress.TimelineTimedRows,
		ObservationOnlyRows:           progress.ObservationOnlyRows,
		FullyUntimedRows:              progress.FullyUntimedRows,
		AssessmentSourceRecords:       progress.AssessmentSourceRecords,
		TimedAssessmentRecords:        progress.TimedAssessmentRecords,
		DetectionBearingSourceRecords: progress.DetectionBearingSourceRecords,
	}
}

type importJobState struct {
	mu sync.RWMutex

	job       importJobDTO
	uploadDir string
	// uploadLock is the staging lock of uploadDir (importer.LockStaging),
	// which the job holds until it removes the upload.
	uploadLock  *filelock.Lock
	sourcePaths []string
	sourceNames []string
	caseDir     string
	logTimezone string
	startedAt   time.Time

	// ctx stops the importer. requestCancel calls cancel, and it also ends
	// once the service begins to stop.
	ctx    context.Context
	cancel context.CancelFunc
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

// requestCancel cancels an import that has not yet created its case. It
// returns the status of the answer and, for a refusal, its message.
func (s *importJobState) requestCancel() (int, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.job.Status {
	case "queued", "importing":
		if !s.job.CancelRequested {
			s.job.CancelRequested = true
			if s.cancel != nil {
				s.cancel()
			}
			log.Info().Str("case", s.job.CaseName).Str("phase", s.job.Phase).Msg("Browser import cancel requested")
		}
		return http.StatusAccepted, ""
	case "cancelled":
		return http.StatusOK, ""
	case "activating", "completed":
		return http.StatusConflict, "the import has already created its case"
	default:
		return http.StatusConflict, "the import has already failed"
	}
}

func (s *importJobState) cancelRequested() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.job.CancelRequested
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
		current.sourceCounts = progressSourceCounts(progress)
		current.Diagnostics = progress.Diagnostics
	})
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

	upload := &uploadedImport{host: h, logicalNames: make(map[string]string)}
	defer upload.cleanup()
	if apiErr := upload.receive(multipartReader); apiErr != nil {
		apiErr.write(w)
		return
	}

	// Decide again under admission. The reservation kept this process from
	// activating a case or creating this one while the files arrived, but
	// another process that shares the cases directory may have created it.
	h.importAdmission.Lock()
	defer h.importAdmission.Unlock()
	job, apiErr := h.registerImportJob(upload)
	if apiErr != nil {
		apiErr.write(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(job.snapshot())
}

// uploadedImport is a browser upload as receive reads it: its form fields and
// the source files staged in its upload directory.
type uploadedImport struct {
	host *caseHost

	caseName    string
	caseDir     string
	logTimezone string
	// uploadDir is created when the first source file arrives, and
	// uploadLock, its staging lock, taken then.
	uploadDir   string
	uploadLock  *filelock.Lock
	sourcePaths []string
	sourceNames []string
	totalBytes  int64
	// logicalNames maps the logical source name of each staged file to the
	// file's name.
	logicalNames map[string]string

	// reserved is set once the case_name field is accepted: the upload then
	// holds the host's upload reservation until its import job replaces it.
	reserved bool
	// registered is set once an import job owns the staged files.
	registered bool
}

// receive reads the multipart form of the upload: case_name, which must come
// before the source files, the source files, which it stages, and
// log_timezone.
//
// A refused part is not read to its end: the refusal is sent at once, not
// after a large file has arrived. net/http then reads at most 256 KB of the
// rest of the body and closes the connection if more is left.
func (u *uploadedImport) receive(form *multipart.Reader) *apiError {
	for {
		part, err := form.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return u.host.uploadReadError("could not read multipart upload")
		}
		var apiErr *apiError
		if part.FormName() == "file" && part.FileName() != "" {
			apiErr = u.stageFile(part)
		} else {
			apiErr = u.receiveField(part)
		}
		if apiErr != nil {
			return apiErr
		}
	}

	if err := timeline.ValidateCaseName(u.caseName); err != nil {
		return badRequest(err.Error())
	}
	if len(u.sourcePaths) == 0 {
		return badRequest("at least one source file is required")
	}
	if strings.TrimSpace(u.logTimezone) == "" {
		u.logTimezone = importer.DefaultLogTimezone
	}
	caseDir, err := u.host.caseDirForName(u.caseName)
	if err != nil {
		return badRequest(err.Error())
	}
	u.caseDir = caseDir
	return nil
}

// receiveField reads a form field. Fields other than case_name and
// log_timezone are ignored.
func (u *uploadedImport) receiveField(part *multipart.Part) *apiError {
	value, err := readSetupField(part)
	if errors.Is(err, errSetupFieldTooLarge) {
		return badRequest(err.Error())
	}
	if err != nil {
		// The client or a stop cut the field off.
		return u.host.uploadReadError(err.Error())
	}
	switch part.FormName() {
	case "case_name":
		if u.reserved {
			return badRequest("case_name must be provided exactly once")
		}
		u.caseName = strings.TrimSpace(value)
		if err := timeline.ValidateNewCaseName(u.caseName); err != nil {
			return badRequest(err.Error())
		}
		// The files follow this field: decide before any of them arrives.
		if status, message := u.host.reserveUploadCase(u.caseName); status != 0 {
			return &apiError{status: status, msg: message}
		}
		u.reserved = true
	case "log_timezone":
		if strings.TrimSpace(value) != "" {
			if _, err := time.LoadLocation(value); err != nil {
				return badRequest(fmt.Sprintf("invalid log timezone %q", value))
			}
		}
		u.logTimezone = value
	}
	return nil
}

// stageFile copies a source file into the upload directory, which it creates
// for the first file.
func (u *uploadedImport) stageFile(part *multipart.Part) *apiError {
	if !u.reserved {
		return badRequest("case_name must be provided before source files")
	}
	if len(u.sourcePaths) >= maxSetupImportFiles {
		return badRequest(fmt.Sprintf("at most %d source files can be imported at a time", maxSetupImportFiles))
	}
	sourceName, logicalName, err := validateUploadedSourceName(part.FileName())
	if err != nil {
		return badRequest(err.Error())
	}
	if previous, exists := u.logicalNames[logicalName]; exists {
		return badRequest(fmt.Sprintf(
			"source files %q and %q refer to the same logical source; use unique file names and upload only one plain, gzip, or Zstandard copy",
			previous,
			sourceName,
		))
	}

	if u.uploadDir == "" {
		uploadRoot := filepath.Join(u.host.casesDir, uploadStagingDir)
		if err := os.MkdirAll(uploadRoot, 0o700); err != nil {
			return u.host.uploadStorageError(err, "could not create upload directory")
		}
		uploadDir, err := os.MkdirTemp(uploadRoot, uploadStagingPattern)
		if err != nil {
			return u.host.uploadStorageError(err, "could not create upload staging directory")
		}
		u.uploadDir = uploadDir
		u.uploadLock = importer.LockStaging(uploadDir)
	}

	sourcePath := filepath.Join(u.uploadDir, sourceName)
	output, err := os.OpenFile(sourcePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return u.host.uploadStorageError(err, "could not stage uploaded file")
	}
	sourceBytes, writeErr, readErr := copyUpload(output, part)
	writeErr = errors.Join(writeErr, output.Close())
	if writeErr != nil {
		return u.host.uploadStorageError(writeErr, "could not stage uploaded file")
	}
	if readErr != nil {
		return u.host.uploadReadError("upload was interrupted before the file was complete")
	}
	if sourceBytes == 0 {
		return badRequest(fmt.Sprintf("source file %q is empty", sourceName))
	}
	if u.totalBytes > int64(^uint64(0)>>1)-sourceBytes {
		return badRequest("combined source files are too large")
	}
	u.totalBytes += sourceBytes
	u.sourcePaths = append(u.sourcePaths, sourcePath)
	u.sourceNames = append(u.sourceNames, sourceName)
	u.logicalNames[logicalName] = sourceName
	return nil
}

// cleanup removes the staged files and then ends the upload's reservation,
// unless an import job took them over.
func (u *uploadedImport) cleanup() {
	if !u.registered && u.uploadDir != "" {
		_ = u.uploadLock.Close()
		_ = os.RemoveAll(u.uploadDir)
	}
	if u.reserved {
		u.host.releaseUploadCase()
	}
}

// registerImportJob registers the import of a received upload and starts it.
// The job takes over the upload's staged files and its reservation. The
// caller holds importAdmission.
func (h *caseHost) registerImportJob(upload *uploadedImport) (*importJobState, *apiError) {
	h.runtimeMu.RLock()
	hasRuntime := h.runtime != nil
	h.runtimeMu.RUnlock()
	if hasRuntime {
		return nil, &apiError{status: http.StatusConflict, msg: "a case is already active"}
	}
	if _, err := os.Lstat(upload.caseDir); err == nil {
		return nil, &apiError{status: http.StatusConflict, msg: "a case with this name already exists"}
	} else if !os.IsNotExist(err) {
		log.Error().Err(err).Msg("Could not inspect the destination case of a browser import")
		return nil, internalError("could not inspect destination case")
	}

	jobID, err := newImportJobID()
	if err != nil {
		log.Error().Err(err).Msg("Could not create a browser import job")
		return nil, internalError("could not create import job")
	}
	ctx, cancel := context.WithCancel(h.shutdownContext())
	job := &importJobState{
		job: importJobDTO{
			ID:         jobID,
			Status:     "queued",
			Phase:      "queued",
			CaseName:   upload.caseName,
			FileName:   upload.sourceNames[0],
			FileNames:  append([]string(nil), upload.sourceNames...),
			FileCount:  len(upload.sourceNames),
			TotalBytes: upload.totalBytes,
		},
		uploadDir:   upload.uploadDir,
		uploadLock:  upload.uploadLock,
		sourcePaths: append([]string(nil), upload.sourcePaths...),
		sourceNames: append([]string(nil), upload.sourceNames...),
		caseDir:     upload.caseDir,
		logTimezone: upload.logTimezone,
		startedAt:   time.Now(),
		ctx:         ctx,
		cancel:      cancel,
	}
	h.jobsMu.Lock()
	if h.shutdownContext().Err() != nil {
		h.jobsMu.Unlock()
		return nil, &apiError{status: http.StatusServiceUnavailable, msg: uploadDiscardedOnShutdown}
	}
	h.jobs[jobID] = job
	h.activeImportID = jobID
	// The job replaces the reservation in one critical section, so that
	// hasActiveImport sees one of them at every moment.
	h.uploadReserved = false
	upload.reserved = false
	h.importWorkers.Add(1)
	h.jobsMu.Unlock()
	upload.registered = true

	go func() {
		defer h.importWorkers.Done()
		h.runImportGuarded(job)
	}()
	return job, nil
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
		log.Error().Err(err).Msg("Could not inspect the destination case of a browser upload")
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

// uploadStorageError answers an upload that could not be stored in the cases
// directory. A full disk is named, since only the operator can fix it.
func (h *caseHost) uploadStorageError(err error, message string) *apiError {
	log.Error().Err(err).Str("cases_dir", h.casesDir).Msg("Could not store a browser upload")
	if isDiskFull(err) {
		return &apiError{status: http.StatusInsufficientStorage, msg: uploadDiskFull}
	}
	return internalError(message)
}

// uploadDiscardedOnShutdown answers an upload that a stopping service cut off.
const uploadDiscardedOnShutdown = "THOR Lens is stopping; the upload was discarded"

// importDiscardedOnShutdown is the error of an import that a stopping service
// cancelled.
const importDiscardedOnShutdown = "THOR Lens is stopping; the import was discarded and created no case"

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

// uploadReadError answers an upload whose body could not be read. When the
// service is stopping, the stop is the reason.
func (h *caseHost) uploadReadError(message string) *apiError {
	if h.shutdownContext().Err() != nil {
		return &apiError{status: http.StatusServiceUnavailable, msg: uploadDiscardedOnShutdown}
	}
	return badRequest(message)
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

// errSetupFieldTooLarge refuses a form field of more than maxSetupFieldBytes.
var errSetupFieldTooLarge = errors.New("form field is too large")

func readSetupField(reader io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxSetupFieldBytes+1))
	if err != nil {
		return "", fmt.Errorf("could not read form field")
	}
	if int64(len(data)) > maxSetupFieldBytes {
		return "", errSetupFieldTooLarge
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
	defer job.cancel()
	defer func() {
		_ = job.uploadLock.Close()
		if err := os.RemoveAll(job.uploadDir); err != nil {
			log.Warn().Err(err).Str("upload_dir", job.uploadDir).Msg("Could not remove completed upload staging directory")
		}
	}()

	job.update(func(current *importJobDTO) {
		current.Status = "importing"
		current.Phase = string(importer.ProgressPhaseStarting)
	})
	result, err := h.runImporter(importer.Config{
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
		Context: job.ctx,
	})
	// An import that fails after a cancel created no case either, so it ends
	// as cancelled whatever stopped it.
	if err != nil && job.cancelRequested() {
		job.update(func(current *importJobDTO) {
			current.Status = "cancelled"
			current.Phase = "cancelled"
			current.CurrentFile = ""
			current.CurrentFileIndex = 0
		})
		log.Info().Err(err).Str("case", job.job.CaseName).Msg("Browser import cancelled; no case was created")
		return
	}
	// The same goes for a stop, but nobody asked for it, so the job says why
	// it ended if a poll still reaches the service.
	if err != nil && h.shutdownContext().Err() != nil {
		job.update(func(current *importJobDTO) {
			current.Status = "failed"
			current.Phase = "failed"
			current.Error = importDiscardedOnShutdown
		})
		log.Warn().Err(err).Str("case", job.job.CaseName).
			Msg("Browser import interrupted by shutdown; the case was not created and has to be imported again")
		return
	}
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
		current.sourceCounts = countersSourceCounts(result.Counters)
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

	// A stop that came after the importer's last check does not undo the case.
	// There is no use in opening it, though, which could outlast the grace of
	// the stop: the next start lists it.
	if h.shutdownContext().Err() != nil {
		log.Info().Str("case", job.job.CaseName).
			Msg("Browser import published its case as the service stopped; it can be opened from the case list after the next start")
	} else if err := h.activateCase(job.caseDir); err != nil {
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
			FileName:     filepath.Base(file.Path),
			Format:       file.Format.String(),
			InputLines:   file.InputLines,
			TimelineRows: file.TimelineRows,
			UntimedRows:  file.UntimedRows,
			sourceCounts: countersSourceCounts(file.Counters),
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
		sourceCounts:         countersSourceCounts(result.Counters),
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

// handleCancelImport cancels a running import and answers 202 with the job,
// still running: it ends as cancelled once the importer has stopped and
// removed its staging, or as completed if it published its case before it saw
// the cancel. A job that is already cancelled is answered with 200.
func (h *caseHost) handleCancelImport(w http.ResponseWriter, r *http.Request) {
	if !requireSetupRequest(w, r) {
		return
	}
	job := h.importJob(r.PathValue("id"))
	if job == nil {
		writeError(w, http.StatusNotFound, "import job not found")
		return
	}
	status, refusal := job.requestCancel()
	if refusal != "" {
		writeError(w, status, refusal)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(job.snapshot())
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
		writeInternalError(w, r, "could not read import diagnostics", err)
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
			writeInternalError(w, r, "could not parse import diagnostics", err)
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
