package server

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// releaseFolderPrefix starts the name of the folder that every release
// archive unpacks into, such as thorlens_0.11.0_linux_amd64.
const releaseFolderPrefix = "thorlens_"

// maxCasesElsewhere bounds the folders that are named to the user.
const maxCasesElsewhere = 3

// CasesElsewhere is a release folder next to the data directory that holds
// cases, most likely of the version used before.
type CasesElsewhere struct {
	DataDir string `json:"data_dir"`
	Cases   int    `json:"cases"`
	// Command starts THOR Lens with these cases.
	Command string `json:"command"`

	lastUsed time.Time
}

// FindCasesElsewhere explains an empty case list after an upgrade. Each
// release unpacks into a folder of its own and keeps its cases there unless
// --data-dir names another place, so a new version started in its folder does
// not see the cases of the old one. While the case list is empty, it returns
// the release folders next to the data directory that hold cases, the one
// used last first. It only reads directory entries and never opens a case.
//
// A service gets none: its data directory was chosen on purpose, and the
// start page would name folders of its system to others.
func FindCasesElsewhere(cfg Config) []CasesElsewhere {
	if cfg.OperatingMode() != ModeWorkstation || cfg.DataDir == "" || cfg.CaseDir != "" ||
		filepath.Clean(cfg.CasesDir) != filepath.Join(cfg.DataDir, "cases") {
		return nil
	}
	if count, _ := countCases(cfg.CasesDir); count > 0 {
		return nil
	}

	// Windows extracts an archive into a folder of the archive's name, so the
	// release folder can be in another one of the same name.
	parent := filepath.Dir(cfg.DataDir)
	if strings.HasPrefix(filepath.Base(parent), releaseFolderPrefix) {
		parent = filepath.Dir(parent)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil
	}
	var found []CasesElsewhere
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), releaseFolderPrefix) {
			continue
		}
		folder := filepath.Join(parent, entry.Name())
		for _, dataDir := range []string{folder, filepath.Join(folder, entry.Name())} {
			if dataDir == filepath.Clean(cfg.DataDir) {
				continue
			}
			if count, lastUsed := countCases(filepath.Join(dataDir, "cases")); count > 0 {
				found = append(found, CasesElsewhere{
					DataDir: dataDir, Cases: count, Command: serveCommand(dataDir), lastUsed: lastUsed,
				})
			}
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].lastUsed.After(found[j].lastUsed) })
	if len(found) > maxCasesElsewhere {
		found = found[:maxCasesElsewhere]
	}
	return found
}

// countCases returns the number of cases in casesDir and when one of them was
// last imported or opened.
func countCases(casesDir string) (int, time.Time) {
	entries, err := os.ReadDir(casesDir)
	if err != nil {
		return 0, time.Time{}
	}
	count := 0
	var lastUsed time.Time
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		caseDir := filepath.Join(casesDir, entry.Name())
		meta, err := os.Lstat(filepath.Join(caseDir, "meta.json"))
		if err != nil || !meta.Mode().IsRegular() {
			continue
		}
		count++
		if meta.ModTime().After(lastUsed) {
			lastUsed = meta.ModTime()
		}
		if opened := caseLastOpened(caseDir); opened != nil && opened.After(lastUsed) {
			lastUsed = *opened
		}
	}
	return count, lastUsed
}

// serveCommand is the command, typed in the folder of the binary, that starts
// THOR Lens with dataDir.
func serveCommand(dataDir string) string {
	if runtime.GOOS == "windows" {
		return `.\thorlens.exe serve --data-dir "` + dataDir + `"`
	}
	if strings.ContainsFunc(dataDir, func(r rune) bool {
		return !strings.ContainsRune("/._-+:@%,", r) &&
			!(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}) {
		dataDir = "'" + strings.ReplaceAll(dataDir, "'", `'\''`) + "'"
	}
	return "./thorlens serve --data-dir " + dataDir
}
