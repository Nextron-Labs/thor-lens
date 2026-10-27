package engine

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

const (
	scoreShadowRelationDirectReference = "direct_reference"
	scoreShadowRelationSameObject      = "same_object"
	scoreShadowRelationSameSourceLog   = "same_source_log"
	scoreShadowRelationSharedArtifact  = "shared_artifact_path"
	scoreShadowRelationSameEntity      = "same_entity"
	scoreShadowRelationToolArtifact    = "tool_artifact"
	scoreShadowRelationFamilyMatch     = "family_match"
	scoreShadowRelationTemporal        = "temporal_proximity"

	// Keep same-source log correlation local to the neighborhood used by the
	// score-shadow verifier. Sharing a potentially very large source file is not
	// sufficient evidence that distant records belong to the same activity.
	maxScoreShadowSourceLogLineDistance int64 = 200
	maxScoreShadowToolArtifactDistance        = temporalProximityWindow
)

// scoreShadowRelations is the one ladder of lineage relations, strongest
// first: the strength a proof of each relation type carries and whether it
// verifies the relation. A harvest adds the strength to a candidate's
// assignment score, a discovery admission keeps the stronger of two proofs,
// and a queued child's lineage gives way to a stronger one. Every other
// relation type, a family match among them, is unverified with strength 0.
var scoreShadowRelations = map[string]struct {
	strength int
	verified bool
}{
	scoreShadowRelationDirectReference: {strength: 700, verified: true},
	scoreShadowRelationSameObject:      {strength: 650, verified: true},
	scoreShadowRelationSameSourceLog:   {strength: 600, verified: true},
	scoreShadowRelationSharedArtifact:  {strength: 550, verified: true},
	scoreShadowRelationSameEntity:      {strength: 450, verified: true},
	scoreShadowRelationToolArtifact:    {strength: 400, verified: true},
	scoreShadowRelationTemporal:        {strength: 50},
}

var (
	// The word boundary keeps the last letter of an object ID scheme such as
	// "File:" or "Registry:" from being read as a drive letter of the path after it.
	forensicPathPattern = regexp.MustCompile(`(?i)(?:\b[a-z]:)?/[a-z0-9._~+%=-]+(?:/[a-z0-9._~+%=-]+){1,}`)
	// Only identifiers whose format itself carries substantial uniqueness are
	// eligible as structured tool artifacts. Ordinary configured family terms
	// intentionally do not participate in lineage verification.
	forensicRareIdentifierPattern = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{8}-[0-9a-f]{4}-[1-5][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}|[0-9a-f]{64}|[0-9a-f]{40}|[0-9a-f]{32})\b`)
)

type scoreShadowLineageProof struct {
	SeedEventID      string
	ParentEventID    string
	RelationType     string
	EvidenceEventIDs []string
	Relationship     string
	Verified         bool
	TemporalOnly     bool
	Strength         int
}

// relate returns the proof as one of relationType, described by
// relationship, and as verified and strong as the relation ladder says.
func (p scoreShadowLineageProof) relate(relationType, relationship string) scoreShadowLineageProof {
	p.RelationType = relationType
	p.Relationship = relationship
	p.Verified = isVerifiedScoreShadowRelation(relationType)
	p.TemporalOnly = relationType == scoreShadowRelationTemporal
	p.Strength = scoreShadowProofStrength(relationType)
	return p
}

func (e *Engine) scoreShadowCandidateFamily(id string) scenario.ScoreShadowCandidateFamily {
	policy := e.scoreShadowPolicy()
	if policy == nil || policy.CandidateHarvest == nil {
		return scenario.ScoreShadowCandidateFamily{ID: strings.TrimSpace(id)}
	}
	for _, family := range policy.CandidateHarvest.Families {
		if strings.EqualFold(strings.TrimSpace(family.ID), strings.TrimSpace(id)) {
			return family
		}
	}
	return scenario.ScoreShadowCandidateFamily{ID: strings.TrimSpace(id)}
}

// scoreShadowProofForCandidate verifies a child against its immediate parent
// first and its root seed second. The resulting evidence set always retains the
// complete branch lineage even when parent and seed are the same event.
func (e *Engine) scoreShadowProofForCandidate(parentTodo *TodoItem, parent, candidate *mcpclient.Event) scoreShadowLineageProof {
	if parentTodo == nil || candidate == nil {
		return scoreShadowLineageProof{}
	}
	seedID := strings.TrimSpace(parentTodo.SeedEventID)
	if seedID == "" && parent != nil {
		seedID = parent.EventID
	}
	seed := parent
	if cached, ok := e.eventCache[seedID]; ok {
		seedCopy := cached
		seed = &seedCopy
	}
	family := e.scoreShadowCandidateFamily(parentTodo.CandidateFamily)
	proof := buildScoreShadowLineageProof(seed, parent, candidate, family)
	if parent != nil && seed != nil && parent.EventID != seed.EventID {
		parentProof := buildScoreShadowLineageProof(parent, parent, candidate, family)
		if parentProof.Verified && (!proof.Verified || parentProof.Strength > proof.Strength) {
			proof = parentProof
			proof.SeedEventID = seed.EventID
			proof.ParentEventID = parent.EventID
			proof.EvidenceEventIDs = canonicalEvidenceEventIDs(seed.EventID, parent.EventID, candidate.EventID)
			proof.Relationship = fmt.Sprintf("%s; branch seed %s", proof.Relationship, seed.EventID)
		}
	}
	if proof.SeedEventID == "" {
		proof.SeedEventID = seedID
	}
	if proof.ParentEventID == "" {
		proof.ParentEventID = strings.TrimSpace(parentTodo.ParentEventID)
		if proof.ParentEventID == "" && parent != nil {
			proof.ParentEventID = parent.EventID
		}
		if proof.ParentEventID == "" {
			proof.ParentEventID = seedID
		}
	}
	proof.EvidenceEventIDs = canonicalEvidenceEventIDs(proof.SeedEventID, proof.ParentEventID, candidate.EventID)
	return proof
}

func buildScoreShadowLineageProof(
	seed, parent, candidate *mcpclient.Event,
	family scenario.ScoreShadowCandidateFamily,
) scoreShadowLineageProof {
	return buildScoreShadowLineageProofWithFeatures(seed, parent, candidate, family,
		newScoreShadowProofFeatures(seed), newScoreShadowProofFeatures(candidate))
}

// scoreShadowProofFeatures holds what a lineage proof extracts from one
// event. A candidate harvest compares every candidate with every seed, so it
// extracts them once per event instead of once per pair.
type scoreShadowProofFeatures struct {
	paths       []string
	identifiers map[string]struct{}
}

func newScoreShadowProofFeatures(event *mcpclient.Event) scoreShadowProofFeatures {
	return scoreShadowProofFeatures{paths: forensicPaths(event), identifiers: forensicRareStructuredIdentifiers(event)}
}

func buildScoreShadowLineageProofWithFeatures(
	seed, parent, candidate *mcpclient.Event,
	family scenario.ScoreShadowCandidateFamily,
	seedFeatures, candidateFeatures scoreShadowProofFeatures,
) scoreShadowLineageProof {
	proof := scoreShadowLineageProof{
		RelationType: scoreShadowRelationFamilyMatch,
		Relationship: "candidate matched deterministic family " + family.ID + "; relationship requires verification",
	}
	if seed != nil {
		proof.SeedEventID = seed.EventID
	}
	if parent != nil {
		proof.ParentEventID = parent.EventID
	}
	if proof.ParentEventID == "" {
		proof.ParentEventID = proof.SeedEventID
	}
	if candidate == nil || seed == nil || candidate.EventID == "" || seed.EventID == "" {
		return proof
	}
	proof.EvidenceEventIDs = canonicalEvidenceEventIDs(seed.EventID, proof.ParentEventID, candidate.EventID)

	if hasDirectForensicReference(seed, candidate) || hasDirectForensicReference(candidate, seed) {
		return proof.relate(scoreShadowRelationDirectReference,
			fmt.Sprintf("direct event/object reference between candidate %s and seed %s", candidate.EventID, seed.EventID))
	}
	if !sameCompositeEvidenceScope(seed, candidate) {
		return proof.relate(scoreShadowRelationFamilyMatch,
			"candidate shares a characteristic across different source scans; population commonness is not sufficient to establish a forensic relationship")
	}
	if seed.ObjectID != "" && strings.EqualFold(strings.TrimSpace(seed.ObjectID), strings.TrimSpace(candidate.ObjectID)) {
		return proof.relate(scoreShadowRelationSameObject,
			fmt.Sprintf("same underlying object %s as seed %s", seed.ObjectID, seed.EventID))
	}
	if origin, distance, ok := sameSourceLogProof(seed, candidate); ok {
		return proof.relate(scoreShadowRelationSameSourceLog,
			fmt.Sprintf("same source log %s as seed %s; line distance %d", origin, seed.EventID, distance))
	}
	if path, ok := sharedSpecificArtifactPath(seedFeatures.paths, candidateFeatures.paths); ok {
		return proof.relate(scoreShadowRelationSharedArtifact,
			fmt.Sprintf("shared specific artifact path %s with seed %s", path, seed.EventID))
	}
	if entitiesMatchSpecifically(seed, candidate) {
		return proof.relate(scoreShadowRelationSameEntity,
			fmt.Sprintf("same specific entity %s as seed %s", candidate.Entity, seed.EventID))
	}
	if !strings.EqualFold(seed.ObjectType, candidate.ObjectType) {
		distance := contextTimeDistance(seed, candidate)
		if artifact, ok := sharedStructuredToolArtifact(seedFeatures, candidateFeatures); ok && distance <= maxScoreShadowToolArtifactDistance {
			return proof.relate(scoreShadowRelationToolArtifact,
				fmt.Sprintf("shared structured tool artifact %s with seed %s across distinct evidence types within %s", artifact, seed.EventID, distance.Round(time.Second)))
		}
	}

	if distance := contextTimeDistance(seed, candidate); distance <= temporalProximityWindow {
		proof = proof.relate(scoreShadowRelationTemporal,
			fmt.Sprintf("candidate occurred within %s of seed %s; temporal proximity alone is not verified", distance.Round(time.Second), seed.EventID))
	}
	return proof
}

func canonicalEvidenceEventIDs(values ...string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, value)
	}
	return result
}

func isVerifiedScoreShadowRelation(relationType string) bool {
	return scoreShadowRelations[strings.ToLower(strings.TrimSpace(relationType))].verified
}

// scoreShadowProofStrength is the strength a proof of relationType carries.
func scoreShadowProofStrength(relationType string) int {
	return scoreShadowRelations[strings.ToLower(strings.TrimSpace(relationType))].strength
}

func hasDirectForensicReference(from, to *mcpclient.Event) bool {
	if from == nil || to == nil {
		return false
	}
	refs := eventReferenceSet(from)
	return referencesEvent(refs, to)
}

func sameSourceLogProof(left, right *mcpclient.Event) (string, int64, bool) {
	if left == nil || right == nil || !strings.EqualFold(left.ObjectType, "log line") || !strings.EqualFold(right.ObjectType, "log line") {
		return "", 0, false
	}
	leftLine, leftOK := forensicLineIndex(left)
	rightLine, rightOK := forensicLineIndex(right)
	if !leftOK || !rightOK || leftLine == rightLine {
		return "", 0, false
	}
	leftOrigins := forensicOriginReferences(left)
	for origin := range forensicOriginReferences(right) {
		if _, shared := leftOrigins[origin]; !shared {
			continue
		}
		distance := leftLine - rightLine
		if distance < 0 {
			distance = -distance
		}
		if distance > maxScoreShadowSourceLogLineDistance {
			continue
		}
		return origin, distance, true
	}
	return "", 0, false
}

func forensicLineIndex(event *mcpclient.Event) (int64, bool) {
	if event == nil {
		return 0, false
	}
	if event.LineIndex != 0 {
		return event.LineIndex, true
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(event.RawObject), &object); err != nil {
		return 0, false
	}
	switch value := object["line_index"].(type) {
	case float64:
		return int64(value), true
	case json.Number:
		parsed, err := value.Int64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseInt(value, 10, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func forensicOriginReferences(event *mcpclient.Event) map[string]struct{} {
	result := make(map[string]struct{})
	if event == nil || strings.TrimSpace(event.RawReferences) == "" {
		return result
	}
	var references []map[string]any
	if err := json.Unmarshal([]byte(event.RawReferences), &references); err != nil {
		return result
	}
	for _, reference := range references {
		relationName, _ := reference["relation_name"].(string)
		if !strings.EqualFold(strings.TrimSpace(relationName), "origin") && !strings.EqualFold(strings.TrimSpace(relationName), "parent") {
			continue
		}
		target, _ := reference["target_id"].(string)
		if target = normalizeEvidenceKey(target); target != "" {
			result[target] = struct{}{}
		}
	}
	return result
}

func sharedSpecificArtifactPath(leftPaths, rightPaths []string) (string, bool) {
	best := ""
	for _, leftPath := range leftPaths {
		for _, rightPath := range rightPaths {
			shared := longestSharedPathRun(leftPath, rightPath)
			if isSpecificArtifactPath(shared) && len(shared) > len(best) {
				best = shared
			}
		}
	}
	return best, best != ""
}

func forensicPaths(event *mcpclient.Event) []string {
	if event == nil {
		return nil
	}
	text := normalizeForensicSearchText(strings.Join([]string{event.ObjectID, event.Entity, event.RawObject}, "\n"))
	// JSON-escaped Windows paths contain doubled backslashes. Normalization turns
	// each slash into '/', so collapse the resulting duplicate separators before
	// applying the path extractor.
	for strings.Contains(text, "//") {
		text = strings.ReplaceAll(text, "//", "/")
	}
	matches := forensicPathPattern.FindAllString(text, -1)
	seen := make(map[string]struct{}, len(matches))
	result := make([]string, 0, len(matches))
	for _, match := range matches {
		match = strings.Trim(strings.TrimSpace(match), `/\"',;:)({}`)
		if match == "" {
			continue
		}
		if _, duplicate := seen[match]; duplicate {
			continue
		}
		seen[match] = struct{}{}
		result = append(result, match)
	}
	return result
}

func longestSharedPathRun(left, right string) string {
	leftParts := pathParts(left)
	rightParts := pathParts(right)
	best := []string(nil)
	for leftStart := range leftParts {
		for rightStart := range rightParts {
			length := 0
			for leftStart+length < len(leftParts) && rightStart+length < len(rightParts) && leftParts[leftStart+length] == rightParts[rightStart+length] {
				length++
			}
			if length > len(best) {
				best = append([]string(nil), leftParts[leftStart:leftStart+length]...)
			}
		}
	}
	return strings.Join(best, "/")
}

func pathParts(value string) []string {
	parts := strings.Split(strings.Trim(value, "/"), "/")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}
	return result
}

func isSpecificArtifactPath(value string) bool {
	parts := pathParts(value)
	if len(parts) < 3 || len(value) < 18 {
		return false
	}
	leaf := strings.ToLower(parts[len(parts)-1])
	if isGenericArtifactBasename(leaf) {
		return false
	}
	stem := artifactNamespaceStem(leaf)
	if stem == "" || (!strings.Contains(leaf, ".") && isGenericArtifactNamespace(stem)) {
		return false
	}
	return strings.Contains(leaf, ".") || strings.Contains(leaf, "_") || strings.Contains(leaf, "-") || len(leaf) >= 10
}

func sharedStructuredToolArtifact(left, right scoreShadowProofFeatures) (string, bool) {
	if namespace, ok := sharedSpecificPathNamespace(left.paths, right.paths); ok {
		return "path namespace " + namespace, true
	}
	if identifier, ok := sharedRareStructuredIdentifier(left.identifiers, right.identifiers); ok {
		return "identifier " + identifier, true
	}
	return "", false
}

func sharedSpecificPathNamespace(leftPaths, rightPaths []string) (string, bool) {
	rightNamespaces := forensicPathNamespaces(rightPaths)
	for _, namespace := range sortedStringSetValues(forensicPathNamespaces(leftPaths)) {
		if _, shared := rightNamespaces[namespace]; shared {
			return namespace, true
		}
	}
	return "", false
}

func forensicPathNamespaces(paths []string) map[string]struct{} {
	result := make(map[string]struct{})
	for _, forensicPath := range paths {
		parts := pathParts(forensicPath)
		for index, part := range parts {
			if index > 0 && isUserHomePathSegment(parts[index-1]) {
				// User names are contextual principals, not tool namespaces.
				continue
			}
			namespace := artifactNamespaceStem(part)
			if len(namespace) < 6 || len(namespace) > 64 || isGenericArtifactNamespace(namespace) {
				continue
			}
			result[namespace] = struct{}{}
		}
	}
	return result
}

func artifactNamespaceStem(value string) string {
	value = strings.ToLower(strings.Trim(strings.TrimSpace(value), `."'`))
	if value == "" || strings.HasSuffix(value, ":") {
		return ""
	}
	if extension := strings.LastIndexByte(value, '.'); extension > 0 {
		value = value[:extension]
	}
	return strings.TrimSpace(value)
}

func isUserHomePathSegment(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "users", "home", "homes":
		return true
	default:
		return false
	}
}

func isGenericArtifactNamespace(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "windows", "system32", "syswow64", "winsxs", "programdata",
		"program", "files", "common", "users", "appdata", "roaming", "local",
		"application", "applications", "resources", "windowsapps", "windowspowershell", "packages",
		"microsoft", "microsoftedge", "google", "chrome", "mozilla", "firefox", "office",
		"tools", "temp", "tmp", "cache", "config", "system", "drivers", "logs",
		"trace", "runtime", "service", "services", "client", "server", "helper",
		"installer", "setup", "update", "updater", "payload", "download", "downloads",
		"desktop", "documents", "public", "default", "admin", "administrator",
		"cmd", "powershell", "pwsh", "conhost", "rundll32", "regsvr32", "wscript",
		"cscript", "mshta", "explorer", "svchost", "taskhostw", "taskeng", "schtasks",
		"winlogon", "wininit", "lsass", "smss", "csrss", "dllhost",
		"msiexec", "installutil", "whoami", "ipconfig", "systeminfo", "certutil",
		"python", "python3", "node", "java", "bash", "dash", "zsh", "systemctl",
		"journalctl", "sudo", "sshd", "usr", "var", "bin", "sbin", "opt", "mnt":
		return true
	default:
		value = strings.ToLower(strings.TrimSpace(value))
		return isGenericArtifactBasename(value) ||
			isGenericArtifactBasename(value+".exe") ||
			isGenericArtifactBasename(value+".dll")
	}
}

func isGenericArtifactBasename(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "cmd.exe", "powershell.exe", "pwsh.exe", "conhost.exe", "rundll32.exe",
		"regsvr32.exe", "wscript.exe", "cscript.exe", "mshta.exe", "explorer.exe",
		"svchost.exe", "services.exe", "lsass.exe", "winlogon.exe", "wininit.exe",
		"taskhostw.exe", "taskeng.exe", "schtasks.exe", "reg.exe", "net.exe",
		"net1.exe", "whoami.exe", "ipconfig.exe", "systeminfo.exe", "wmic.exe",
		"sc.exe", "control.exe", "dllhost.exe", "smss.exe", "csrss.exe",
		"msiexec.exe", "installutil.exe", "certutil.exe", "notepad.exe", "calc.exe",
		"mspaint.exe", "taskmgr.exe", "mmc.exe", "eventvwr.exe", "netsh.exe", "ping.exe",
		"tracert.exe", "nslookup.exe", "hostname.exe", "find.exe", "findstr.exe",
		"where.exe", "attrib.exe", "icacls.exe", "takeown.exe", "robocopy.exe", "xcopy.exe",
		"kernel32.dll", "kernelbase.dll", "ntdll.dll", "user32.dll", "advapi32.dll",
		"shell32.dll", "ole32.dll", "oleaut32.dll", "ws2_32.dll", "rpcrt4.dll",
		"crypt32.dll", "chrome.exe", "msedge.exe", "firefox.exe", "iexplore.exe",
		"outlook.exe", "winword.exe", "excel.exe", "powerpnt.exe", "teams.exe",
		"bash", "sh", "dash",
		"zsh", "python", "python3", "perl", "ruby", "node", "java", "systemctl",
		"journalctl", "sudo", "sshd":
		return true
	default:
		return false
	}
}

func sharedRareStructuredIdentifier(leftIdentifiers, rightIdentifiers map[string]struct{}) (string, bool) {
	for _, identifier := range sortedStringSetValues(leftIdentifiers) {
		if _, shared := rightIdentifiers[identifier]; shared {
			return identifier, true
		}
	}
	return "", false
}

func forensicRareStructuredIdentifiers(event *mcpclient.Event) map[string]struct{} {
	result := make(map[string]struct{})
	if event == nil {
		return result
	}
	text := strings.Join([]string{event.ObjectID, event.Entity, event.RawObject}, "\n")
	for _, match := range forensicRareIdentifierPattern.FindAllString(text, -1) {
		result[strings.ToLower(match)] = struct{}{}
	}
	return result
}

func sortedStringSetValues(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}
