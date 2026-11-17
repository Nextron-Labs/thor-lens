//go:build windows || aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package filelock

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	holdLockEnv = "FILELOCK_TEST_HOLD"
	// holdSharedEnv makes the child take the lock with AcquireShared.
	holdSharedEnv = "FILELOCK_TEST_HOLD_SHARED"
)

// TestHoldLockHelperProcess is the child process of the cross-process tests,
// not a test of its own. It takes the lock named by holdLockEnv, reports that on
// stdout and holds the lock until its stdin is closed.
func TestHoldLockHelperProcess(t *testing.T) {
	path, ok := os.LookupEnv(holdLockEnv)
	if !ok {
		t.Skip("child process of the cross-process lock tests")
	}
	acquire := Acquire
	if os.Getenv(holdSharedEnv) != "" {
		acquire = AcquireShared
	}
	lock, err := acquire(path)
	if err != nil {
		fmt.Printf("error: %v\n", err)
		os.Exit(2)
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
	_ = lock.Close()
	os.Exit(0)
}

// startLockHolder starts a child process that holds the lock on path. Closing
// the returned writer makes the child release the lock and exit.
func startLockHolder(t *testing.T, path string, env ...string) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldLockHelperProcess$")
	cmd.Env = append(append(os.Environ(), holdLockEnv+"="+path), env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start lock holder: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	lines := make(chan string, 16)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	timeout := time.After(30 * time.Second)
	for {
		select {
		case line, open := <-lines:
			switch {
			case !open:
				t.Fatal("lock holder exited without taking the lock")
			case line == "locked":
				return cmd, stdin
			case strings.HasPrefix(line, "error:"):
				t.Fatalf("lock holder could not take the lock: %s", line)
			}
		case <-timeout:
			t.Fatal("timed out waiting for the lock holder to take the lock")
		}
	}
}

func TestLockIsHeldAcrossProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	holder, release := startLockHolder(t, path)

	if lock, err := Acquire(path); !errors.Is(err, ErrLocked) {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("Acquire() while another process holds the lock: error = %v, want ErrLocked", err)
	}

	if err := release.Close(); err != nil {
		t.Fatal(err)
	}
	if err := holder.Wait(); err != nil {
		t.Fatalf("lock holder exit: %v", err)
	}
	lock, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire() after the holder released the lock: %v", err)
	}
	_ = lock.Close()
}

func TestHeldReportsALockAnotherProcessHolds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	holder, release := startLockHolder(t, path)
	if held, err := Held(path); !held || err != nil {
		t.Fatalf("Held() while another process holds the lock = %v, %v; want true, nil", held, err)
	}
	if err := release.Close(); err != nil {
		t.Fatal(err)
	}
	if err := holder.Wait(); err != nil {
		t.Fatalf("lock holder exit: %v", err)
	}
	if held, err := Held(path); held || err != nil {
		t.Fatalf("Held() after the holder released the lock = %v, %v; want false, nil", held, err)
	}
}

// A process that finds the lock held learns which process holds it. On
// Windows this reads the owner text past the byte the holder has locked.
func TestLockedErrorNamesTheHoldingProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	holder, _ := startLockHolder(t, path)

	lock, err := Acquire(path)
	if lock != nil {
		_ = lock.Close()
	}
	var locked *LockedError
	if !errors.As(err, &locked) || !errors.Is(err, ErrLocked) {
		t.Fatalf("Acquire() while another process holds the lock: error = %v, want a *LockedError", err)
	}
	if want := fmt.Sprintf("pid=%d started=", holder.Process.Pid); !strings.HasPrefix(locked.Owner, want) {
		t.Fatalf("owner = %q, want the holding process (%q...)", locked.Owner, want)
	}
	if want := "(held by " + locked.Owner + ")"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to contain %q", err, want)
	}
}

// TestLockIsReleasedWhenTheOwnerDies pins the property the callers rely on: a
// process that is killed leaves no stale lock behind.
func TestLockIsReleasedWhenTheOwnerDies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	holder, _ := startLockHolder(t, path)

	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = holder.Wait()

	// Unix releases the lock together with the process. Windows documents that
	// it can take a moment.
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 100
	}
	var err error
	for range attempts {
		var lock *Lock
		if lock, err = Acquire(path); err == nil {
			_ = lock.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("Acquire() after the owner was killed: %v", err)
}

func TestAcquireRefusesASymlinkedLockFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink permissions are platform-specific")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "test.lock")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	lock, err := Acquire(link)
	if err == nil {
		_ = lock.Close()
		t.Fatal("Acquire() followed a symlinked lock file")
	}

	// The target of the link was neither written to nor re-moded.
	data, readErr := os.ReadFile(target)
	if readErr != nil || string(data) != "untouched" {
		t.Fatalf("symlink target = %q, %v; want it untouched", data, readErr)
	}
	info, statErr := os.Stat(target)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("symlink target mode = %v, want 0644", info.Mode().Perm())
	}
}

// A shared lock that another process holds lets this one share it, and keeps
// the exclusive lock from it, until that process lets go.
func TestSharedLockIsSharedAcrossProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	holder, release := startLockHolder(t, path, holdSharedEnv+"=1")

	shared, err := AcquireShared(path)
	if err != nil {
		t.Fatalf("AcquireShared() while another process holds it shared: %v", err)
	}
	_ = shared.Close()
	if lock, err := Acquire(path); !errors.Is(err, ErrLocked) {
		if lock != nil {
			_ = lock.Close()
		}
		t.Fatalf("Acquire() while another process holds the lock shared: error = %v, want ErrLocked", err)
	}
	if held, err := Held(path); !held || err != nil {
		t.Fatalf("Held() while another process holds the lock shared = %v, %v; want true, nil", held, err)
	}

	if err := release.Close(); err != nil {
		t.Fatal(err)
	}
	if err := holder.Wait(); err != nil {
		t.Fatalf("lock holder exit: %v", err)
	}
	lock, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire() after the shared holder released the lock: %v", err)
	}
	_ = lock.Close()
}

// An exclusive lock that another process holds keeps the shared lock from
// this one, which learns the holder.
func TestSharedLockWaitsForNoExclusiveHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	holder, _ := startLockHolder(t, path)

	shared, err := AcquireShared(path)
	if shared != nil {
		_ = shared.Close()
	}
	var locked *LockedError
	if !errors.As(err, &locked) {
		t.Fatalf("AcquireShared() while another process holds the lock: error = %v, want a *LockedError", err)
	}
	if want := fmt.Sprintf("pid=%d started=", holder.Process.Pid); !strings.HasPrefix(locked.Owner, want) {
		t.Fatalf("owner = %q, want the holding process (%q...)", locked.Owner, want)
	}
}
