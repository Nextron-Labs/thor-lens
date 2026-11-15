package server

import (
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

// IngestLimits are the network receiver's limits on what senders store (see
// ingest.Config). A zero scan or diagnostics limit takes the receiver's
// default; a zero session limit or free space is off.
type IngestLimits struct {
	MaxScans              int
	MaxScansPerConnection int
	MaxDiagnosticBytes    int64
	MaxSessionBytes       int64
	MinFreeBytes          int64
}

func (l IngestLimits) validate() error {
	if l.MaxScans < 0 || l.MaxScans > ingest.MaximumScans {
		return fmt.Errorf("--ingest-max-scans must be between 1 and %d", ingest.MaximumScans)
	}
	if l.MaxScansPerConnection < 0 || (l.MaxScans > 0 && l.MaxScansPerConnection > l.MaxScans) {
		return fmt.Errorf("--ingest-max-scans-per-connection must be between 1 and --ingest-max-scans")
	}
	if l.MaxDiagnosticBytes < 0 || l.MaxSessionBytes < 0 || l.MinFreeBytes < 0 {
		return fmt.Errorf("--ingest-max-diagnostics-mib, --ingest-max-session-mib and --ingest-min-free-mib must not be negative")
	}
	return nil
}

// apply sets the limits on cfg, with the free space of the volume that
// holds the session, which both the free-space limit and a full disk need.
func (l IngestLimits) apply(cfg *ingest.Config) {
	cfg.MaxScans = l.MaxScans
	cfg.MaxScansPerConnection = l.MaxScansPerConnection
	cfg.MaxDiagnosticBytes = l.MaxDiagnosticBytes
	cfg.MaxSessionBytes = l.MaxSessionBytes
	cfg.MinFreeBytes = l.MinFreeBytes
	cfg.FreeSpace = receiverFreeSpace
}

func receiverFreeSpace(path string) (uint64, error) {
	volume, err := storageVolumeForPath(path)
	if err != nil {
		return 0, err
	}
	return volume.AvailableBytes, nil
}
