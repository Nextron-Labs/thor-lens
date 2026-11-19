package storage

import (
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// ScanState describes only the observed lifecycle state of a THOR scan. It is
// deliberately independent of coverage and population eligibility: a scan can
// be complete while still being unsuitable as negative population evidence.
type ScanState string

const (
	ScanStateReceiving ScanState = "receiving"
	ScanStateComplete  ScanState = "complete"
	ScanStatePartial   ScanState = "partial"
	ScanStateUnknown   ScanState = "unknown"
)

// ScanCompletionNotObservable is the completion evidence of what a
// Thunderstorm service sent while it shows no finish: the stream of a service
// names no end of a collection, so that none was observed says nothing.
const (
	ScanCompletionReported      = "reported_complete"
	ScanCompletionNotObserved   = "completion_not_observed"
	ScanCompletionNotObservable = "completion_not_observable"
)

// ScanIdentity is a composite identity. Scan IDs are not assumed to be unique
// across hosts.
type ScanIdentity struct {
	Hostname string
	ScanID   string
}

// ScanFilter is a resolved scan-state predicate. Known contains every scan in
// the current metadata and is used to distinguish unknown events from known
// scan identities that did not match Included.
type ScanFilter struct {
	Included       []ScanIdentity
	Known          []ScanIdentity
	ByState        map[ScanState][]ScanIdentity
	IncludeUnknown bool
	Exclude        bool
	Active         bool
}

type scanStatus struct {
	identity           ScanIdentity
	state              ScanState
	completionEvidence string
	coverage           string
	populationEligible bool
	// kind and serviceHostname are those of timeline.ScanEvidence.
	kind            string
	serviceHostname string
	firstReceivedAt *time.Time
	lastReceivedAt  *time.Time
}

// ScanStateResolver derives event-facing scan state from one immutable metadata
// snapshot. It contains no current-time heuristic and never claims THOR is
// running; "receiving" means that the ingestion lifecycle is open and no
// completion marker has been observed for that known scan.
type ScanStateResolver struct {
	known   map[string]scanStatus
	ordered []scanStatus
}

func NewScanStateResolver(meta *timeline.IngestionMeta) *ScanStateResolver {
	resolver := &ScanStateResolver{known: make(map[string]scanStatus)}
	ambiguous := make(map[string]struct{})
	if meta == nil {
		return resolver
	}
	open := strings.EqualFold(strings.TrimSpace(meta.Lifecycle), "open")
	populationMaterialized := !liveProjectionHasMaterializationGap(meta)
	for _, scan := range meta.Scans {
		identity, ok := normalizedScanIdentity(scan.Hostname, scan.ScanID)
		if !ok {
			continue
		}
		state := ScanStatePartial
		completion := ScanCompletionNotObserved
		kind := strings.TrimSpace(scan.Kind)
		if scan.FinishObserved {
			state = ScanStateComplete
			completion = ScanCompletionReported
		} else {
			if open {
				state = ScanStateReceiving
			}
			if kind != "" {
				completion = ScanCompletionNotObservable
			}
		}
		status := scanStatus{
			identity:           identity,
			state:              state,
			completionEvidence: completion,
			coverage:           strings.TrimSpace(scan.Coverage),
			// Receiver checkpoints describe every committed record, while a
			// bounded live Apply may have materialized only a prefix. Positive
			// evidence in that prefix is valid, but non-matches cannot enter a
			// completed denominator until the queryable projection catches up.
			// Neither a Thunderstorm service nor a collection is a scan of
			// a host, whatever the metadata says of its eligibility.
			populationEligible: scan.PopulationEligible && populationMaterialized && kind == "",
			kind:               kind,
			serviceHostname:    strings.TrimSpace(scan.ServiceHostname),
			firstReceivedAt:    cloneScanTime(scan.FirstReceivedAt),
			lastReceivedAt:     cloneScanTime(scan.LastReceivedAt),
		}
		key := scanIdentityKey(identity.Hostname, identity.ScanID)
		if _, exists := ambiguous[key]; exists {
			continue
		}
		if _, exists := resolver.known[key]; exists {
			// Ambiguous duplicate metadata must not be used to classify evidence.
			delete(resolver.known, key)
			ambiguous[key] = struct{}{}
			continue
		}
		resolver.known[key] = status
	}
	resolver.ordered = make([]scanStatus, 0, len(resolver.known))
	for _, status := range resolver.known {
		resolver.ordered = append(resolver.ordered, status)
	}
	return resolver
}

func liveProjectionHasMaterializationGap(meta *timeline.IngestionMeta) bool {
	if meta == nil || !meta.NetworkReceived || meta.MaterializedRecords >= meta.Records {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(meta.Lifecycle)) {
	case "open", "finalizing":
		return true
	default:
		// Completed static imports and already-published legacy receiver cases
		// do not use the bounded live projection contract.
		return false
	}
}

func ValidScanState(value string) bool {
	switch ScanState(strings.TrimSpace(value)) {
	case ScanStateReceiving, ScanStateComplete, ScanStatePartial, ScanStateUnknown:
		return true
	default:
		return false
	}
}

// EnrichEvent adds scan lifecycle, completion, coverage, and population fields
// from the same metadata snapshot. Unknown events intentionally leave the
// evidence fields empty and eligibility unset.
func (r *ScanStateResolver) EnrichEvent(event *EventRow) {
	if event == nil {
		return
	}
	event.ScanState = string(ScanStateUnknown)
	event.ScanCompletionEvidence = ""
	event.ScanCoverage = ""
	event.ScanPopulationEligible = nil
	event.ScanFirstReceivedAt = nil
	event.ScanLastReceivedAt = nil
	if r == nil {
		return
	}
	identity, ok := normalizedScanIdentity(event.Hostname, event.ScanID)
	if !ok {
		return
	}
	status, ok := r.known[scanIdentityKey(identity.Hostname, identity.ScanID)]
	if !ok {
		return
	}
	event.ScanState = string(status.state)
	event.ScanCompletionEvidence = status.completionEvidence
	event.ScanCoverage = status.coverage
	eligible := status.populationEligible
	event.ScanPopulationEligible = &eligible
	event.ScanFirstReceivedAt = cloneScanTime(status.firstReceivedAt)
	event.ScanLastReceivedAt = cloneScanTime(status.lastReceivedAt)
}

func (r *ScanStateResolver) EnrichEvents(events []EventRow) {
	for index := range events {
		r.EnrichEvent(&events[index])
	}
}

// ResolveFilter converts public state values into exact composite identities.
// Unknown also matches missing identities and identified events absent from the
// metadata snapshot.
func (r *ScanStateResolver) ResolveFilter(states []string, exclude bool) *ScanFilter {
	filter := &ScanFilter{
		Exclude: exclude, Active: len(states) > 0,
		ByState: make(map[ScanState][]ScanIdentity),
	}
	selected := make(map[ScanState]struct{}, len(states))
	for _, state := range states {
		selected[ScanState(strings.TrimSpace(state))] = struct{}{}
	}
	if _, ok := selected[ScanStateUnknown]; ok {
		filter.IncludeUnknown = true
	}
	if r == nil {
		return filter
	}
	filter.Known = make([]ScanIdentity, 0, len(r.ordered))
	for _, status := range r.ordered {
		filter.Known = append(filter.Known, status.identity)
		filter.ByState[status.state] = append(filter.ByState[status.state], status.identity)
		if _, ok := selected[status.state]; ok {
			filter.Included = append(filter.Included, status.identity)
		}
	}
	return filter
}

func normalizedScanIdentity(hostname, scanID string) (ScanIdentity, bool) {
	hostname = strings.ToLower(strings.TrimSpace(hostname))
	scanID = strings.TrimSpace(scanID)
	if hostname == "" || scanID == "" {
		return ScanIdentity{}, false
	}
	return ScanIdentity{Hostname: hostname, ScanID: scanID}, true
}

func scanIdentityKey(hostname, scanID string) string {
	return strings.ToLower(strings.TrimSpace(hostname)) + "\x00" + strings.TrimSpace(scanID)
}

func cloneScanTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}
