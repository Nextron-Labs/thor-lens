package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

func seedAssignmentTestEvent(id, objectType string, offset time.Duration, rawObject string) mcpclient.Event {
	return mcpclient.Event{
		EventID: id, ObjectID: "object-" + id, ObjectType: objectType, Hostname: "HOST", ScanID: "scan",
		Timestamp: time.Date(2026, 8, 3, 10, 0, 0, 0, time.UTC).Add(offset), TimeKind: "MODIFIED", TsPrecision: "second",
		RawObject: rawObject,
	}
}

// TestScoreShadowHarvestSeedAssignmentScores pins which seed each harvested
// candidate is assigned to, the proof, the assignment score and the ranked
// alternatives, for seeds that exercise every relation and time-distance band.
func TestScoreShadowHarvestSeedAssignmentScores(t *testing.T) {
	otherHost := seedAssignmentTestEvent("seed-other-host", "file", time.Minute, `{"path":"/opt/acmetool/bin/acme-agent.exe"}`)
	otherHost.Hostname = "OTHER"
	untimed := seedAssignmentTestEvent("seed-untimed", "process", 0, `{"note":"acme service"}`)
	untimed.TimeKind = "UNTIMED"
	seeds := []mcpclient.Event{
		seedAssignmentTestEvent("seed-path", "process", time.Minute, `{"image":"/opt/acmetool/bin/acme-agent.exe"}`),
		seedAssignmentTestEvent("seed-namespace", "process", 5*time.Minute, `{"image":"/srv/acmetoolkit/run/start.sh"}`),
		seedAssignmentTestEvent("seed-identifier", "process", 3*time.Minute, `{"hash":"0123456789abcdef0123456789abcdef"}`),
		seedAssignmentTestEvent("seed-term-hour", "process", 30*time.Minute, `{"note":"acme updater"}`),
		seedAssignmentTestEvent("seed-day", "process", 12*time.Hour, `{"note":"acme"}`),
		seedAssignmentTestEvent("seed-far", "process", 72*time.Hour, `{"note":"unrelated"}`),
		seedAssignmentTestEvent("seed-referenced", "process", 2*time.Hour, `{"note":"parent"}`),
		otherHost,
		untimed,
		{EventID: ""},
		{EventID: "cand-file"},
	}
	candidates := []mcpclient.Event{
		seedAssignmentTestEvent("cand-file", "file", 0, `{"path":"/opt/acmetool/bin/acme-agent.exe","marker":"acme"}`),
		seedAssignmentTestEvent("cand-registry", "registry value", 2*time.Minute, `{"value":"/etc/acmetoolkit/agent.conf","marker":"acme"}`),
		seedAssignmentTestEvent("cand-identifier", "file", 4*time.Minute, `{"path":"/tmp/x/y.bin","md5":"0123456789ABCDEF0123456789ABCDEF","marker":"acme"}`),
		seedAssignmentTestEvent("cand-log", "log line", 20*time.Minute, `{"line":"acme started"}`),
	}
	candidates[3].RawReferences = `[{"target_id":"object-seed-referenced","relation_name":"parent"}]`
	listed := make([]mcpclient.Event, 0, len(candidates))
	details := make(map[string]mcpclient.Event, len(candidates))
	for _, candidate := range candidates {
		details[candidate.EventID] = candidate
		listed = append(listed, mcpclient.Event{EventID: candidate.EventID, ObjectID: candidate.ObjectID, ObjectType: candidate.ObjectType, Title: "acme"})
	}
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{
		events: details, searchResultsByQuery: map[string][]mcpclient.Event{"acme": listed},
	})
	engine.scenario.ScoreShadow.MaxChildrenPerSeed = 10
	engine.scenario.ScoreShadow.CandidateHarvest = &scenario.ScoreShadowCandidateHarvestConfig{
		PageSize: 100, MaxPagesPerQuery: 1,
		Families: []scenario.ScoreShadowCandidateFamily{{
			ID: "acme", Quota: 10, Queries: []string{"acme"}, MatchTerms: []string{"acme"}, SeedTerms: []string{"acme"},
		}},
	}

	selected, _, err := engine.harvestScoreShadowCandidates(context.Background(), seeds)
	if err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for _, candidate := range selected {
		fmt.Fprintf(&got, "%s -> %s %s verified=%v score=%d distance=%s\n", candidate.Event.EventID, candidate.Seed.EventID,
			candidate.RelationType, candidate.Verified, candidate.assignmentScore, candidate.timeDistance)
		for _, alternative := range candidate.seedAlternatives {
			fmt.Fprintf(&got, "  %s %s %d\n", alternative.Seed.EventID, alternative.RelationType, alternative.assignmentScore)
		}
	}
	const want = `cand-file -> seed-path shared_artifact_path verified=true score=10770 distance=1m0s
  seed-path shared_artifact_path 10770
  seed-namespace temporal_proximity 245
  seed-other-host family_match 200
  seed-identifier temporal_proximity 165
  seed-term-hour family_match 160
  seed-day family_match 130
  seed-untimed family_match 120
  seed-referenced family_match 50
  seed-far family_match 40
cand-log -> seed-referenced direct_reference verified=true score=10750 distance=1h40m0s
  seed-referenced direct_reference 10750
  seed-term-hour temporal_proximity 245
  seed-namespace family_match 160
  seed-path family_match 160
  seed-other-host family_match 140
  seed-day family_match 130
  seed-untimed family_match 120
  seed-identifier family_match 80
  seed-far family_match 40
  cand-file family_match 20
cand-registry -> seed-namespace tool_artifact verified=true score=10595 distance=3m0s
  seed-namespace tool_artifact 10595
  seed-path temporal_proximity 270
  seed-other-host family_match 200
  seed-identifier temporal_proximity 190
  seed-term-hour family_match 160
  seed-day family_match 130
  seed-untimed family_match 120
  seed-referenced family_match 50
  seed-far family_match 40
  cand-file family_match 20
cand-identifier -> seed-identifier tool_artifact verified=true score=10540 distance=1m0s
  seed-identifier tool_artifact 10540
  seed-namespace temporal_proximity 270
  seed-path temporal_proximity 245
  seed-other-host family_match 175
  seed-term-hour family_match 160
  seed-day family_match 130
  seed-untimed family_match 120
  seed-referenced family_match 50
  seed-far family_match 40
  cand-file family_match 20
`
	if got.String() != want {
		t.Fatalf("seed assignments changed:\n%s\nwant:\n%s", got.String(), want)
	}
}

// seedAssignmentBenchmarkEvent builds an event whose raw record has roughly
// the size of a real audit-trail line (about 1.8 KB).
func seedAssignmentBenchmarkEvent(id, objectType string, index int) mcpclient.Event {
	path := fmt.Sprintf(`C:\Program Files\Vendor%02d\Product%03d\bin\module%03d.dll`, index%17, index, index)
	object := map[string]any{
		"type": objectType, "path": path, "size": 4096 + index, "owner": `NT AUTHORITY\SYSTEM`,
		"hashes": map[string]string{
			"md5": fmt.Sprintf("%032x", index*7919), "sha1": fmt.Sprintf("%040x", index*104729),
			"sha256": fmt.Sprintf("%064x", index*1299709),
		},
		"description": fmt.Sprintf("Module %d of product %d, loaded by the vendor service at start-up", index, index),
		"signature":   map[string]any{"signed": index%2 == 0, "signer": fmt.Sprintf("Vendor %02d Software GmbH", index%17)},
		"created":     "2026-08-01T10:00:00Z", "modified": "2026-08-03T10:00:00Z",
	}
	rawObject, _ := json.Marshal(object)
	record := map[string]any{
		"id": id, "object": object, "level": "Notice", "module": "Filescan", "hostname": "HOST", "scan_id": "scan",
		"reasons": []map[string]any{{
			"summary":   fmt.Sprintf("Suspicious location of module %d in %s", index, path),
			"signature": map[string]any{"rule": fmt.Sprintf("SUSP_Module_%d", index), "score": 40, "tags": []string{"T1574", "DLL"}},
		}},
		"references": []map[string]any{{"target_id": "File:" + path, "relation_name": "file"}},
		"message":    fmt.Sprintf("File %s matched %d signatures on host HOST during scan scan; see the reasons for details", path, index%5),
	}
	rawRecord, _ := json.Marshal(record)
	rawReferences, _ := json.Marshal(record["references"])
	event := seedAssignmentTestEvent(id, objectType, time.Duration(index)*time.Second, string(rawObject))
	event.ObjectID = "File:" + path
	event.Entity = path
	event.RawRecord = string(rawRecord)
	event.RawReferences = string(rawReferences)
	return event
}

// BenchmarkScoreShadowHarvestSeedAssignment harvests 20 candidates against 100
// seeds, so every iteration assigns 2,000 (candidate, seed) pairs.
func BenchmarkScoreShadowHarvestSeedAssignment(b *testing.B) {
	seeds := make([]mcpclient.Event, 0, 100)
	for index := range 100 {
		seeds = append(seeds, seedAssignmentBenchmarkEvent(fmt.Sprintf("seed-%03d", index), "file", index))
	}
	listed := make([]mcpclient.Event, 0, 20)
	details := make(map[string]mcpclient.Event, 20)
	for index := range 20 {
		candidate := seedAssignmentBenchmarkEvent(fmt.Sprintf("candidate-%02d", index), "process", 1000+index)
		candidate.Title = "vendor module"
		details[candidate.EventID] = candidate
		listed = append(listed, mcpclient.Event{EventID: candidate.EventID, ObjectID: candidate.ObjectID, ObjectType: candidate.ObjectType, Title: candidate.Title})
	}
	family := scenario.ScoreShadowCandidateFamily{
		ID: "vendor", Quota: 20, Queries: []string{"vendor"}, MatchTerms: []string{"vendor"}, SeedTerms: []string{"vendor"},
	}
	for b.Loop() {
		engine := newScoreShadowTestEngine(&scoreShadowForensicClient{
			events: details, searchResultsByQuery: map[string][]mcpclient.Event{"vendor": listed},
		})
		engine.scenario.ScoreShadow.CandidateHarvest = &scenario.ScoreShadowCandidateHarvestConfig{
			PageSize: 100, MaxPagesPerQuery: 1, Families: []scenario.ScoreShadowCandidateFamily{family},
		}
		if _, _, err := engine.harvestScoreShadowCandidates(context.Background(), seeds); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.Elapsed().Microseconds())/float64(b.N)/2000, "us/pair")
}
