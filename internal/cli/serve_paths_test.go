package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/server"
)

// serve keeps its cases, scenarios and agent configuration in --data-dir,
// the working directory by default, and an explicit --cases-dir or
// --scenario-dir wins. The banner names the resolved absolute paths.
func TestServeResolvesItsPathsFromTheDataDirectory(t *testing.T) {
	resetServeFlags := captureServeFlags()
	defer resetServeFlags()
	t.Chdir(t.TempDir())
	workDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name                         string
		caseDir                      string
		dataDir, casesDir, scenarios string
		want                         []string
	}{
		{
			name: "working directory by default", caseDir: filepath.Join("cases", "demo"),
			want: []string{
				"Case: " + filepath.Join(workDir, "cases", "demo"),
				"Cases: " + filepath.Join(workDir, "cases"),
				"Scenarios: " + filepath.Join(workDir, "scenarios"),
				"Agent configuration: " + filepath.Join(workDir, "config", "agent_config.yaml"),
			},
		},
		{
			name: "data directory", dataDir: "data",
			want: []string{
				"Cases: " + filepath.Join(workDir, "data", "cases"),
				"Scenarios: " + filepath.Join(workDir, "data", "scenarios"),
				"Agent configuration: " + filepath.Join(workDir, "data", "config", "agent_config.yaml"),
			},
		},
		{
			name: "explicit directories win", dataDir: "data", casesDir: "investigations", scenarios: "playbooks",
			want: []string{
				"Cases: " + filepath.Join(workDir, "investigations"),
				"Scenarios: " + filepath.Join(workDir, "playbooks"),
				"Agent configuration: " + filepath.Join(workDir, "data", "config", "agent_config.yaml"),
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			serveCase, serveDataDir, serveCasesDir, serveScenarioDir = test.caseDir, test.dataDir, test.casesDir, test.scenarios
			cfg, err := server.ResolveRuntimePaths(buildServerConfig())
			if err != nil {
				t.Fatalf("ResolveRuntimePaths() error = %v", err)
			}
			var stdout, stderr bytes.Buffer
			printServeBanner(&stdout, &stderr, cfg, nil)
			for _, want := range test.want {
				if !strings.Contains(stdout.String(), "   "+want+"\n") {
					t.Errorf("banner does not contain %q:\n%s", want, stdout.String())
				}
			}
		})
	}
}
