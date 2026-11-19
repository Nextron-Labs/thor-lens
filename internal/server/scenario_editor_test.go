package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const editableScenarioYAML = `version: "1"
id: editable
name: Editable scenario
description: Original
mission: |
  Review the case.
`

func TestScenarioEditorReadsAndAtomicallySavesValidYAML(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "editable.yaml")
	if err := os.WriteFile(path, []byte(editableScenarioYAML), 0640); err != nil {
		t.Fatalf("write scenario: %v", err)
	}
	handler := &APIHandler{agentService: &AgentService{scenarioDir: root}}
	clientPath := "editable.yaml"

	getRequest := httptest.NewRequest(
		http.MethodGet,
		"/api/agents/scenarios/content?path="+url.QueryEscape(clientPath),
		nil,
	)
	getResponse := httptest.NewRecorder()
	handler.HandleGetScenario(getResponse, getRequest)
	if getResponse.Code != http.StatusOK {
		t.Fatalf("get scenario status = %d body=%s", getResponse.Code, getResponse.Body.String())
	}
	var document ScenarioDocument
	if err := json.Unmarshal(getResponse.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode scenario: %v", err)
	}
	if document.Content != editableScenarioYAML {
		t.Fatalf("scenario content changed during read")
	}
	if document.Path != clientPath {
		t.Fatalf("scenario document path = %q, want %q", document.Path, clientPath)
	}

	updated := strings.Replace(editableScenarioYAML, "description: Original", "description: Updated", 1)
	body, err := json.Marshal(map[string]string{"content": updated})
	if err != nil {
		t.Fatalf("marshal update: %v", err)
	}
	putRequest := httptest.NewRequest(
		http.MethodPut,
		"/api/agents/scenarios/content?path="+url.QueryEscape(clientPath),
		bytes.NewReader(body),
	)
	putResponse := httptest.NewRecorder()
	handler.HandleSaveScenario(putResponse, putRequest)
	if putResponse.Code != http.StatusOK {
		t.Fatalf("save scenario status = %d body=%s", putResponse.Code, putResponse.Body.String())
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved scenario: %v", err)
	}
	if string(saved) != updated {
		t.Fatalf("saved scenario = %q, want %q", string(saved), updated)
	}
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits to keep")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat saved scenario: %v", err)
	}
	if info.Mode().Perm() != 0640 {
		t.Fatalf("saved scenario permissions = %o, want 640", info.Mode().Perm())
	}
}

func TestScenarioListUsesRelativeClientPaths(t *testing.T) {
	root := t.TempDir()
	builtInDir := filepath.Join(root, "built-in")
	if err := os.MkdirAll(builtInDir, 0755); err != nil {
		t.Fatalf("create scenario directory: %v", err)
	}
	path := filepath.Join(builtInDir, "editable.yaml")
	if err := os.WriteFile(path, []byte(editableScenarioYAML), 0644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}
	service := &AgentService{scenarioDir: root}

	result, err := service.ListScenarios()
	if err != nil {
		t.Fatalf("list scenarios: %v", err)
	}
	if len(result.Scenarios) != 1 {
		t.Fatalf("scenario count = %d, want 1", len(result.Scenarios))
	}
	if got, want := result.Scenarios[0].Path, "built-in/editable.yaml"; got != want {
		t.Fatalf("scenario path = %q, want %q", got, want)
	}
	if filepath.IsAbs(result.Scenarios[0].Path) {
		t.Fatalf("scenario path leaked an absolute server path: %q", result.Scenarios[0].Path)
	}
}

func TestScenarioEditorRejectsInvalidYAMLWithoutChangingFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "editable.yaml")
	if err := os.WriteFile(path, []byte(editableScenarioYAML), 0644); err != nil {
		t.Fatalf("write scenario: %v", err)
	}
	service := &AgentService{scenarioDir: root}

	if _, err := service.SaveScenario(path, "name: missing id and mission\n", ""); err == nil {
		t.Fatal("SaveScenario() accepted an invalid scenario")
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read scenario after rejected save: %v", err)
	}
	if string(saved) != editableScenarioYAML {
		t.Fatal("invalid save changed the scenario file")
	}
}

// A save that cannot replace the scenario keeps it and leaves no temporary
// file in the scenario directory.
func TestScenarioEditorFailedSaveLeavesTheDirectoryUnchanged(t *testing.T) {
	root := t.TempDir()
	// A file cannot replace a directory, so the save fails at the rename, after
	// the new content has been written to the temporary file.
	path := filepath.Join(root, "editable.yaml")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatalf("create scenario directory: %v", err)
	}
	kept := filepath.Join(path, "kept.txt")
	if err := os.WriteFile(kept, []byte("old"), 0o644); err != nil {
		t.Fatalf("write kept file: %v", err)
	}
	service := &AgentService{scenarioDir: root}

	if _, err := service.SaveScenario("editable.yaml", editableScenarioYAML, ""); err == nil {
		t.Fatal("SaveScenario() replaced a directory")
	}
	if got, err := os.ReadFile(kept); err != nil || string(got) != "old" {
		t.Fatalf("the save changed the destination: kept.txt = %q (err %v)", got, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read scenario directory: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("scenario directory holds %v, want only the destination", entries)
	}
}
