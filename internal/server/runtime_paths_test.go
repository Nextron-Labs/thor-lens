package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// repositoryBuiltInScenarios are the built-in scenarios of the repository, by
// their path below the scenario directory.
var repositoryBuiltInScenarios = []string{
	"built-in/event-investigation.yaml",
	"built-in/highlights-rabbit-hole-investigation.yaml",
	"built-in/multi-host-outlier-triage.yaml",
	"built-in/persistence-sweep.yaml",
	"built-in/score-shadow-correlation.yaml",
	"built-in/top-score-neighborhood.yaml",
}

// A service started from any working directory offers the built-in scenarios.
// They used to be read from ./scenarios only, so a binary started elsewhere
// listed none.
func TestServiceInAnotherWorkingDirectoryListsTheBuiltInScenarios(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	caseDir := importServiceCaseFixture(t, casesDir, "elsewhere")
	workDir := t.TempDir()
	t.Chdir(workDir)

	baseURL := startRuntimePathsService(t, Config{CaseDir: caseDir, CasesDir: casesDir})

	if got := listedScenarioPaths(t, baseURL); !slices.Equal(got, repositoryBuiltInScenarios) {
		t.Fatalf("listed scenarios = %q, want the built-ins %q", got, repositoryBuiltInScenarios)
	}
}

// Starting the service writes the built-in scenarios that are missing and
// keeps every file that is there, also a built-in an analyst edited.
func TestServiceSeedsMissingBuiltInScenariosAndKeepsEditedOnes(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	caseDir := importServiceCaseFixture(t, casesDir, "seeded")
	scenarioDir := t.TempDir()
	edited := filepath.Join(scenarioDir, "built-in", "persistence-sweep.yaml")
	if err := os.MkdirAll(filepath.Dir(edited), 0o755); err != nil {
		t.Fatal(err)
	}
	const analystEdit = "# edited by the analyst\n"
	if err := os.WriteFile(edited, []byte(analystEdit), 0o644); err != nil {
		t.Fatal(err)
	}

	startRuntimePathsService(t, Config{CaseDir: caseDir, CasesDir: casesDir, ScenarioDir: scenarioDir})

	if got, err := os.ReadFile(edited); err != nil || string(got) != analystEdit {
		t.Fatalf("edited built-in = %q (read error %v), want the analyst's edit kept", got, err)
	}
	for _, name := range repositoryBuiltInScenarios {
		if name == "built-in/persistence-sweep.yaml" {
			continue
		}
		want, err := os.ReadFile(filepath.Join("..", "..", "scenarios", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(scenarioDir, filepath.FromSlash(name)))
		if err != nil {
			t.Fatalf("missing built-in %s was not written: %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("written built-in %s differs from the repository's file", name)
		}
	}
}

// A service with a data directory reads its scenarios from there and saves
// its agent configuration there, wherever it was started; it used to write
// config/agent_config.yaml below its working directory.
func TestServiceKeepsItsFilesInTheDataDirectory(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	caseDir := importServiceCaseFixture(t, casesDir, "data-dir")
	setHomeDir(t, t.TempDir())
	dataDir := t.TempDir()
	workDir := t.TempDir()
	t.Chdir(workDir)

	baseURL := startRuntimePathsService(t, Config{CaseDir: caseDir, CasesDir: casesDir, DataDir: dataDir})

	var listed struct {
		Directory string `json:"directory"`
	}
	getRuntimePathsJSON(t, baseURL+"/api/agents/scenarios", &listed)
	if want := filepath.Join(dataDir, "scenarios"); listed.Directory != want {
		t.Fatalf("scenario directory = %q, want %q", listed.Directory, want)
	}

	request, err := http.NewRequest(http.MethodPost, baseURL+"/api/agents/config", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-THOR-Lens-Request", "1")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/agents/config status = %d", response.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "config", "agent_config.yaml")); err != nil {
		t.Fatalf("the agent configuration was not saved in the data directory: %v", err)
	}
	if entries, err := os.ReadDir(workDir); err != nil || len(entries) != 0 {
		t.Fatalf("the service wrote %d entries to its working directory (read error %v), want none", len(entries), err)
	}
}

// The case's query engine spills below --query-temp-dir, which it creates.
func TestServiceGivesItsQueryEngineTheConfiguredTempDirectory(t *testing.T) {
	casesDir := filepath.Join(t.TempDir(), "cases")
	caseDir := importServiceCaseFixture(t, casesDir, "spill")
	spillRoot := filepath.Join(t.TempDir(), "spill")

	startRuntimePathsService(t, Config{
		CaseDir: caseDir, CasesDir: casesDir, ScenarioDir: t.TempDir(), QueryTempDir: spillRoot, QueryMemoryMiB: 256,
	})

	if info, err := os.Stat(spillRoot); err != nil || !info.IsDir() {
		t.Fatalf("stat --query-temp-dir error = %v, want the directory the case's engine spills below", err)
	}
}

func getRuntimePathsJSON(t *testing.T, url string, value any) {
	t.Helper()
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d", url, response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(value); err != nil {
		t.Fatal(err)
	}
}

// startRuntimePathsService runs the service with cfg on a free loopback port,
// without MCP, until the test ends, and returns its URL.
func startRuntimePathsService(t *testing.T, cfg Config) string {
	t.Helper()
	cfg.Port = freeLoopbackPort(t)
	cfg.MCPPort = 0
	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- run(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-runDone:
		case <-time.After(testWaitTimeout):
			t.Error("the service did not stop")
		}
	})
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
	waitForServiceToAccept(t, baseURL, runDone)
	return baseURL
}

// listedScenarioPaths returns the sorted paths of the scenarios the open
// case's Agent Management lists.
func listedScenarioPaths(t *testing.T, baseURL string) []string {
	t.Helper()
	response, err := http.Get(baseURL + "/api/agents/scenarios")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body struct {
		Scenarios []struct {
			Path string `json:"path"`
		} `json:"scenarios"`
		Errors []string `json:"errors"`
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/agents/scenarios status = %d", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, len(body.Scenarios))
	for _, scenario := range body.Scenarios {
		paths = append(paths, scenario.Path)
	}
	slices.Sort(paths)
	if len(paths) == 0 {
		t.Logf("scenario list errors: %q", body.Errors)
	}
	return paths
}
