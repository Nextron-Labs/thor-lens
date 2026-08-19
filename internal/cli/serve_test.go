package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/spf13/cobra"
)

func TestValidateServeOptionsAllowsHTTPWithoutCase(t *testing.T) {
	if err := validateServeOptions("", false); err != nil {
		t.Fatalf("validateServeOptions() error = %v, want nil", err)
	}
}

func TestValidateServeOptionsRequiresCaseForMCPStdio(t *testing.T) {
	err := validateServeOptions("", true)
	if err == nil || !strings.Contains(err.Error(), "--case is required when --mcp-stdio is used") {
		t.Fatalf("validateServeOptions() error = %v, want clear --case requirement", err)
	}
}

func TestValidateServeOptionsValidatesExplicitCase(t *testing.T) {
	caseDir := t.TempDir()

	err := validateServeOptions(caseDir, false)
	if err == nil || !strings.Contains(err.Error(), "missing meta.json") {
		t.Fatalf("validateServeOptions() error = %v, want missing meta.json", err)
	}

	writeEmptyFile(t, filepath.Join(caseDir, "meta.json"))
	err = validateServeOptions(caseDir, false)
	if err == nil || !strings.Contains(err.Error(), "missing events/") {
		t.Fatalf("validateServeOptions() error = %v, want missing events/", err)
	}

	if err := os.Mkdir(filepath.Join(caseDir, "events"), 0755); err != nil {
		t.Fatalf("create events directory: %v", err)
	}
	if err := validateServeOptions(caseDir, false); err != nil {
		t.Fatalf("validateServeOptions() error = %v, want nil", err)
	}
}

func TestBuildServerConfigIncludesCasesDir(t *testing.T) {
	resetServeFlags := captureServeFlags()
	defer resetServeFlags()

	serveCase = "/tmp/cases/demo"
	serveCasesDir = "/tmp/cases"
	servePort = 9090

	cfg := buildServerConfig()
	if cfg.CaseDir != serveCase || cfg.CasesDir != serveCasesDir || cfg.Port != servePort {
		t.Fatalf("buildServerConfig() = %#v, want case, cases directory, and port forwarded", cfg)
	}
}

func TestPrintServeBannerWithoutCaseShowsBrowserWorkflow(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	printServeBanner(&stdout, &stderr, server.Config{
		CasesDir: "/evidence/cases",
		Port:     8080,
		MCPPort:  0,
	})

	text := stdout.String()
	for _, want := range []string{
		"URL:  http://127.0.0.1:8080",
		"Cases: /evidence/cases",
		"import an audit trail log or open an existing case",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("banner does not contain %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Case:") {
		t.Fatalf("no-case banner contains an empty Case line:\n%s", text)
	}
	if stderr.Len() != 0 {
		t.Fatalf("no-case HTTP banner unexpectedly wrote to stderr: %s", stderr.String())
	}
}

func TestServeFlagDefaults(t *testing.T) {
	for name, want := range map[string]string{
		"port":      "8080",
		"cases-dir": defaultCasesDir,
	} {
		flag := serveCmd.Flags().Lookup(name)
		if flag == nil {
			t.Fatalf("serve flag --%s is missing", name)
		}
		if flag.DefValue != want {
			t.Fatalf("serve --%s default = %q, want %q", name, flag.DefValue, want)
		}
	}

	caseFlag := serveCmd.Flags().Lookup("case")
	if caseFlag == nil {
		t.Fatal("serve flag --case is missing")
	}
	if _, required := caseFlag.Annotations[cobra.BashCompOneRequiredFlag]; required {
		t.Fatal("serve --case is still marked as required")
	}
}

func TestImportCasesDirDefaultsToSharedLocation(t *testing.T) {
	flag := importCmd.Flags().Lookup("cases-dir")
	if flag == nil {
		t.Fatal("import flag --cases-dir is missing")
	}
	if flag.DefValue != defaultCasesDir {
		t.Fatalf("import --cases-dir default = %q, want %q", flag.DefValue, defaultCasesDir)
	}
}

func captureServeFlags() func() {
	oldCase := serveCase
	oldCasesDir := serveCasesDir
	oldPort := servePort
	oldWebDir := serveWebDir
	oldMCPStdio := serveMCPStdio
	oldMCPPort := serveMCPPort
	oldScenarioDir := serveScenarioDir
	return func() {
		serveCase = oldCase
		serveCasesDir = oldCasesDir
		servePort = oldPort
		serveWebDir = oldWebDir
		serveMCPStdio = oldMCPStdio
		serveMCPPort = oldMCPPort
		serveScenarioDir = oldScenarioDir
	}
}
