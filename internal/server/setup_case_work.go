package server

import (
	"os"
	"path/filepath"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/rs/zerolog/log"
)

// The case list says how much work each case holds, so that a case nobody has
// touched since its import can be told from one that was worked on. Counting
// opens the case's two SQLite files (see storage.ReadCaseWorkCounts), which
// the list would otherwise do for every case on every load, and the start
// page loads the list about every poll while a receiver takes records. The
// counts are therefore kept until one of the files changes.

// caseWorkFiles are the files whose size and modification time decide whether
// a case's work has to be counted again: the two databases and their
// write-ahead logs.
var caseWorkFiles = [...]string{
	"annotations.sqlite", "annotations.sqlite-wal",
	"agent_status.sqlite", "agent_status.sqlite-wal",
}

type caseWorkFileState struct {
	exists  bool
	size    int64
	modTime time.Time
}

type caseWorkState [len(caseWorkFiles)]caseWorkFileState

type cachedCaseWork struct {
	state  caseWorkState
	counts storage.CaseWorkCounts
}

func caseWorkStateOf(caseDir string) caseWorkState {
	var state caseWorkState
	for i, name := range caseWorkFiles {
		if info, err := os.Lstat(filepath.Join(caseDir, name)); err == nil {
			state[i] = caseWorkFileState{exists: true, size: info.Size(), modTime: info.ModTime()}
		}
	}
	return state
}

// addSavedWork sets SavedWork on the listed cases. A case that this service
// or another THOR Lens process has open gets none: its databases are that
// process's to write, as for the removal preview. Neither does a case whose
// work cannot be counted; the list is answered without it.
func (h *caseHost) addSavedWork(cases []caseSummary) {
	h.runtimeMu.RLock()
	openDir := ""
	if h.runtime != nil {
		openDir = h.runtime.caseDir
	}
	h.runtimeMu.RUnlock()

	h.caseWorkMu.Lock()
	defer h.caseWorkMu.Unlock()
	// Only the listed cases are kept, so that a deleted case leaves nothing.
	kept := make(map[string]cachedCaseWork, len(cases))
	for i := range cases {
		caseDir := filepath.Join(h.casesDir, cases[i].Name)
		if (openDir != "" && sameCaseDirectory(openDir, caseDir)) || caseOpenElsewhere(caseDir) {
			continue
		}
		state := caseWorkStateOf(caseDir)
		cached, ok := h.caseWork[caseDir]
		if !ok || cached.state != state {
			counts, err := storage.ReadCaseWorkCounts(caseDir)
			if err != nil {
				log.Warn().Err(err).Str("case", cases[i].Name).Msg("Could not count the work saved in a case")
				continue
			}
			cached = cachedCaseWork{state: state, counts: counts}
		}
		kept[caseDir] = cached
		counts := cached.counts
		cases[i].SavedWork = &counts
	}
	h.caseWork = kept
}
