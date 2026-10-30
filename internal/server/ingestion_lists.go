package server

import (
	"errors"
	"net/http"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// ingestionLists selects the lists that grow with the scans of a case that a
// polled response carries: the per-scan and per-source lists of the ingestion
// metadata and of the receiver status in the app state, and the hostnames and
// source files of a case summary. A receiver case has an entry per THOR scan
// in these lists, megabytes for a fleet, and the web UI polls these responses
// every few seconds.
type ingestionLists struct {
	scans   bool
	sources bool
	// hostnames and sourceFiles select the case summary's lists of these
	// names. The case metadata always carries them.
	hostnames   bool
	sourceFiles bool
}

// The defaults follow what the web UI reads. The case list and the case
// metadata derive scan states and host coverage from the scan list, and the
// case list shows the hostnames and source files. The app state is read for
// the active case's name and the receiver's counters; the Receiver panel polls
// the receiver's lists from /api/ingest. Nothing reads the sources of a case.
var (
	appStateIngestionLists = ingestionLists{}
	caseListIngestionLists = ingestionLists{scans: true, hostnames: true, sourceFiles: true}
	caseMetaIngestionLists = ingestionLists{scans: true}
)

// requestedIngestionLists adds the lists that a client asks for with include,
// a comma-separated list of scans, sources, hostnames and source_files, to
// defaults.
func requestedIngestionLists(r *http.Request, defaults ingestionLists) (ingestionLists, error) {
	lists := defaults
	for _, raw := range r.URL.Query()["include"] {
		for _, value := range splitTrimmed(raw, ",") {
			switch value {
			case "scans":
				lists.scans = true
			case "sources":
				lists.sources = true
			case "hostnames":
				lists.hostnames = true
			case "source_files":
				lists.sourceFiles = true
			default:
				return ingestionLists{}, errors.New("include must contain only scans, sources, hostnames or source_files")
			}
		}
	}
	return lists, nil
}

// apply returns a shallow copy of meta without the lists that are not
// selected. The copy shares the other lists with meta, which may be cached:
// callers only encode it.
func (lists ingestionLists) apply(meta *timeline.IngestionMeta) *timeline.IngestionMeta {
	if meta == nil {
		return nil
	}
	trimmed := *meta
	if !lists.scans {
		trimmed.Scans = nil
	}
	if !lists.sources {
		trimmed.Sources = nil
	}
	return &trimmed
}

// applyToReceiver returns state with a copy of its session that leaves out
// the lists that are not selected. The copy shares the other lists.
func (lists ingestionLists) applyToReceiver(state ingestionServiceDTO) ingestionServiceDTO {
	if state.Session == nil {
		return state
	}
	session := *state.Session
	if !lists.scans {
		session.Scans = nil
	}
	if !lists.sources {
		session.Sources = nil
	}
	state.Session = &session
	return state
}
