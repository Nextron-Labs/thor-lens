package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// signalLens is a fake THOR Lens MCP endpoint for a run that is interrupted:
// it registers the run, stalls every investigation call until the caller gives
// up, and records end_agent_run. With stallEnd, end_agent_run stalls as well.
type signalLens struct {
	*httptest.Server
	investigating chan struct{} // closed when the first investigation call arrives
	ending        chan struct{} // closed when end_agent_run arrives
	mu            sync.Mutex
	endedTokens   []string
}

func newSignalLens(t *testing.T, stallEnd bool) *signalLens {
	t.Helper()
	lens := &signalLens{investigating: make(chan struct{}), ending: make(chan struct{})}
	var investigatingOnce, endingOnce sync.Once
	stop := make(chan struct{})
	lens.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &call)
		// The client opens a Streamable HTTP session before its first call.
		switch call.Method {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "signal-session")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"signal-lens","version":"1"}}}`))
			return
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		}
		text := ""
		switch call.Params.Name {
		case "begin_agent_run":
			text = `{"run_id":"mcp-run-signal","scenario_id":"cli-flow","run_token":"signal-token"}`
		case "end_agent_run":
			lens.mu.Lock()
			lens.endedTokens = append(lens.endedTokens, r.Header.Get("Thor-Lens-Run-Token"))
			lens.mu.Unlock()
			endingOnce.Do(func() { close(lens.ending) })
			if stallEnd {
				select {
				case <-r.Context().Done():
				case <-stop:
				}
				return
			}
			text = `{"run_id":"mcp-run-signal","ended":true}`
		default:
			investigatingOnce.Do(func() { close(lens.investigating) })
			select {
			case <-r.Context().Done():
			case <-stop:
			}
			return
		}
		response, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1,
			"result": map[string]any{"content": []map[string]any{{"type": "text", "text": text}}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(response)
	}))
	t.Cleanup(lens.Close)
	t.Cleanup(func() { close(stop) }) // runs first, so Close does not wait for a stalled handler
	return lens
}

func (l *signalLens) ended() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.endedTokens...)
}

// startInterruptibleRun starts thorlens-agents run against lens in a child
// process and waits until the run investigates.
func startInterruptibleRun(t *testing.T, lens *signalLens) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "run", "--server", lens.URL+"/mcp",
		"--config", writeAgentConfig(t, "http://127.0.0.1:1"), "--scenario", discoveryScenario(t, ""))
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), cliChildEnv+"=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lens.investigating:
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("the run never queried the case\nstdout:\n%s\nstderr:\n%s", &stdout, &stderr)
	}
	return cmd, &stdout, &stderr
}

// waitExit waits at most limit for cmd and returns its exit code.
func waitExit(t *testing.T, cmd *exec.Cmd, limit time.Duration, stdout, stderr *bytes.Buffer) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exitErr *exec.ExitError
		switch {
		case err == nil:
			return 0
		case errors.As(err, &exitErr):
			return exitErr.ExitCode()
		default:
			t.Fatalf("waiting for thorlens-agents: %v", err)
		}
	case <-time.After(limit):
		_ = cmd.Process.Kill()
		t.Fatalf("thorlens-agents did not exit within %v\nstdout:\n%s\nstderr:\n%s", limit, stdout, stderr)
	}
	return 0
}

// Ctrl-C used to kill thorlens-agents at once: the run's registration was
// never ended and nothing said that the run was cut short. The first signal
// now cancels the run, ends its registration and exits non-zero; a second
// one exits at once.
func TestRunHandlesInterruptSignals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("signals cannot be sent to a child process on Windows")
	}

	t.Run("first signal ends the run", func(t *testing.T) {
		lens := newSignalLens(t, false)
		cmd, stdout, stderr := startInterruptibleRun(t, lens)
		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		exitCode := waitExit(t, cmd, 30*time.Second, stdout, stderr)

		if exitCode != 130 {
			t.Errorf("exit code = %d, want 130\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
		}
		if ended := lens.ended(); len(ended) != 1 || ended[0] != "signal-token" {
			t.Errorf("end_agent_run calls carried tokens %q, want one with the run's token", ended)
		}
		if !strings.Contains(stdout.String(), "Investigation Interrupted") || !strings.Contains(stderr.String(), "interrupted") {
			t.Errorf("the run was not reported as interrupted\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
		}
	})

	t.Run("second signal exits at once", func(t *testing.T) {
		lens := newSignalLens(t, true)
		cmd, stdout, stderr := startInterruptibleRun(t, lens)
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		select {
		case <-lens.ending:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("the interrupted run never ended its registration\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
		}
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if exitCode := waitExit(t, cmd, 5*time.Second, stdout, stderr); exitCode != 143 {
			t.Errorf("exit code = %d, want 143\nstdout:\n%s\nstderr:\n%s", exitCode, stdout, stderr)
		}
	})
}
