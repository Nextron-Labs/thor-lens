package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// serve keeps its cases, scenarios and agent configuration in --data-dir,
// the working directory by default, and an explicit --cases-dir or
// --scenario-dir wins. The banner names the resolved absolute paths and the
// query engine's memory limit and temp directory.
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
		queryMemory                  int64
		queryTemp                    string
		want                         []string
	}{
		{
			name: "working directory by default", caseDir: filepath.Join("cases", "demo"),
			want: []string{
				"Case: " + filepath.Join(workDir, "cases", "demo"),
				"Cases: " + filepath.Join(workDir, "cases"),
				"Scenarios: " + filepath.Join(workDir, "scenarios"),
				"Agent configuration: " + filepath.Join(workDir, "config", "agent_config.yaml"),
				fmt.Sprintf("Query memory: %d MiB per engine, temporary files in %s", storage.DefaultQueryMemoryMiB(), filepath.Clean(os.TempDir())),
			},
		},
		{
			name: "query resources", queryMemory: 2048, queryTemp: "spill",
			want: []string{"Query memory: 2048 MiB per engine, temporary files in " + filepath.Join(workDir, "spill")},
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
			serveQueryMemoryMiB, serveQueryTempDir = test.queryMemory, test.queryTemp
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

func TestServeRefusesANegativeQueryMemoryLimit(t *testing.T) {
	err := validateServeConfig(server.Config{QueryMemoryMiB: -1})
	var usage *usageError
	if !errors.As(err, &usage) || !strings.Contains(err.Error(), "--query-memory-mib") {
		t.Fatalf("validateServeConfig() error = %v, want a usage error about --query-memory-mib", err)
	}
}
