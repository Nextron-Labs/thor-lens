package engine

import (
	"testing"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

func TestBuildLLMEvidencePreservesUntimedEvidenceAndCapsContext(t *testing.T) {
	engine := &Engine{config: &agentconfig.Config{}}
	engine.config.DefaultLimits.MaxEventsPerExpansion = 1
	engine.config.DefaultLimits.MaxContextTokens = 8000
	primary := &mcpclient.Event{
		EventID:       "event-1",
		Timestamp:     time.Unix(0, 0),
		TsPrecision:   "none",
		TimeKind:      "UNTIMED",
		ObjectType:    "named pipe",
		Title:         "Named pipe discovered",
		Entity:        `\\.\pipe\suspicious`,
		Score:         80.5,
		RawObject:     `{"path":"\\\\.\\pipe\\suspicious"}`,
		RawReasons:    `[{"message":"matched rule"}]`,
		RawReferences: `["case-note"]`,
	}
	context := []mcpclient.Event{
		*primary,
		{EventID: "event-2", Timestamp: time.Now(), TsPrecision: "second", TimeKind: "OBSERVED", Title: "context 1"},
		{EventID: "event-3", Timestamp: time.Now(), TsPrecision: "second", TimeKind: "OBSERVED", Title: "context 2"},
	}

	data, contextData := engine.buildLLMEvidence(primary, context)
	if data.Timestamp != "" {
		t.Fatalf("untimed timestamp = %q, want empty", data.Timestamp)
	}
	if data.Score != 80.5 || data.Reasons == nil || data.References == nil {
		t.Fatalf("primary evidence was not preserved: %#v", data)
	}
	if len(contextData) != 1 || contextData[0].EventID != "event-2" {
		t.Fatalf("context = %#v, want deduplicated single event-2", contextData)
	}
}

func TestRedactEventDataAppliesConfiguredFields(t *testing.T) {
	engine := &Engine{config: &agentconfig.Config{}}
	engine.config.Safety.Redaction = agentconfig.RedactionConfig{
		StripHostnames: true,
		StripUsernames: true,
		StripPaths:     true,
		StripIPs:       true,
	}
	event := &mcpclient.Event{
		EventID:     "event-1",
		TimeKind:    "UNTIMED",
		TsPrecision: "none",
		Hostname:    "HOST-01",
		Entity:      `C:\Users\alice\payload.exe`,
		Title:       "HOST-01 connected to 192.0.2.10",
		RawObject:   `{"hostname":"HOST-01","username":"alice","path":"C:\\Users\\alice\\payload.exe","ip":"192.0.2.10"}`,
	}

	data := engine.prepareEventData(event)
	if data.Hostname != "[REDACTED_HOSTNAME]" || data.Entity != "[REDACTED_PATH]" {
		t.Fatalf("top-level redaction failed: %#v", data)
	}
	if data.Title != "[REDACTED_HOSTNAME] connected to [REDACTED_IP]" {
		t.Fatalf("title redaction = %q", data.Title)
	}
	if data.Details["hostname"] != "[REDACTED_HOSTNAME]" || data.Details["path"] != "[REDACTED_PATH]" {
		t.Fatalf("detail redaction failed: %#v", data.Details)
	}
}

func TestBuildLLMEvidenceBalancesSidesAndKeepsHighSignalAfterPivot(t *testing.T) {
	engine := &Engine{config: &agentconfig.Config{}}
	engine.config.DefaultLimits.MaxEventsPerExpansion = 4
	engine.config.DefaultLimits.MaxContextTokens = 8000
	pivotTime := time.Date(2026, 1, 13, 9, 17, 12, 0, time.UTC)
	primary := &mcpclient.Event{
		EventID: "history", Timestamp: pivotTime, TsPrecision: "second", TimeKind: "CREATED",
		ObjectType: "file", ObjectID: "history-object", Title: "ConsoleHost_history.txt", Score: 81,
	}
	context := []mcpclient.Event{
		{EventID: "before-3", Timestamp: pivotTime.Add(-3 * time.Minute), TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file", ObjectID: "before-3", Title: "older", Score: 80},
		{EventID: "before-2", Timestamp: pivotTime.Add(-2 * time.Minute), TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file", ObjectID: "before-2", Title: "older", Score: 80},
		{EventID: "before-1", Timestamp: pivotTime.Add(-time.Minute), TsPrecision: "second", TimeKind: "MODIFIED", ObjectType: "file", ObjectID: "before-1", Title: "near", Score: 80},
		{EventID: "dbservice", Timestamp: pivotTime.Add(4 * time.Minute), TsPrecision: "second", TimeKind: "CREATED", ObjectType: "file", ObjectID: "dbservice", Title: "DBService", Score: 76},
	}

	_, evidence := engine.buildLLMEvidence(primary, context)
	if len(evidence) != 4 {
		t.Fatalf("evidence count = %d, want 4", len(evidence))
	}
	foundAfter := false
	for _, event := range evidence {
		if event.EventID == "dbservice" {
			foundAfter = true
		}
	}
	if !foundAfter {
		t.Fatalf("balanced evidence omitted high-signal post-pivot event: %#v", evidence)
	}
}

func TestContextRankingPrefersReferenceMetadataAndIgnoresRelationLabels(t *testing.T) {
	primary := &mcpclient.Event{EventID: "pivot", RawReferences: `[{"relation_name":"origin","relation_names":["derived from"],"target_id":"object-a"}]`}
	direct := &mcpclient.Event{EventID: "direct", Direct: true, MatchTypes: []string{"reverse_reference"}}
	unrelated := &mcpclient.Event{EventID: "unrelated", RawReferences: `[{"relation_name":"origin","relation_names":["derived from"],"target_id":"object-b"}]`}
	if got := contextLinkStrength(primary, direct); got < 6 {
		t.Fatalf("direct reference strength = %d, want strongest rank", got)
	}
	if got := contextLinkStrength(primary, unrelated); got != 0 {
		t.Fatalf("shared relation label produced link strength %d, want 0", got)
	}
}

func TestPatternTrackerDoesNotGroupDistinctFilesInSameDirectory(t *testing.T) {
	tracker := NewPatternTracker(1)
	first := Event{EventID: "a", ObjectType: "file", Title: "Rule: Test matched", Entity: `C:\Temp\a.exe`}
	second := Event{EventID: "b", ObjectType: "file", Title: "Rule: Test matched", Entity: `C:\Temp\b.exe`}
	if skip, _ := tracker.CheckAndTrack(first); skip {
		t.Fatal("first event was skipped")
	}
	if skip, _ := tracker.CheckAndTrack(second); skip {
		t.Fatal("distinct file in the same directory was grouped and skipped")
	}
	if skip, _ := tracker.CheckAndTrack(first); !skip {
		t.Fatal("exact repeated entity was not skipped at the configured threshold")
	}
}

func TestEnsureLineageEvidenceReservesSeedAndParentWithinExistingCaps(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	engine.config = &agentconfig.Config{}
	engine.config.DefaultLimits.MaxEventsPerExpansion = 3
	engine.config.DefaultLimits.MaxContextTokens = 8000
	engine.eventCache["seed"] = mcpclient.Event{EventID: "seed", Title: "seed command", Score: 60}
	engine.eventCache["parent"] = mcpclient.Event{EventID: "parent", Title: "parent process", Score: 0}

	context := []llm.EventData{
		{EventID: "noise-1", Title: "noise"},
		{EventID: "noise-2", Title: "noise"},
		{EventID: "noise-3", Title: "noise"},
	}
	result := engine.ensureLineageEvidence(llm.EventData{EventID: "child"}, context, &TodoItem{
		EventID: "child", SeedEventID: "seed", ParentEventID: "parent", Depth: 2,
	})
	if len(result) != 3 {
		t.Fatalf("context count = %d, want configured cap 3", len(result))
	}
	if result[0].EventID != "seed" || result[1].EventID != "parent" || result[2].EventID != "noise-1" {
		t.Fatalf("lineage context order = %#v, want seed, parent, then ranked context", result)
	}
}

func TestEnsureLineageEvidenceDoesNotChangeNonShadowContext(t *testing.T) {
	engine := &Engine{}
	context := []llm.EventData{{EventID: "context"}}
	result := engine.ensureLineageEvidence(llm.EventData{EventID: "child"}, context, &TodoItem{SeedEventID: "seed"})
	if len(result) != 1 || result[0].EventID != "context" {
		t.Fatalf("non-score-shadow context changed: %#v", result)
	}
}
