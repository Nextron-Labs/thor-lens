package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/server"
)

// serve keeps its cases, scenarios and agent configuration in --data-dir,
// the working directory by default, and an explicit --cases-dir or
// --scenario-dir wins. The start output names the data directory with what
// is at its default place below it, and gives a moved directory and query
// resources that an option set a line of their own.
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
		wantNot                      []string
	}{
		{
			name: "working directory by default", caseDir: filepath.Join("cases", "demo"),
			want: []string{
				filepath.Join(workDir, "cases", "demo"),
				workDir + "  (cases/, scenarios/, config/)",
			},
			wantNot: []string{"Queries", "Cases  ", "Scenarios  "},
		},
		{
			name: "query resources", queryMemory: 2048, queryTemp: "spill",
			want: []string{"Queries        2048 MiB of memory per engine, temporary files in " + filepath.Join(workDir, "spill")},
		},
		{
			name: "data directory", dataDir: "data",
			want: []string{filepath.Join(workDir, "data") + "  (cases/, scenarios/, config/)"},
		},
		{
			name: "explicit directories win", dataDir: "data", casesDir: "investigations", scenarios: "playbooks",
			want: []string{
				filepath.Join(workDir, "data") + "  (config/)",
				"Cases          " + filepath.Join(workDir, "investigations"),
				"Scenarios      " + filepath.Join(workDir, "playbooks"),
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
			printServeBanner(&stdout, &stderr, cfg, nil, startEnvironment{})
			for _, want := range test.want {
				if !strings.Contains(stdout.String(), "  "+want+"\n") {
					t.Errorf("banner does not contain %q:\n%s", want, stdout.String())
				}
			}
			for _, wantNot := range test.wantNot {
				if strings.Contains(stdout.String(), wantNot) {
					t.Errorf("banner holds %q:\n%s", wantNot, stdout.String())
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
