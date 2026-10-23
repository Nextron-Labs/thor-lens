package server

import (
	"errors"
	"net/http"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// ingestionLists selects the per-scan and per-source lists of the ingestion
// metadata that a case summary response carries. A receiver case has an entry
// per THOR scan in each list, megabytes for a fleet, and the web UI polls these
// responses every few seconds.
type ingestionLists struct {
	scans   bool
	sources bool
}

// The defaults follow what the web UI reads. The case list and the case
// metadata derive scan states and host coverage from the scan list. The app
// state is read only for the active case's name. Nothing reads the sources.
var (
	appStateIngestionLists = ingestionLists{}
	caseListIngestionLists = ingestionLists{scans: true}
	caseMetaIngestionLists = ingestionLists{scans: true}
)

// requestedIngestionLists adds the lists that a client asks for with
// include=scans, include=sources, or include=scans,sources to defaults.
func requestedIngestionLists(r *http.Request, defaults ingestionLists) (ingestionLists, error) {
	lists := defaults
	for _, raw := range r.URL.Query()["include"] {
		for _, value := range splitTrimmed(raw, ",") {
			switch value {
			case "scans":
				lists.scans = true
			case "sources":
				lists.sources = true
			default:
				return ingestionLists{}, errors.New("include must contain only scans or sources")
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
