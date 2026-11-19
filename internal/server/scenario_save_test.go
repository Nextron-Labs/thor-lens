package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// getScenarioDocument answers GET /api/agents/scenarios/content for path.
func getScenarioDocument(t *testing.T, handler *APIHandler, path string) (document struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Hash    string `json:"hash"`
}) {
	t.Helper()
	response := serveAgentRequest(handler.HandleGetScenario, http.MethodGet,
		"/api/agents/scenarios/content?path="+url.QueryEscape(path), "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("get %s: status = %d, body %s", path, response.Code, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return document
}

// putScenario saves content to path with the hash of the content it was
// loaded from.
func putScenario(t *testing.T, handler *APIHandler, path, content, baseHash string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{"content": content, "base_hash": baseHash})
	if err != nil {
		t.Fatal(err)
	}
	return serveAgentRequest(handler.HandleSaveScenario, http.MethodPut,
		"/api/agents/scenarios/content?path="+url.QueryEscape(path), "", string(body))
}

// A save names the content it was loaded from. When the file changed on disk
// since, for example in another tab or an editor, the save is refused and the
// file keeps the other change.
func TestScenarioSaveRefusesAFileThatChangedSinceItWasLoaded(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "editable.yaml")
	if err := os.WriteFile(path, []byte(editableScenarioYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	handler := &APIHandler{agentService: &AgentService{scenarioDir: root}}

	loaded := getScenarioDocument(t, handler, "editable.yaml")
	if loaded.Hash == "" {
		t.Fatalf("the scenario document has no hash: %+v", loaded)
	}
	elsewhere := strings.Replace(editableScenarioYAML, "Original", "Changed elsewhere", 1)
	if err := os.WriteFile(path, []byte(elsewhere), 0o644); err != nil {
		t.Fatal(err)
	}
	mine := strings.Replace(editableScenarioYAML, "Original", "Changed here", 1)

	requireAgentAnswer(t, "stale save", putScenario(t, handler, "editable.yaml", mine, loaded.Hash), http.StatusConflict,
		`{"error":"the scenario file changed on disk after it was loaded; reload it and apply your changes again"}`)
	if got, _ := os.ReadFile(path); string(got) != elsewhere {
		t.Fatalf("the refused save changed the file to:\n%s", got)
	}

	reloaded := getScenarioDocument(t, handler, "editable.yaml")
	response := putScenario(t, handler, "editable.yaml", mine, reloaded.Hash)
	if response.Code != http.StatusOK {
		t.Fatalf("save from the current content: status = %d, body %s", response.Code, response.Body.String())
	}
	var saved struct {
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if after := getScenarioDocument(t, handler, "editable.yaml"); after.Content != mine || after.Hash != saved.Hash || saved.Hash == reloaded.Hash {
		t.Fatalf("after the save: content %q hash %q; save answered hash %q (loaded %q)", after.Content, after.Hash, saved.Hash, reloaded.Hash)
	}
}

// Saving a built-in scenario first copies the file it replaces into the
// backup directory, where scenario.LoadDir does not find it, and keeps the
// newest five copies. Other scenarios are saved without a copy.
func TestScenarioSaveBacksUpABuiltInScenario(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"built-in/editable.yaml", "custom/editable.yaml"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(editableScenarioYAML), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	service := &AgentService{scenarioDir: root}
	handler := &APIHandler{agentService: service}
	backupDir := filepath.Join(root, ".backups", "built-in")

	type saveAnswer struct {
		Backup struct {
			Path string `json:"path"`
			Kept int    `json:"kept"`
		} `json:"backup"`
	}
	var answers []saveAnswer
	contents := []string{editableScenarioYAML}
	for version := 1; version <= 7; version++ {
		next := strings.Replace(editableScenarioYAML, "Original", "Version "+strconv.Itoa(version), 1)
		loaded := getScenarioDocument(t, handler, "built-in/editable.yaml")
		response := putScenario(t, handler, "built-in/editable.yaml", next, loaded.Hash)
		if response.Code != http.StatusOK {
			t.Fatalf("save %d: status = %d, body %s", version, response.Code, response.Body.String())
		}
		var answer saveAnswer
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		answers = append(answers, answer)
		contents = append(contents, next)
	}

	first := answers[0].Backup
	if first.Kept != 5 || !strings.HasPrefix(first.Path, ".backups/built-in/editable.yaml.") || !strings.HasSuffix(first.Path, ".bak") {
		t.Fatalf("first save named backup %+v, want .backups/built-in/editable.yaml.<time>.bak of 5 kept", first)
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("read the backup directory: %v", err)
	}
	var kept []string
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(backupDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		kept = append(kept, string(data))
	}
	// Seven saves replaced the original and versions 1 to 6; the newest five
	// copies remain, oldest first.
	if want := contents[2:7]; !slices.Equal(kept, want) {
		t.Fatalf("backups hold %q, want versions 2 to 6", kept)
	}
	if answers[6].Backup.Path != ".backups/built-in/"+entries[len(entries)-1].Name() {
		t.Errorf("last save named %q, newest backup is %q", answers[6].Backup.Path, entries[len(entries)-1].Name())
	}

	custom := getScenarioDocument(t, handler, "custom/editable.yaml")
	if response := putScenario(t, handler, "custom/editable.yaml", contents[1], custom.Hash); response.Code != http.StatusOK ||
		strings.Contains(response.Body.String(), "backup") {
		t.Fatalf("custom save: status = %d, body %s; want 200 without a backup", response.Code, response.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, ".backups", "custom")); !os.IsNotExist(err) {
		t.Errorf("a custom scenario was backed up: %v", err)
	}

	result, err := service.ListScenarios()
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, entry := range result.Scenarios {
		listed = append(listed, entry.Path)
	}
	if want := []string{"built-in/editable.yaml", "custom/editable.yaml"}; !slices.Equal(listed, want) || len(result.Errors) != 0 {
		t.Fatalf("listed %q with errors %q, want %q and no errors", listed, result.Errors, want)
	}
}
