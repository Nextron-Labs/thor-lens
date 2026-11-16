package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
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

	data, contextData := engine.buildLLMEvidence(primary, context, nil)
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

func TestPrepareEventDataPreservesLiveSourceScanSemantics(t *testing.T) {
	engine := &Engine{config: &agentconfig.Config{}}
	first := time.Date(2026, 8, 23, 8, 0, 0, 0, time.UTC)
	last := first.Add(90 * time.Second)
	eligible := false
	event := &mcpclient.Event{
		EventID: "live-event", Hostname: "HOST-A", Module: "Filescan", ScanID: "scan-a",
		RecordKind: "assessment", ScanState: "receiving",
		ScanCompletionEvidence: "completion_not_observed", ScanCoverage: "unknown",
		ScanPopulationEligible: &eligible, ScanFirstReceivedAt: &first, ScanLastReceivedAt: &last,
	}

	data := engine.prepareEventData(event)
	if data.ScanID != "scan-a" || data.ScanState != "receiving" || data.Module != "Filescan" ||
		data.RecordKind != "assessment" || data.ScanCompletionEvidence != "completion_not_observed" ||
		data.ScanCoverage != "unknown" || data.ScanPopulationEligible == nil || *data.ScanPopulationEligible ||
		data.ScanFirstReceivedAt != first.Format(time.RFC3339Nano) || data.ScanLastReceivedAt != last.Format(time.RFC3339Nano) {
		t.Fatalf("live scan evidence = %#v", data)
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
	if data.Hostname != "HOST_1" || data.Entity != `C:\Users\USER_1\payload.exe` {
		t.Fatalf("top-level redaction failed: %#v", data)
	}
	if data.Title != "HOST_1 connected to IP_1" {
		t.Fatalf("title redaction = %q", data.Title)
	}
	if data.Details["hostname"] != "HOST_1" || data.Details["username"] != "USER_1" ||
		data.Details["path"] != `C:\Users\USER_1\payload.exe` || data.Details["ip"] != "IP_1" {
		t.Fatalf("detail redaction failed: %#v", data.Details)
	}
}

func TestPrepareEventDataFiltersExistingAnnotationsByScenarioMode(t *testing.T) {
	event := &mcpclient.Event{
		EventID: "event-1", TimeKind: "UNTIMED", TsPrecision: "none",
		Tags: []mcpclient.Tag{
			{Name: "analyst-reviewed", Category: "human"},
			{Name: "agent-reviewed", Category: "agent", Provenance: &mcpclient.AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}},
		},
		Comments: []mcpclient.Comment{
			{ID: 1, Comment: "Analyst note", Category: "human", CreatedAt: time.Date(2026, 8, 21, 8, 0, 0, 0, time.UTC)},
			{ID: 2, Comment: "Worker note", Category: "agent", Provenance: &mcpclient.AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1"}},
		},
		CaseDisposition: &mcpclient.CaseDisposition{Disposition: "active", Category: "human"},
	}

	for _, test := range []struct {
		mode         string
		wantTags     int
		wantComments int
		wantContext  bool
	}{
		{mode: scenario.AnnotationContextAll, wantTags: 2, wantComments: 2, wantContext: true},
		{mode: scenario.AnnotationContextHumanOnly, wantTags: 1, wantComments: 1, wantContext: true},
		{mode: scenario.AnnotationContextNone},
	} {
		t.Run(test.mode, func(t *testing.T) {
			engine := &Engine{scenario: &scenario.Scenario{AnnotationContext: test.mode}}
			annotations := engine.prepareEventData(event).Annotations
			if !test.wantContext {
				if annotations != nil {
					t.Fatalf("annotations = %#v, want hidden", annotations)
				}
				return
			}
			if annotations == nil || len(annotations.Tags) != test.wantTags || len(annotations.Comments) != test.wantComments {
				t.Fatalf("annotations = %#v", annotations)
			}
			if annotations.CaseDisposition == nil || annotations.CaseDisposition.Disposition != "active" {
				t.Fatalf("case disposition missing: %#v", annotations)
			}
			if test.mode == scenario.AnnotationContextAll && annotations.Tags[1].Provenance == nil {
				t.Fatalf("agent provenance missing: %#v", annotations.Tags)
			}
		})
	}
}

func TestAnnotationRevisionTracksOnlyVisibleAnnotationsButAlwaysTracksDisposition(t *testing.T) {
	base := &mcpclient.Event{EventID: "event-1"}
	agentUpdate := *base
	agentUpdate.Comments = []mcpclient.Comment{{Comment: "Worker note", Category: "agent"}}
	dismissed := agentUpdate
	dismissed.CaseDisposition = &mcpclient.CaseDisposition{Disposition: "dismissed", Reason: "false_positive"}

	humanOnly := &Engine{scenario: &scenario.Scenario{AnnotationContext: scenario.AnnotationContextHumanOnly}}
	if humanOnly.annotationRevision(base) != humanOnly.annotationRevision(&agentUpdate) {
		t.Fatal("human_only revision changed for an agent-only annotation")
	}
	if humanOnly.annotationRevision(&agentUpdate) == humanOnly.annotationRevision(&dismissed) {
		t.Fatal("human disposition was omitted from annotation revision")
	}

	all := &Engine{scenario: &scenario.Scenario{AnnotationContext: scenario.AnnotationContextAll}}
	if all.annotationRevision(base) == all.annotationRevision(&agentUpdate) {
		t.Fatal("all revision ignored an agent annotation")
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

	_, evidence := engine.buildLLMEvidence(primary, context, nil)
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

func TestContextTimeDistanceSaturates(t *testing.T) {
	// Time.Sub saturates at the minimum Duration for timestamps more than 292
	// years before the primary. Negating that value overflows back to a huge
	// negative distance, which every window check accepts and every ranking
	// sorts ahead of events minutes away.
	seedTime := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC)
	const sharedSHA256 = "31f81efbcde354e0ba3a65c83e3ddcb82959edc3d9e2f215ed852cefacca5df5"
	seed := mcpclient.Event{
		EventID: "seed", ObjectID: "File:/mnt/tools/evilkit/payload.exe", ObjectType: "file", Hostname: "host", ScanID: "scan",
		Timestamp: seedTime, TimeKind: "MODIFIED", TsPrecision: "second",
		RawObject: `{"path":"/mnt/tools/evilkit/payload.exe","sha256":"` + sharedSHA256 + `"}`,
	}
	candidateAt := func(eventID string, timestamp time.Time) mcpclient.Event {
		return mcpclient.Event{
			EventID: eventID, ObjectID: "reg:" + eventID, ObjectType: "registry value", Hostname: "host", ScanID: "scan",
			Timestamp: timestamp, TimeKind: "MODIFIED", TsPrecision: "second",
			RawObject: `{"data":"` + sharedSHA256 + `"}`,
		}
	}
	ancient := time.Date(1601, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		timestamp    time.Time
		wantVerified bool
	}{
		{name: "three minutes away", timestamp: seedTime.Add(3 * time.Minute), wantVerified: true},
		{name: "one hour away", timestamp: seedTime.Add(time.Hour)},
		{name: "year 1601", timestamp: ancient},
		{name: "year 2999", timestamp: time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate := candidateAt("candidate", tt.timestamp)
			if distance := contextTimeDistance(&seed, &candidate); distance < 0 {
				t.Errorf("contextTimeDistance() = %v, want a non-negative distance", distance)
			}
			proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "family"})
			if proof.Verified != tt.wantVerified {
				t.Errorf("proof = {type %s, verified %v, relationship %q}, want verified = %v",
					proof.RelationType, proof.Verified, proof.Relationship, tt.wantVerified)
			}
		})
	}

	t.Run("ancient event ranks after a nearby one", func(t *testing.T) {
		near := candidateAt("near", seedTime.Add(5*time.Minute))
		far := candidateAt("ancient", ancient)
		var gotIDs []string
		for _, event := range prioritizeContextEvents(&seed, []mcpclient.Event{far, near}) {
			gotIDs = append(gotIDs, event.EventID)
		}
		if want := []string{"near", "ancient"}; !slices.Equal(gotIDs, want) {
			t.Fatalf("ranked context = %v, want %v", gotIDs, want)
		}
	})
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
		EventID: "child", Depth: 2,
		Lineage: Lineage{SeedEventID: "seed", ParentEventID: "parent"},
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
	result := engine.ensureLineageEvidence(llm.EventData{EventID: "child"}, context, &TodoItem{Lineage: Lineage{SeedEventID: "seed"}})
	if len(result) != 1 || result[0].EventID != "context" {
		t.Fatalf("non-score-shadow context changed: %#v", result)
	}
}

func TestOmittedContextNoteMakesRoomWithinTheBudget(t *testing.T) {
	engine := &Engine{config: &agentconfig.Config{}}
	candidates := budgetContextEvents(4)
	primary := engine.prepareEventData(&mcpclient.Event{EventID: "finding", Title: "Suspicious service binary"})
	context := []llm.EventData{engine.prepareEventData(&candidates[0]), engine.prepareEventData(&candidates[1])}
	full := encodedSize(primary) + encodedSize(context[0]) + encodedSize(context[1])
	// The admitted evidence fills the budget, so the note has no room left.
	engine.config.DefaultLimits.MaxContextTokens = (full + charsPerTokenEstimate - 1) / charsPerTokenEstimate

	context = engine.noteOmittedContext(&primary, candidates, context)
	if len(context) != 1 || context[0].EventID != candidates[0].EventID {
		t.Fatalf("context = %#v, want the lowest-ranked event dropped for the note", context)
	}
	if !hasNote(primary.EvidenceNotes, "1 of 4", "3 lower-ranked") {
		t.Fatalf("evidence_notes = %#v, want 1 of 4 shown", primary.EvidenceNotes)
	}
	if _, maxBytes := engine.evidenceLimits(); encodedSize(primary)+encodedSize(context[0]) > maxBytes {
		t.Fatalf("evidence with note = %d bytes, budget %d", encodedSize(primary)+encodedSize(context[0]), maxBytes)
	}
}

func TestInterleaveTemporalSidesOrder(t *testing.T) {
	pivot := time.Date(2026, 1, 13, 9, 17, 12, 0, time.UTC)
	at := func(eventID string, offset time.Duration) mcpclient.Event {
		return mcpclient.Event{EventID: eventID, Timestamp: pivot.Add(offset), TimeKind: "MODIFIED", TsPrecision: "second"}
	}
	primary := at("primary", 0)
	b1, b2, b3 := at("b1", -time.Minute), at("b2", -2*time.Minute), at("b3", -3*time.Minute)
	a1, a2 := at("a1", time.Minute), at("a2", 2*time.Minute)
	n1, n2 := at("n1", 0), at("n2", 0)
	untimedPrimary := primary
	untimedPrimary.TimeKind = "UNTIMED"
	sameTime := at("same-time", 0)
	untimed := at("untimed", time.Minute)
	untimed.TimeKind = "UNTIMED"
	noPrecision := at("no-precision", time.Minute)
	noPrecision.TsPrecision = "none"
	zero := mcpclient.Event{EventID: "zero", TimeKind: "MODIFIED", TsPrecision: "second"}

	tests := []struct {
		name    string
		primary mcpclient.Event
		ranked  []mcpclient.Event
		tied    bool
		want    []string
	}{
		{name: "untimed primary keeps the ranking", primary: untimedPrimary, ranked: []mcpclient.Event{a1, b1}, want: []string{"a1", "b1"}},
		{name: "one event", primary: primary, ranked: []mcpclient.Event{b1}, want: []string{"b1"}},
		{name: "the side that gave fewer events goes next", primary: primary, ranked: []mcpclient.Event{b1, b2, b3, a1}, want: []string{"b1", "a1", "b2", "b3"}},
		{name: "after the pivot first", primary: primary, ranked: []mcpclient.Event{a1, a2, b1}, want: []string{"a1", "b1", "a2"}},
		{name: "a better ranked neutral event goes first", primary: primary, ranked: []mcpclient.Event{n1, b1, a1, n2}, want: []string{"n1", "b1", "a1", "n2"}},
		{name: "same time is neutral", primary: primary, ranked: []mcpclient.Event{b1, b2, sameTime, a1}, want: []string{"b1", "a1", "b2", "same-time"}},
		{name: "untimed is neutral", primary: primary, ranked: []mcpclient.Event{b1, b2, untimed, a1}, want: []string{"b1", "a1", "b2", "untimed"}},
		{name: "no precision is neutral", primary: primary, ranked: []mcpclient.Event{b1, b2, noPrecision, a1}, want: []string{"b1", "a1", "b2", "no-precision"}},
		{name: "zero timestamp is neutral", primary: primary, ranked: []mcpclient.Event{b1, b2, zero, a1}, want: []string{"b1", "a1", "b2", "zero"}},
		{
			name: "ties prefer before, then after, then neutral", primary: primary, ranked: []mcpclient.Event{n1, a1, a2, b1},
			tied: true, want: []string{"b1", "a1", "a2", "n1"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// Unless tied, events rank in the order of test.ranked.
			rank := make(map[string]int, len(test.ranked))
			for index, event := range test.ranked {
				rank[event.EventID] = index
			}
			less := func(left, right *mcpclient.Event) bool { return !test.tied && rank[left.EventID] < rank[right.EventID] }

			var got []string
			for _, event := range interleaveTemporalSides(&test.primary, test.ranked, less) {
				got = append(got, event.EventID)
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("interleaveTemporalSides() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestBuildLLMEvidenceAdmitsContextThatFitsInRankOrder(t *testing.T) {
	primary := untimedBudgetEvent("finding", "Suspicious service binary")
	context := budgetContextEvents(4)
	for index := range context {
		context[index].Score = float64(50 - index)
	}
	oversized := untimedBudgetEvent("oversized", "Oversized linked artifact")
	oversized.RawObject, oversized.Score = largeRawObject(), 49.5
	context = append(context, oversized)
	engine := &Engine{config: &agentconfig.Config{}}
	twoEvents := encodedSize(engine.prepareEventData(&primary)) +
		encodedSize(engine.prepareEventData(&context[0])) + encodedSize(engine.prepareEventData(&context[1]))

	tests := []struct {
		name      string
		maxEvents int
		maxBytes  int
		want      []string
	}{
		{name: "event cap", maxEvents: 3, maxBytes: 4000, want: []string{"context-00", "context-01", "context-02"}},
		{name: "byte budget", maxEvents: 10, maxBytes: twoEvents, want: []string{"context-00", "context-01"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine.config.DefaultLimits.MaxEventsPerExpansion = test.maxEvents
			engine.config.DefaultLimits.MaxContextTokens = (test.maxBytes + charsPerTokenEstimate - 1) / charsPerTokenEstimate

			data, evidence := engine.buildLLMEvidence(&primary, context, nil)
			if data.Details == nil {
				t.Fatalf("primary details were omitted: %#v", data)
			}
			var got []string
			for _, event := range evidence {
				got = append(got, event.EventID)
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("context = %v, want %v (the oversized event skipped)", got, test.want)
			}
		})
	}
}

func TestEnsureLineageEvidenceSkipsWhatDoesNotFit(t *testing.T) {
	engine := newScoreShadowTestEngine(&scoreShadowForensicClient{})
	engine.config = &agentconfig.Config{}
	engine.config.DefaultLimits.MaxEventsPerExpansion = 4
	engine.config.DefaultLimits.MaxContextTokens = 1000
	seed := untimedBudgetEvent("seed", "seed command")
	seed.RawObject = largeRawObject()
	engine.eventCache["seed"] = seed
	// Even without its details, the parent's title alone exceeds the budget.
	engine.eventCache["parent"] = untimedBudgetEvent("parent", strings.Repeat("p", 4096))
	oversized := untimedBudgetEvent("oversized", "Oversized linked artifact")
	oversized.RawObject = largeRawObject()
	small := untimedBudgetEvent("small", "Linked artifact")
	context := []llm.EventData{engine.prepareEventData(&oversized), engine.prepareEventData(&small)}

	todo := &TodoItem{EventID: "child", Depth: 2}
	todo.SeedEventID, todo.ParentEventID = "seed", "parent"

	result := engine.ensureLineageEvidence(llm.EventData{EventID: "child"}, context, todo)
	var got []string
	for _, event := range result {
		got = append(got, event.EventID)
	}
	if want := []string{"seed", "small"}; !slices.Equal(got, want) {
		t.Fatalf("lineage context = %v, want %v", got, want)
	}
	if len(result[0].Details) == 0 || len(result[0].Details) >= 40 || result[1].Details == nil {
		t.Fatalf("details sent: seed %d of 40 fields, small %v; want only the required seed shrunk", len(result[0].Details), result[1].Details != nil)
	}
}

func TestAdmitWithinBudget(t *testing.T) {
	primary := llm.EventData{EventID: "primary", Title: "Suspicious service binary"}
	small := func(eventID string) llm.EventData { return llm.EventData{EventID: eventID, Title: "linked artifact"} }
	rich := small("rich")
	rich.Details = map[string]interface{}{"blob": strings.Repeat("d", 2000)}
	shrunk := rich
	fitEventData(&shrunk, 0)
	// room is the budget that fits primary and exactly the given events.
	room := func(events ...llm.EventData) int {
		total := encodedSize(primary)
		for _, event := range events {
			total += encodedSize(event)
		}
		return total
	}

	tests := []struct {
		name       string
		candidates []llm.EventData
		required   string
		maxEvents  int
		maxBytes   int
		want       []string
		wantRead   int
	}{
		{
			name:       "an event that does not fit is skipped",
			candidates: []llm.EventData{small("a"), rich, small("b")},
			maxEvents:  5, maxBytes: room(small("a"), small("b")),
			want: []string{"a", "b"}, wantRead: 3,
		},
		{
			name:       "a required event loses its details to fit into half the room left",
			candidates: []llm.EventData{rich, small("a")},
			required:   "rich", maxEvents: 5, maxBytes: room(shrunk, shrunk, small("a")),
			want: []string{"rich", "a"}, wantRead: 2,
		},
		{
			name:       "a required event that does not fit without details is skipped",
			candidates: []llm.EventData{rich, small("a")},
			required:   "rich", maxEvents: 5, maxBytes: room(small("a")),
			want: []string{"a"}, wantRead: 2,
		},
		{
			name:       "nothing is read past the event cap",
			candidates: []llm.EventData{small("a"), small("b"), small("c")},
			maxEvents:  2, maxBytes: 32000,
			want: []string{"a", "b"}, wantRead: 2,
		},
		{
			name:       "the byte budget is shared by every admitted event",
			candidates: []llm.EventData{small("a"), small("b"), small("c"), small("d")},
			maxEvents:  10, maxBytes: room(small("a"), small("b")),
			want: []string{"a", "b"}, wantRead: 4,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			read := 0
			admitted := admitWithinBudget(primary, len(test.candidates), test.maxEvents, test.maxBytes, func(index int) (llm.EventData, bool) {
				read++
				return test.candidates[index], test.candidates[index].EventID == test.required
			})
			var got []string
			for _, event := range admitted {
				got = append(got, event.EventID)
				if event.EventID == test.required && len(event.Details) > 0 {
					t.Fatalf("required event %s was admitted with its details", event.EventID)
				}
			}
			if !slices.Equal(got, test.want) || read != test.wantRead {
				t.Fatalf("admitWithinBudget() = %v after reading %d candidates, want %v after %d", got, read, test.want, test.wantRead)
			}
		})
	}
}
