package ingest

import (
	"net"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// A THOR Thunderstorm service scans the files that collectors submit to it
// and sends one log stream for all of them. Its own records (startup, the
// module that serves samples, its report) carry the service's host name and
// scan ID. A finding carries the name of the host that submitted the file,
// and as scan ID
//
//   - in THOR 10 the scan ID of the service, and
//   - in THOR 11 the scan ID of the service with a counter per sample
//     appended (S-e6Zf4XwENfo-3).
//
// The receiver tells the service from its module and then keeps the findings
// of each submitting host as one collection, under the service's scan ID: the
// sample counter is folded away, so that a host's findings are one unit and
// not a scan per finding. The records are stored as they were received.
//
// A collection is not a scan of its host: it covers the files that a
// collector submitted, and the stream names neither its start nor its end.
// Neither it nor the service is ever population eligible (see
// ScanPopulationEligible).

// isThunderstormServiceRecord reports whether envelope is a record of the
// module that serves samples: "Thunderstorm" in THOR 10 and "HTTPServer" in
// THOR 11. Only a Thunderstorm service loads it, and it logs "Starting
// module" before it takes the first sample.
func isThunderstormServiceRecord(envelope recordEnvelope) bool {
	return envelope.Meta.Module == "Thunderstorm" || envelope.Meta.Module == "HTTPServer"
}

// indexThunderstormServices sets r.services from the scans of the session:
// the scan ID of each service, by which later findings are recognized. A
// collection names its service too, so the index outlives a removed service
// scan. The caller holds r.mu, or is Open.
func (r *Receiver) indexThunderstormServices() {
	services := make(map[string]string)
	for _, scan := range r.state.Scans {
		if scan != nil && scan.Kind == timeline.ScanKindThunderstormService {
			services[scan.ScanID] = scan.Hostname
		}
	}
	for _, scan := range r.state.Scans {
		if scan == nil || scan.Kind != timeline.ScanKindThunderstormCollection {
			continue
		}
		if _, known := services[scan.ScanID]; !known {
			services[scan.ScanID] = scan.ServiceHostname
		}
	}
	r.services = services
	r.thunderstorm.Store(len(services) > 0)
}

// sampleScanBase returns the scan ID of the Thunderstorm service that scanID
// names with a sample counter appended, if the session knows that service.
func (r *Receiver) sampleScanBase(scanID string) (string, bool) {
	base, _, ok := timeline.SplitSampleScanID(scanID)
	if !ok {
		return "", false
	}
	r.mu.RLock()
	_, known := r.services[base]
	r.mu.RUnlock()
	return base, known
}

// classifyThunderstormLocked sets the kind of scan from envelope, a record of
// it: the scan of a Thunderstorm service once the service's module logs, and
// a collection when a scan starts under the scan ID of a known service. A
// service found only now turns the scans that share its scan ID into its
// collections. The caller holds r.mu, or is Open.
func (r *Receiver) classifyThunderstormLocked(scan *manifestScan, created bool, envelope recordEnvelope) {
	if isThunderstormServiceRecord(envelope) && scan.Kind != timeline.ScanKindThunderstormService {
		scan.Kind, scan.ServiceHostname = timeline.ScanKindThunderstormService, ""
		if r.services == nil {
			r.services = make(map[string]string)
		}
		if _, known := r.services[scan.ScanID]; !known {
			r.services[scan.ScanID] = scan.Hostname
			r.thunderstorm.Store(true)
			for key, other := range r.state.Scans {
				if other != scan && other.Kind == "" && other.ScanID == scan.ScanID {
					other.Kind, other.ServiceHostname = timeline.ScanKindThunderstormCollection, scan.Hostname
					r.dirtyKeys[key] = struct{}{}
				}
			}
		}
		return
	}
	if !created || scan.Kind != "" {
		return
	}
	if service, known := r.services[scan.ScanID]; known {
		scan.Kind, scan.ServiceHostname = timeline.ScanKindThunderstormCollection, service
	}
}

// markThunderstormConnectionLocked notes that connection is one of a
// Thunderstorm service once it carried a record of the scan key that is a
// service or a collection. The scan limit per connection then no longer
// applies to it (see scanLimitRefusalLocked). The caller holds r.mu.
func (r *Receiver) markThunderstormConnectionLocked(connection net.Conn, key string) {
	if connection == nil || !r.thunderstorm.Load() {
		return
	}
	if scan := r.state.Scans[key]; scan == nil || scan.Kind == "" {
		return
	}
	r.connectionsMu.Lock()
	if state := r.connections[connection]; state != nil {
		state.thunderstorm = true
	}
	r.connectionsMu.Unlock()
}
