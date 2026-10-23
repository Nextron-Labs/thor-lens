//go:build unix

package cli

import (
	"context"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// SIGTERM, as `kill` and service managers send it, cancels the import context
// instead of ending the process, and names the signal as the cause.
func TestInterruptContextCancelsImportOnSIGTERM(t *testing.T) {
	ctx, stop := interruptContext(context.Background())
	defer stop()

	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("SIGTERM did not cancel the import context")
	}
	if cause := context.Cause(ctx); cause == nil || !strings.Contains(cause.Error(), "interrupted by signal: terminated") {
		t.Errorf("context.Cause() = %v, want the signal", cause)
	}
}
