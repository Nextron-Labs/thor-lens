package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
)

// stdioCaseEnv names the case that TestStdioCaseHelperProcess serves.
const stdioCaseEnv = "THORLENS_TEST_STDIO_CASE"

// TestStdioCaseHelperProcess is the child process of
// TestImportReplaceRefusesCaseOpenInStdioSession, not a test of its own. It
// runs `serve --case <case> --mcp-stdio` until its stdin is closed.
func TestStdioCaseHelperProcess(t *testing.T) {
	caseDir, ok := os.LookupEnv(stdioCaseEnv)
	if !ok {
		t.Skip("child process of the stdio case lock test")
	}
	if err := run(context.Background(), Config{CaseDir: caseDir, MCPStdio: true, Port: 8080}); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(2)
	}
	os.Exit(0)
}

// startStdioSession starts `serve --mcp-stdio` on caseDir in a child process
// and waits until it serves. Closing the returned writer, its stdin, ends it.
func startStdioSession(t *testing.T, caseDir string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestStdioCaseHelperProcess$")
	cmd.Env = append(os.Environ(), stdioCaseEnv+"="+caseDir)
	cmd.Stdout = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the stdio session: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	timeout := time.After(60 * time.Second)
	for {
		select {
		case line, open := <-lines:
			switch {
			case !open:
				t.Fatal("the stdio session exited before it served")
			case strings.Contains(line, "MCP server running on stdio"):
				// Keep reading stderr so that the child never blocks on it.
				go func() {
					for range lines {
					}
				}()
				return cmd, stdin
			case strings.HasPrefix(line, "error:"):
				t.Fatalf("the stdio session failed: %s", line)
			}
		case <-timeout:
			t.Fatal("timed out waiting for the stdio session to serve")
		}
	}
}

// `serve --mcp-stdio` has the case open, but holds no service's case lock, so
// that a web service can open the same case. `import --replace` must still
// refuse that case: the session would go on writing the agent's notes into the
// annotation store of the kept previous case.
func TestImportReplaceRefusesCaseOpenInStdioSession(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "audit.jsonl")
	if err := os.WriteFile(logPath, []byte(setupTestAuditTrailLine+"\n"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	caseDir := filepath.Join(dir, "cases", "demo")
	cfg := importer.Config{
		LogPaths: []string{logPath}, CaseName: "demo", CaseDir: caseDir,
		EventsDir: filepath.Join(caseDir, "events"), Workers: 1,
	}
	if _, err := importer.Run(cfg); err != nil {
		t.Fatalf("first import: %v", err)
	}
	session, stdin := startStdioSession(t, caseDir)

	cfg.Replace = true
	_, err := importer.Run(cfg)
	if err == nil || !strings.Contains(err.Error(), "MCP stdio") {
		t.Fatalf("import --replace of a case open in a stdio session: error = %v, want it to name the MCP stdio session", err)
	}
	kept, globErr := filepath.Glob(filepath.Join(filepath.Dir(caseDir), ".replaced-demo-*"))
	if globErr != nil || len(kept) != 0 {
		t.Fatalf("the refused replacement moved the open case away: kept = %v, error %v", kept, globErr)
	}

	// Once the session has ended, the case can be replaced.
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := session.Wait(); err != nil {
		t.Fatalf("stdio session exit: %v", err)
	}
	if _, err := importer.Run(cfg); err != nil {
		t.Fatalf("import --replace after the stdio session ended: %v", err)
	}
}
