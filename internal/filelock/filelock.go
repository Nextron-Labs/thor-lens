// Package filelock holds an exclusive advisory lock on a file for as long as a
// process keeps the lock open. On Unix (flock) and Windows (LockFileEx) the
// kernel owns the lock, so it ends when the Lock is closed or the process dies,
// however it dies, and there is no stale lock to clean up. Platforms with
// neither fall back to an owner file that a crash leaves behind and that is
// never stolen automatically.
package filelock

import (
	"errors"
	"strconv"
	"time"
)

// ErrLocked reports that another owner holds the lock: another process, or
// another Lock in this process.
var ErrLocked = errors.New("file is locked by another owner")

func quoteOwner(pid int, started time.Time) string {
	return "pid=" + strconv.Itoa(pid) + " started=" + started.UTC().Format(time.RFC3339Nano) + "\n"
}
