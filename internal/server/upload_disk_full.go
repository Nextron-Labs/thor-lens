package server

import "github.com/NextronSystems/thor-lens/internal/ingest"

// isDiskFull reports whether err is the operating system's "disk full",
// as the network receiver recognises it.
func isDiskFull(err error) bool {
	return ingest.IsDiskFull(err)
}
