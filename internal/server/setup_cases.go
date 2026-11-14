package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/rs/zerolog/log"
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
	// LastOpened is when a service last opened the case, from the case lock
	// (see caseLastOpened). Only the case list sends it.
	LastOpened *time.Time `json:"last_opened,omitempty"`
}

type caseRemovalToken struct {
	Name      string
	Info      os.FileInfo
	CreatedAt time.Time
	ExpiresAt time.Time
}

func (h *caseHost) handleListCases(w http.ResponseWriter, r *http.Request) {
	lists, err := requestedIngestionLists(r, caseListIngestionLists)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cases, err := h.listCasesWithLists(lists)
	if err != nil {
		writeInternalError(w, r, "could not open cases directory", err)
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
	// On Windows os.Stat and os.Lstat keep only the path and read the file's
	// identity when os.SameFile first compares the result: by then the path
	// can name a case that replaced the listed one. Read it now.
	_ = os.SameFile(info, info)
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
		summary.LastOpened = caseLastOpened(caseDir)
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

// caseLastOpened returns when a service last opened the case in caseDir, or
// nil when no service that locks cases has opened it. Every service writes its
// owner into the case lock when it opens the case (see lockCase), so the lock
// file's modification time is that moment. It costs one Lstat and writes
// nothing. A replacing import, which locks the case it replaces, and an open
// that fails after taking the lock also count.
func caseLastOpened(caseDir string) *time.Time {
	info, err := os.Lstat(filepath.Join(caseDir, caseLockFileName))
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	opened := info.ModTime().UTC()
	return &opened
}

func summaryFromMeta(directoryName string, meta *timeline.CaseMeta, lists ingestionLists) caseSummary {
	normalized := meta.NormalizedSourceCounts()
	summary := caseSummary{
		// The directory name is the stable launcher identifier. Metadata can be
		// older than a manually renamed case directory.
		Name:                          directoryName,
		ImportTime:                    meta.ImportTime,
		InputLines:                    meta.InputLines,
		TimelineRows:                  meta.TimelineRows,
		SourceRecords:                 normalized.SourceRecords,
		TimelineTimedRows:             normalized.TimelineTimedRows,
		ObservationOnlyRows:           meta.ObservationOnlyRows,
		FullyUntimedRows:              normalized.FullyUntimedRows,
		AssessmentSourceRecords:       meta.AssessmentSourceRecords,
		TimedAssessmentRecords:        meta.TimedAssessmentRecords,
		DetectionBearingSourceRecords: meta.DetectionBearingSourceRecords,
		Ingestion:                     lists.apply(meta.Ingestion),
	}
	if lists.sourceFiles {
		summary.SourceFiles = append([]string(nil), meta.SourceFiles...)
	}
	if lists.hostnames {
		summary.Hostnames = append([]string(nil), meta.Hostnames...)
	}
	return summary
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
	if os.IsNotExist(err) {
		// Windows also reports a missing path when a file stands where the
		// cases directory belongs; other systems say "not a directory".
		if casesInfo, casesErr := os.Stat(h.casesDir); casesErr == nil && !casesInfo.IsDir() {
			err = fmt.Errorf("lstat %s: %s is not a directory", caseDir, h.casesDir)
		}
	}
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "case not found")
			return
		}
		writeInternalError(w, r, "could not inspect case", err)
		return
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		writeError(w, http.StatusBadRequest, "case is not a regular case directory")
		return
	}
	// The case list leaves out a directory without case metadata: it is not a
	// case, so it is not found, as a missing directory is.
	if _, err := os.Lstat(filepath.Join(caseDir, "meta.json")); os.IsNotExist(err) {
		writeError(w, http.StatusNotFound, "case not found")
		return
	}
	if err := h.activateCase(caseDir); err != nil {
		var openElsewhere *caseOpenElsewhereError
		if errors.As(err, &openElsewhere) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeInternalError(w, r, "could not open case "+name, err)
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
		writeError(w, http.StatusPreconditionRequired, "closing a case requires its current activation identity; refresh the service state and confirm again")
		return
	}
	if expectedActivationID != runtime.activationID {
		writeError(w, http.StatusPreconditionFailed, "the current case changed after confirmation; refresh the service state and confirm again")
		return
	}
	// An explicit close is an operator override, see serviceCase.
	if h.deactivateCase(true) {
		// A completed browser import is retained for direct job/diagnostic API
		// access, but it must no longer be advertised as the setup page's active
		// import after its case is explicitly closed.
		h.jobsMu.Lock()
		h.activeImportID = ""
		h.jobsMu.Unlock()
	}
	writeJSON(w, h.appState())
}
