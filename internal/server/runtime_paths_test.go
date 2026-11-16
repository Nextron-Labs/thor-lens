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
	"built-in/highlights-rabbit-hole-investigation.yaml",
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
