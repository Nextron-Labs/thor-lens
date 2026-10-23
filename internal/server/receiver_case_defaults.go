package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
)

const receiverManifestVersion = 1

var automaticReceiverCaseName = regexp.MustCompile(`^live-thor-network-(\d{4}-\d{2}-\d{2})(?:-([2-9][0-9]*))?$`)

// resolveReceiverCaseDefault chooses a durable receiver session only when the
// caller omitted --ingest-case. A non-empty case is always an explicit choice
// (or the result of an earlier call), which makes ApplyReceiverDefaults
// idempotent when the CLI resolves defaults before printing its banner and Run
// resolves them again for embedded callers.
func resolveReceiverCaseDefault(cfg Config, now time.Time) (Config, error) {
	if strings.TrimSpace(cfg.IngestListen) == "" || strings.TrimSpace(cfg.IngestCase) != "" {
		return cfg, nil
	}
	casesDir := strings.TrimSpace(cfg.CasesDir)
	if casesDir == "" {
		casesDir = "cases"
	}
	caseName, err := selectAutomaticReceiverCase(casesDir, now)
	if err != nil {
		return cfg, err
	}
	cfg.IngestCase = caseName
	cfg.IngestCaseAutomatic = true
	return cfg, nil
}

type receiverManifestIdentity struct {
	Version     int                   `json:"version"`
	SessionID   string                `json:"session_id"`
	CaseName    string                `json:"case_name"`
	AutoManaged bool                  `json:"auto_managed"`
	Lifecycle   ingest.LifecycleState `json:"lifecycle"`
}

type receiverCaseIdentity struct {
	Ingestion *struct {
		SessionID    string `json:"session_id"`
		Lifecycle    string `json:"lifecycle"`
		Finalization struct {
			Status string `json:"status"`
		} `json:"finalization"`
	} `json:"ingestion"`
}

// selectAutomaticReceiverCase is intentionally read-only. The receiver still
// owns manifest creation, locking, recovery, and publication; this preflight
// merely prevents the shorthand from accidentally pointing that machinery at
// a sealed or unrelated case.
func selectAutomaticReceiverCase(casesDir string, now time.Time) (string, error) {
	todayBase := defaultIngestCasePrefix + now.Format("2006-01-02")
	caseNames, err := receiverCaseNames(casesDir)
	if err != nil {
		return "", err
	}
	occupied := make(map[string]struct{}, len(caseNames))
	for folded := range caseNames {
		occupied[folded] = struct{}{}
	}

	incomingDir := filepath.Join(casesDir, ".incoming")
	incomingInfo, err := os.Lstat(incomingDir)
	if os.IsNotExist(err) {
		return nextAutomaticReceiverCase(todayBase, occupied)
	}
	if err != nil {
		return "", fmt.Errorf("inspect automatic receiver sessions: %w", err)
	}
	if incomingInfo.Mode()&os.ModeSymlink != 0 || !incomingInfo.IsDir() {
		return "", fmt.Errorf("inspect automatic receiver sessions: .incoming is not a protected directory")
	}
	entries, err := os.ReadDir(incomingDir)
	if err != nil {
		return "", fmt.Errorf("inspect automatic receiver sessions: %w", err)
	}

	resumable := make([]string, 0, 1)
	for _, entry := range entries {
		name := entry.Name()
		// Every receiver-session directory consumes its case-folded name, even
		// when it is foreign, malformed, or uses different capitalization. This
		// prevents a generated name from aliasing it on case-insensitive filesystems.
		occupied[strings.ToLower(name)] = struct{}{}
		if !isAutomaticReceiverCaseName(name) {
			continue
		}
		manifest, ok := readReceiverManifestIdentity(filepath.Join(incomingDir, name), name)
		if !ok || !isRecoverableReceiverLifecycle(manifest.Lifecycle) {
			continue
		}
		caseState := inspectReceiverCaseIdentity(casesDir, caseNames, name, manifest.SessionID)
		if caseState == receiverCaseResumable {
			resumable = append(resumable, name)
		}
	}

	sort.Strings(resumable)
	switch len(resumable) {
	case 0:
		return nextAutomaticReceiverCase(todayBase, occupied)
	case 1:
		return resumable[0], nil
	default:
		return "", fmt.Errorf(
			"multiple unfinished automatic receiver sessions were found (%s); choose the intended session explicitly with --ingest-case",
			strings.Join(resumable, ", "),
		)
	}
}

func receiverCaseNames(casesDir string) (map[string][]string, error) {
	info, err := os.Stat(casesDir)
	if os.IsNotExist(err) {
		return make(map[string][]string), nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect cases directory for automatic receiver case: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("inspect cases directory for automatic receiver case: configured cases path is not a directory")
	}
	entries, err := os.ReadDir(casesDir)
	if err != nil {
		return nil, fmt.Errorf("inspect cases directory for automatic receiver case: %w", err)
	}
	names := make(map[string][]string, len(entries))
	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), ".incoming") {
			continue
		}
		folded := strings.ToLower(entry.Name())
		names[folded] = append(names[folded], entry.Name())
	}
	return names, nil
}

func readReceiverManifestIdentity(sessionDir, expectedName string) (receiverManifestIdentity, bool) {
	info, err := os.Lstat(sessionDir)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return receiverManifestIdentity{}, false
	}
	manifestPath := filepath.Join(sessionDir, "manifest.json")
	manifestInfo, err := os.Lstat(manifestPath)
	if err != nil || manifestInfo.Mode()&os.ModeSymlink != 0 || !manifestInfo.Mode().IsRegular() {
		return receiverManifestIdentity{}, false
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return receiverManifestIdentity{}, false
	}
	var manifest receiverManifestIdentity
	if err := json.Unmarshal(data, &manifest); err != nil ||
		manifest.Version != receiverManifestVersion ||
		manifest.CaseName != expectedName ||
		!manifest.AutoManaged ||
		strings.TrimSpace(manifest.SessionID) == "" {
		return receiverManifestIdentity{}, false
	}
	return manifest, true
}

func isRecoverableReceiverLifecycle(lifecycle ingest.LifecycleState) bool {
	switch lifecycle {
	case ingest.LifecycleOpen, ingest.LifecycleReceiveFailed, ingest.LifecycleFinalizing,
		ingest.LifecycleFinalizationFailed, ingest.LifecyclePublished:
		return true
	default:
		return false
	}
}

type receiverCaseState uint8

const (
	receiverCaseOccupied receiverCaseState = iota
	receiverCaseResumable
)

func inspectReceiverCaseIdentity(
	casesDir string,
	caseNames map[string][]string,
	caseName string,
	expectedSessionID string,
) receiverCaseState {
	matches := caseNames[strings.ToLower(caseName)]
	if len(matches) == 0 {
		// No published/live projection exists yet. Open will recover the durable
		// receiver manifest and reconcile interrupted lifecycle transitions.
		return receiverCaseResumable
	}
	if len(matches) != 1 || matches[0] != caseName {
		return receiverCaseOccupied
	}
	caseDir := filepath.Join(casesDir, caseName)
	caseInfo, err := os.Lstat(caseDir)
	if err != nil || caseInfo.Mode()&os.ModeSymlink != 0 || !caseInfo.IsDir() {
		return receiverCaseOccupied
	}
	metaPath := filepath.Join(caseDir, "meta.json")
	metaInfo, err := os.Lstat(metaPath)
	if err != nil || metaInfo.Mode()&os.ModeSymlink != 0 || !metaInfo.Mode().IsRegular() {
		return receiverCaseOccupied
	}
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return receiverCaseOccupied
	}
	var metadata receiverCaseIdentity
	if err := json.Unmarshal(data, &metadata); err != nil || metadata.Ingestion == nil ||
		metadata.Ingestion.SessionID != expectedSessionID {
		return receiverCaseOccupied
	}
	lifecycle := strings.TrimSpace(metadata.Ingestion.Lifecycle)
	finalization := strings.TrimSpace(metadata.Ingestion.Finalization.Status)
	published := (lifecycle == "" && finalization == "") ||
		strings.EqualFold(lifecycle, string(ingest.LifecyclePublished)) ||
		strings.EqualFold(finalization, string(ingest.LifecyclePublished))
	if published {
		return receiverCaseOccupied
	}
	return receiverCaseResumable
}

func isAutomaticReceiverCaseName(name string) bool {
	matches := automaticReceiverCaseName.FindStringSubmatch(name)
	if matches == nil {
		return false
	}
	_, err := time.Parse("2006-01-02", matches[1])
	if err != nil {
		return false
	}
	if matches[2] == "" {
		return true
	}
	_, err = strconv.ParseUint(matches[2], 10, 31)
	return err == nil
}

func nextAutomaticReceiverCase(base string, occupied map[string]struct{}) (string, error) {
	if _, exists := occupied[strings.ToLower(base)]; !exists {
		return base, nil
	}
	for suffix := 2; suffix < int(^uint(0)>>1); suffix++ {
		candidate := base + "-" + strconv.Itoa(suffix)
		if _, exists := occupied[strings.ToLower(candidate)]; !exists {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no collision-free automatic receiver case name is available; set --ingest-case explicitly")
}
