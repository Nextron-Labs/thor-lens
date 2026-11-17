// Package filelock holds an exclusive advisory lock on a file for as long as a
// process keeps the lock open. On Unix (flock) and Windows (LockFileEx) the
// kernel owns the lock, so it ends when the Lock is closed or the process dies,
// however it dies, and there is no stale lock to clean up. Platforms with
// neither fall back to an owner file that a crash leaves behind and that is
// never stolen automatically.
//
// The holder writes its owner text, "pid=<pid> started=<time>", into the lock
// file, and Acquire reports it when another owner holds the lock.
//
// AcquireShared takes the lock as one of any number of shared owners, which
// write no owner text. Acquire fails while a shared owner holds the lock, and
// AcquireShared fails while an owner holds it through Acquire. Platforms with
// neither flock nor LockFileEx have no shared lock.
//
// Held reports whether an owner holds a lock without taking it: it neither
// creates nor writes the lock file, whose modification time therefore stays
// the time its holder took it, and a missing lock file is not held. Where the
// kernel owns the lock, Held takes it for a moment when it is free, so an
// Acquire at that very moment fails as if it were held.
package filelock

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// ErrLocked reports that another owner holds the lock: another process, or
// another Lock in this process. Acquire and AcquireShared return it as a
// *LockedError.
var ErrLocked = errors.New("file is locked by another owner")

// LockedError is the error Acquire returns when another owner holds the lock.
// It matches ErrLocked.
type LockedError struct {
	// Owner is the holder's owner text, "pid=<pid> started=<time>", or empty
	// when it cannot be read: the holder has not written it yet, or it is a
	// version that wrote it where it cannot be read (see lock_windows.go).
	Owner string
}

func (e *LockedError) Error() string {
	if e.Owner == "" {
		return ErrLocked.Error()
	}
	return ErrLocked.Error() + " (held by " + e.Owner + ")"
}

func (e *LockedError) Is(target error) bool { return target == ErrLocked }

func quoteOwner(pid int, started time.Time) string {
	return "pid=" + strconv.Itoa(pid) + " started=" + started.UTC().Format(time.RFC3339Nano) + "\n"
}

// maxOwnerBytes is more than quoteOwner writes.
const maxOwnerBytes = 128

// readOwner returns the owner text that quoteOwner wrote at offset in file,
// without its newline, or "" when file holds no complete owner text there.
func readOwner(file *os.File, offset int64) string {
	buffer := make([]byte, maxOwnerBytes)
	n, _ := file.ReadAt(buffer, offset)
	line, _, complete := bytes.Cut(buffer[:n], []byte("\n"))
	if !complete {
		return ""
	}
	pid, started, ok := strings.Cut(string(line), " ")
	if !ok {
		return ""
	}
	pid, pidOK := strings.CutPrefix(pid, "pid=")
	started, startedOK := strings.CutPrefix(started, "started=")
	if !pidOK || !startedOK {
		return ""
	}
	if _, err := strconv.Atoi(pid); err != nil {
		return ""
	}
	if _, err := time.Parse(time.RFC3339Nano, started); err != nil {
		return ""
	}
	return string(line)
}
