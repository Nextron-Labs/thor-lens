package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"runtime"
	"syscall"
	"testing"

	"github.com/mattn/go-sqlite3"
)

func TestWriteInternalError(t *testing.T) {
	pathError := func(cause error) error {
		return fmt.Errorf("save: %w", &fs.PathError{Op: "open", Path: "/secret/case/file", Err: cause})
	}
	// The error a write to a full disk returns: on Windows ERROR_DISK_FULL
	// (112), which package syscall does not map onto ENOSPC.
	diskFull := syscall.ENOSPC
	if runtime.GOOS == "windows" {
		diskFull = syscall.Errno(112)
	}
	var jsonErr error
	var document struct{}
	if jsonErr = json.Unmarshal([]byte("{"), &document); jsonErr == nil {
		t.Fatal("json.Unmarshal() accepted a damaged document")
	}
	for _, test := range []struct {
		name string
		err  error
		want string
	}{
		{"no reason for the analyst", errors.New("sql: database is closed"), "Failed to add tag"},
		{"full disk", pathError(diskFull), "Failed to add tag: the disk is full"},
		{"read-only disk", pathError(syscall.EROFS), "Failed to add tag: the disk is read-only"},
		{"permission", pathError(fs.ErrPermission), "Failed to add tag: permission denied"},
		{"missing file", pathError(fs.ErrNotExist), "Failed to add tag: a file or folder is missing"},
		{"damaged JSON", fmt.Errorf("load case metadata: %w", jsonErr), "Failed to add tag: a case file is damaged"},
		{"store failure", fmt.Errorf("add tag: %w", sqlite3.Error{Code: sqlite3.ErrBusy}), "Failed to add tag: another program is holding a lock on the case database"},
	} {
		t.Run(test.name, func(t *testing.T) {
			logs := captureLog(t)
			request := httptest.NewRequest(http.MethodPost, "/api/event/abc/tags?q=hidden", nil)
			response := httptest.NewRecorder()

			writeInternalError(response, request, "Failed to add tag", test.err)

			if response.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", response.Code)
			}
			var body map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body["error"] != test.want {
				t.Errorf("body = %s, want the error %q (decode error %v)", response.Body.String(), test.want, err)
			}
			var line map[string]any
			if err := json.Unmarshal(logs.Bytes(), &line); err != nil {
				t.Fatalf("log = %q: %v", logs.String(), err)
			}
			for field, want := range map[string]string{
				"level":   "error",
				"method":  http.MethodPost,
				"path":    "/api/event/abc/tags",
				"error":   test.err.Error(),
				"message": "Failed to add tag",
			} {
				if line[field] != want {
					t.Errorf("log field %s = %v, want %q", field, line[field], want)
				}
			}
		})
	}
}
