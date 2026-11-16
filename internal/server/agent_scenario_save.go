package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/rs/zerolog/log"
)

// Saving a scenario from the editor: the save names the content it was loaded
// from and is refused when the file changed since, and a built-in scenario is
// copied to a backup before it is replaced.

const (
	// scenarioBackupDir, under the scenario directory, holds the backups.
	// scenario.LoadDir skips sub-directories whose name starts with ".", and
	// ".bak" is not a scenario extension, so a backup is never listed or run.
	scenarioBackupDir = ".backups"
	// scenarioBackupsKept is how many backups of one scenario file are kept:
	// a save that makes one more removes the oldest.
	scenarioBackupsKept = 5
	// builtInScenarioDir is the sub-directory of the built-in scenarios.
	builtInScenarioDir = "built-in"
	// scenarioBackupTimeLayout names a backup by the UTC time of the save. It
	// has a fixed width, so the names of one file's backups sort by age.
	scenarioBackupTimeLayout = "20060102T150405.000000000Z"
)

// scenarioSaveMu makes the base check, the backup and the replacement of a
// save one step for the saves of this process.
var scenarioSaveMu sync.Mutex

// scenarioContentHash identifies the content of a scenario file: the editor
// loads it with the content and sends it back with a save.
func scenarioContentHash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// ScenarioBackup names the copy a save kept of the file it replaced.
type ScenarioBackup struct {
	// Path is relative to the scenario directory and slash-separated.
	Path string `json:"path"`
	// Kept is how many backups of one scenario are kept.
	Kept int `json:"kept"`
}

// ScenarioSaveResult is what a save wrote: the scenario, the hash of the new
// content, and the backup of a built-in scenario, if one was made.
type ScenarioSaveResult struct {
	Scenario *scenario.Scenario
	Hash     string
	Backup   *ScenarioBackup
}

// isBuiltInScenario reports whether a client path names a built-in scenario.
func isBuiltInScenario(clientPath string) bool {
	first, _, _ := strings.Cut(clientPath, "/")
	return first == builtInScenarioDir
}

// backupScenario writes current, the content of the scenario file at
// clientPath, to a new backup with permissions perm, removes the oldest
// backups of that file beyond scenarioBackupsKept, and returns the client
// path of the new backup.
func (s *AgentService) backupScenario(clientPath string, current []byte, perm os.FileMode) (string, error) {
	root, err := filepath.Abs(s.scenarioDir)
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	relativeDir := path.Join(scenarioBackupDir, path.Dir(clientPath))
	dir := filepath.Join(root, filepath.FromSlash(relativeDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}

	// The earlier backups of this file, oldest first.
	prefix := path.Base(clientPath) + "."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var backups []string
	var newest time.Time
	for _, entry := range entries {
		stamp, ok := strings.CutSuffix(strings.TrimPrefix(entry.Name(), prefix), ".bak")
		if !ok || !strings.HasPrefix(entry.Name(), prefix) || !entry.Type().IsRegular() {
			continue
		}
		saved, err := time.Parse(scenarioBackupTimeLayout, stamp)
		if err != nil {
			continue
		}
		backups = append(backups, entry.Name())
		if saved.After(newest) {
			newest = saved
		}
	}
	sort.Strings(backups)

	// The new backup sorts after the others even if the clock went back.
	stamp := time.Now().UTC()
	if !stamp.After(newest) {
		stamp = newest.Add(time.Nanosecond)
	}
	name := prefix + stamp.Format(scenarioBackupTimeLayout) + ".bak"
	if err := writeFileAtomic(filepath.Join(dir, name), current, perm); err != nil {
		return "", err
	}

	backups = append(backups, name)
	for len(backups) > scenarioBackupsKept {
		if err := os.Remove(filepath.Join(dir, backups[0])); err != nil {
			// The save goes on: an old backup too many is no loss.
			log.Warn().Err(err).Str("backup", backups[0]).Msg("Could not remove an old scenario backup")
		}
		backups = backups[1:]
	}
	return path.Join(relativeDir, name), nil
}

// saveScenarioFile replaces the scenario file at resolvedPath, whose client
// path is clientPath, with content after checking baseHash and backing up a
// built-in scenario. An empty baseHash skips the check.
func (s *AgentService) saveScenarioFile(resolvedPath, clientPath string, content []byte, baseHash string) (string, *ScenarioBackup, error) {
	scenarioSaveMu.Lock()
	defer scenarioSaveMu.Unlock()

	info, err := os.Stat(resolvedPath)
	if err != nil {
		return "", nil, agentErrorf(fileErrorKind(err), "failed to inspect scenario: %w", err)
	}
	current, err := os.ReadFile(resolvedPath)
	if err != nil {
		return "", nil, agentErrorf(fileErrorKind(err), "failed to read scenario: %w", err)
	}
	if baseHash != "" && baseHash != scenarioContentHash(current) {
		return "", nil, agentErrorf(errAgentConflict, "the scenario file changed on disk after it was loaded; reload it and apply your changes again")
	}

	var backup *ScenarioBackup
	if isBuiltInScenario(clientPath) && string(current) != string(content) {
		backupPath, err := s.backupScenario(clientPath, current, info.Mode().Perm())
		if err != nil {
			return "", nil, fmt.Errorf("failed to back up the built-in scenario: %w", err)
		}
		backup = &ScenarioBackup{Path: backupPath, Kept: scenarioBackupsKept}
	}
	// The file exists, so it keeps its permission bits.
	if err := writeFileAtomic(resolvedPath, content, 0o644); err != nil {
		return "", nil, fmt.Errorf("failed to save scenario: %w", err)
	}
	return scenarioContentHash(content), backup, nil
}
