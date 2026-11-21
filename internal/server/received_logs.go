package server

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/rs/zerolog/log"
)

// receivedLogDTO describes the THOR log of one received scan.
type receivedLogDTO struct {
	FileName string `json:"file_name"`
	Hostname string `json:"hostname,omitempty"`
	ScanID   string `json:"scan_id,omitempty"`
	ScanRef  string `json:"scan_ref,omitempty"`
	Records  int64  `json:"records"`
	Bytes    int64  `json:"bytes"`
}

// receivedLogsResponse lists the THOR logs a case was received as. Location
// is where they are below the cases directory, with forward slashes.
type receivedLogsResponse struct {
	CaseName string           `json:"case_name"`
	Location string           `json:"location"`
	Records  int64            `json:"records"`
	Bytes    int64            `json:"bytes"`
	Logs     []receivedLogDTO `json:"logs"`
}

// receivedLogsOf answers the request with an error and returns false unless
// the case in its path has a receive session whose logs can be listed.
func (h *caseHost) receivedLogsOf(w http.ResponseWriter, r *http.Request) (string, []ingest.ReceivedLog, bool) {
	name := r.PathValue("name")
	if _, err := h.caseDirForName(name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return "", nil, false
	}
	logs, err := ingest.ReceivedLogs(h.casesDir, name)
	switch {
	case errors.Is(err, ingest.ErrNoReceiveSession):
		writeError(w, http.StatusNotFound, "this case was not received over the network, so it has no received THOR logs")
		return "", nil, false
	case err != nil:
		writeInternalError(w, r, "could not read the received THOR logs", err)
		return "", nil, false
	}
	return name, logs, true
}

// handleListReceivedLogs answers GET /api/cases/{name}/received-logs.
func (h *caseHost) handleListReceivedLogs(w http.ResponseWriter, r *http.Request) {
	name, logs, ok := h.receivedLogsOf(w, r)
	if !ok {
		return
	}
	response := receivedLogsResponse{
		CaseName: name,
		Location: ".incoming/" + name + "/sources",
		Logs:     make([]receivedLogDTO, 0, len(logs)),
	}
	for _, received := range logs {
		response.Records += received.Records
		response.Bytes += received.Bytes
		response.Logs = append(response.Logs, receivedLogDTO{
			FileName: received.FileName, Hostname: received.Hostname, ScanID: received.ScanID,
			ScanRef: received.ScanRef, Records: received.Records, Bytes: received.Bytes,
		})
	}
	writeJSON(w, response)
}

// handleDownloadReceivedLog answers
// GET /api/cases/{name}/received-logs/files/{file} with the log of one scan,
// as far as the receiver's last checkpoint committed it.
func (h *caseHost) handleDownloadReceivedLog(w http.ResponseWriter, r *http.Request) {
	_, logs, ok := h.receivedLogsOf(w, r)
	if !ok {
		return
	}
	fileName := r.PathValue("file")
	for _, received := range logs {
		if received.FileName != fileName {
			continue
		}
		reader, err := received.Open()
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			writeInternalError(w, r, "could not open the received THOR log", err)
			return
		}
		defer reader.Close()
		header := w.Header()
		header.Set("Content-Type", "application/x-ndjson")
		header.Set("Content-Length", fmt.Sprint(received.Bytes))
		// FileName holds only letters, digits, '.', '_' and '-'.
		header.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, received.FileName))
		if r.Method == http.MethodHead {
			return
		}
		if _, err := io.Copy(w, reader); err != nil && r.Context().Err() == nil {
			logInternalError(r, "could not send the received THOR log", err)
		}
		return
	}
	writeError(w, http.StatusNotFound, "received THOR log not found; the scan may have been deleted")
}

// scanInitResponse is what a received scan said before its first module
// started. System and Scan are THOR's "system information" and "THOR
// invocation information" objects as it sent them, the second without the
// values of secret arguments and the license hash; DisabledComponents are
// the fields of its "Disabled components" record.
type scanInitResponse struct {
	FileName           string               `json:"file_name"`
	Hostname           string               `json:"hostname,omitempty"`
	ScanID             string               `json:"scan_id,omitempty"`
	System             json.RawMessage      `json:"system,omitempty"`
	Scan               json.RawMessage      `json:"scan,omitempty"`
	DisabledComponents json.RawMessage      `json:"disabled_components,omitempty"`
	Messages           []scanInitMessageDTO `json:"messages"`
	MoreMessages       bool                 `json:"more_messages,omitempty"`
}

// scanInitMessageDTO is one other startup message of a scan.
type scanInitMessageDTO struct {
	Time    string          `json:"time,omitempty"`
	Level   string          `json:"level,omitempty"`
	Module  string          `json:"module,omitempty"`
	Message string          `json:"message"`
	Fields  json.RawMessage `json:"fields,omitempty"`
}

// handleReceivedScanInit answers
// GET /api/cases/{name}/received-logs/files/{file}/init with what the scan
// of that log said about its system and its start. It reads the head of the
// stored log, so it also answers for a scan that was received by an earlier
// version, and for a sealed case.
func (h *caseHost) handleReceivedScanInit(w http.ResponseWriter, r *http.Request) {
	_, logs, ok := h.receivedLogsOf(w, r)
	if !ok {
		return
	}
	fileName := r.PathValue("file")
	for _, received := range logs {
		if received.FileName != fileName {
			continue
		}
		init, err := received.ReadInit()
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			writeInternalError(w, r, "could not read the received THOR log", err)
			return
		}
		response := scanInitResponse{
			FileName: received.FileName, Hostname: received.Hostname, ScanID: received.ScanID,
			System: init.System, Scan: init.Scan, DisabledComponents: init.DisabledComponents,
			Messages: make([]scanInitMessageDTO, 0, len(init.Messages)), MoreMessages: init.MoreMessages,
		}
		for _, message := range init.Messages {
			response.Messages = append(response.Messages, scanInitMessageDTO(message))
		}
		writeJSON(w, response)
		return
	}
	writeError(w, http.StatusNotFound, "received THOR log not found; the scan may have been deleted")
}

// handleDownloadReceivedLogArchive answers
// GET /api/cases/{name}/received-logs/archive with a ZIP archive of the logs
// of all scans of the case.
func (h *caseHost) handleDownloadReceivedLogArchive(w http.ResponseWriter, r *http.Request) {
	name, logs, ok := h.receivedLogsOf(w, r)
	if !ok {
		return
	}
	if len(logs) == 0 {
		writeError(w, http.StatusNotFound, "this case has no received THOR logs yet")
		return
	}
	header := w.Header()
	header.Set("Content-Type", "application/zip")
	// A case name is a valid file name without quotes or control characters.
	header.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-thor-logs.zip"`, name))
	if r.Method == http.MethodHead {
		return
	}
	if err := writeReceivedLogArchive(r.Context(), w, logs); err != nil && r.Context().Err() == nil {
		// The answer has begun, so the client sees a cut-off archive.
		log.Error().Err(err).Str("case", name).Msg("Could not send the archive of received THOR logs")
	}
}

// writeReceivedLogArchive writes logs to target as a ZIP archive, one file
// per log. A log whose scan was deleted meanwhile is left out.
func writeReceivedLogArchive(ctx context.Context, target io.Writer, logs []ingest.ReceivedLog) error {
	archive := zip.NewWriter(target)
	now := time.Now()
	for _, received := range logs {
		if err := ctx.Err(); err != nil {
			return err
		}
		reader, err := received.Open()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("open %s: %w", received.FileName, err)
		}
		entry, err := archive.CreateHeader(&zip.FileHeader{Name: received.FileName, Method: zip.Deflate, Modified: now})
		if err == nil {
			_, err = io.Copy(entry, contextReader{ctx: ctx, reader: reader})
		}
		_ = reader.Close()
		if err != nil {
			return fmt.Errorf("add %s: %w", received.FileName, err)
		}
	}
	return archive.Close()
}

// contextReader ends a copy when its request does.
type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}
