package server

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestIsAddrInUse(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "EADDRINUSE", err: &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}, want: true},
		{name: "WSAEADDRINUSE", err: &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", wsaeAddrInUse)}, want: true},
		{name: "permission denied", err: &net.OpError{Op: "listen", Err: os.NewSyscallError("bind", syscall.EACCES)}, want: false},
		{name: "other error", err: errors.New("boom"), want: false},
		{name: "nil", err: nil, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := isAddrInUse(test.err); got != test.want {
				t.Fatalf("isAddrInUse(%v) = %v, want %v", test.err, got, test.want)
			}
		})
	}
}

func TestListenLoopbackNamesTheFlagForABusyPort(t *testing.T) {
	port := occupyLoopbackPort(t)

	_, err := listenLoopback("MCP", "--mcp-port", port)

	address := fmt.Sprintf("127.0.0.1:%d", port)
	if err == nil || !strings.Contains(err.Error(), "MCP address "+address+" is already in use") || !strings.Contains(err.Error(), "--mcp-port") {
		t.Fatalf("listenLoopback() error = %v, want it to name %s and --mcp-port", err, address)
	}
}

func TestListenLoopbackKeepsOtherErrors(t *testing.T) {
	_, err := listenLoopback("web interface", "--port", -1)

	if err == nil || strings.Contains(err.Error(), "already in use") || !strings.Contains(err.Error(), "127.0.0.1:-1") {
		t.Fatalf("listenLoopback() error = %v, want the underlying listen error for 127.0.0.1:-1", err)
	}
}

func TestListenForServiceBindsOnlyThePortsTheConfigurationUses(t *testing.T) {
	webPort := freeLoopbackPort(t)
	mcpPort := freeLoopbackPort(t)
	for mcpPort == webPort { // the system may hand out the port it just got back
		mcpPort = freeLoopbackPort(t)
	}
	tests := []struct {
		name         string
		cfg          Config
		wantSeparate bool
	}{
		{name: "MCP on the web port", cfg: Config{Port: webPort, MCPPort: -1}},
		{name: "MCP explicitly on the web port", cfg: Config{Port: webPort, MCPPort: webPort}},
		{name: "MCP disabled", cfg: Config{Port: webPort, MCPPort: 0}},
		{name: "MCP on its own port", cfg: Config{Port: webPort, MCPPort: mcpPort}, wantSeparate: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			listeners, err := listenForService(test.cfg)
			if err != nil {
				t.Fatalf("listenForService() error = %v", err)
			}
			defer listeners.close()
			if got := listeners.web.Addr().String(); got != fmt.Sprintf("127.0.0.1:%d", webPort) {
				t.Fatalf("web listener = %s, want 127.0.0.1:%d", got, webPort)
			}
			if (listeners.mcp != nil) != test.wantSeparate {
				t.Fatalf("separate MCP listener = %v, want present=%v", listeners.mcp, test.wantSeparate)
			}
			if test.wantSeparate && listeners.mcp.Addr().String() != fmt.Sprintf("127.0.0.1:%d", mcpPort) {
				t.Fatalf("MCP listener = %s, want 127.0.0.1:%d", listeners.mcp.Addr(), mcpPort)
			}
		})
	}
}
