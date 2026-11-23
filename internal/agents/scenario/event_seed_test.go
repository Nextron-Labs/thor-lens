package scenario

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const seededScenario = `version: 1
id: event-investigation
name: Event investigation
event_investigation:
  quota: 4
mission: |
  Investigate the seed.
`

func parseSeeded(t *testing.T, text string) *Scenario {
	t.Helper()
	sc, err := ParseScenario([]byte(text))
	if err != nil {
		t.Fatalf("ParseScenario() error = %v", err)
	}
	if err := sc.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	return sc
}

// familyOutline writes each family as "id quota: literal, literal".
func familyOutline(sc *Scenario) []string {
	var lines []string
	for _, family := range sc.DeterministicDiscovery.Families {
		var literals []string
		for _, query := range family.Queries {
			// The account family asks once for each object type.
			if !slices.Contains(literals, query.Text) {
				literals = append(literals, query.Text)
			}
		}
		if !reflect.DeepEqual(literals, family.MatchTerms) {
			literals = append(literals, "(terms differ)")
		}
		lines = append(lines, family.ID+" "+string(rune('0'+family.Quota))+": "+strings.Join(literals, ", "))
	}
	return lines
}

var testSeed = EventSeed{
	EventID:  "27044343a2bc5926",
	ObjectID: "a2c7d5e4-3f3d-4f25-9a64-5fa30ec49cc3",
	Folder:   `C:\xampp\htdocs\plugins\wp2shell\`,
	User:     "wpadmin",
	Rules:    []string{"SUSP_Shellcode", " susp_shellcode ", "", "HKTL_Meterpreter", "A", "B"},
}

func TestWithEventSeedSearchesForTheSeedAndItsDimensions(t *testing.T) {
	sc := parseSeeded(t, seededScenario)
	if !sc.Info("built-in/event-investigation.yaml").StartsFromEvent {
		t.Fatal("the scenario's info does not say that it starts from an event")
	}

	seeded, err := sc.WithEventSeed(testSeed, nil)
	if err != nil {
		t.Fatalf("WithEventSeed() error = %v", err)
	}
	if want := sc.Name + " (event 27044343a2bc5926)"; seeded.Name != want {
		t.Errorf("name of the seeded scenario = %q, want %q", seeded.Name, want)
	}
	// The seed alone, then each dimension with the scenario's quota; a rule
	// is searched once whatever its case, and at most three rules are.
	want := []string{
		"seed-event 1: a2c7d5e4-3f3d-4f25-9a64-5fa30ec49cc3",
		`same-folder 4: C:\xampp\htdocs\plugins\wp2shell\`,
		"same-account 4: wpadmin",
		"same-rule 4: SUSP_Shellcode, HKTL_Meterpreter, A",
	}
	if got := familyOutline(seeded); !reflect.DeepEqual(got, want) {
		t.Fatalf("families =\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	// The seed is read by its event ID, not found by the search for its
	// object ID, and the run follows nothing from what it selected.
	discovery := seeded.DeterministicDiscovery
	if got := discovery.Families[0].EventIDs; !reflect.DeepEqual(got, []string{testSeed.EventID}) {
		t.Errorf("events of the seed family = %q, want the seed alone", got)
	}
	for _, family := range discovery.Families[1:] {
		if len(family.EventIDs) != 0 {
			t.Errorf("family %s names events %q, want a dimension to search", family.ID, family.EventIDs)
		}
	}
	if !discovery.RootsOnly {
		t.Error("the seeded discovery follows the context of its candidates")
	}
	// The folder and the rules are searched in every event. The account is
	// searched in what an account does, once for each of those object types:
	// not in files, whose paths below a user's profile name the account.
	for _, family := range seeded.DeterministicDiscovery.Families {
		var types []string
		for _, query := range family.Queries {
			if query.ObjectType != "" {
				types = append(types, query.ObjectType)
			}
		}
		if family.ID != "same-account" {
			if len(types) > 0 || len(family.ObjectTypes) > 0 {
				t.Errorf("family %s is limited to object types %q", family.ID, types)
			}
			continue
		}
		if !reflect.DeepEqual(types, EventAccountObjectTypes) || !reflect.DeepEqual(family.ObjectTypes, EventAccountObjectTypes) {
			t.Errorf("account family searches the object types %q and admits %q", types, family.ObjectTypes)
		}
		if !slices.Contains(types, "process") || !slices.Contains(types, "eventlog entry") || slices.Contains(types, "file") || slices.Contains(types, "MFT entry") {
			t.Errorf("account object types = %q", types)
		}
	}
	// The run is an ordinary deterministic discovery, and the scenario the
	// service loaded is unchanged.
	if seeded.EventInvestigation != nil || sc.DeterministicDiscovery != nil || sc.EventInvestigation == nil {
		t.Fatalf("seeded = %+v, original = %+v", seeded.EventInvestigation, sc.DeterministicDiscovery)
	}
	if err := seeded.Validate(); err != nil {
		t.Fatalf("seeded scenario: %v", err)
	}
}

func TestWithEventSeedKeepsEvidenceOutOfTheMission(t *testing.T) {
	seeded, err := parseSeeded(t, seededScenario).WithEventSeed(testSeed, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The mission is an instruction: it names the seed by its event ID and
	// the dimensions by fixed words, and nothing an attacker could have
	// written into a path, an account or a rule name.
	if !strings.HasPrefix(seeded.Mission, "Investigate the seed.\n\nWhere this run starts:\n") {
		t.Fatalf("mission = %q", seeded.Mission)
	}
	for _, want := range []string{"27044343a2bc5926", "seed-event", "same-folder", "same-account", "same-rule", "around the time"} {
		if !strings.Contains(seeded.Mission, want) {
			t.Errorf("mission lacks %q:\n%s", want, seeded.Mission)
		}
	}
	for _, evidence := range []string{"wp2shell", "wpadmin", "SUSP_Shellcode", testSeed.ObjectID} {
		if strings.Contains(seeded.Mission, evidence) {
			t.Errorf("mission holds the evidence text %q:\n%s", evidence, seeded.Mission)
		}
	}
}

func TestWithEventSeedLeavesOutWhatIsNotAskedForOrNotThere(t *testing.T) {
	sc := parseSeeded(t, seededScenario)

	asked, err := sc.WithEventSeed(testSeed, []string{" Folder ", "rule"})
	if err != nil {
		t.Fatal(err)
	}
	if got := familyOutline(asked); len(got) != 3 || !strings.HasPrefix(got[1], "same-folder") || !strings.HasPrefix(got[2], "same-rule") {
		t.Fatalf("families = %v", got)
	}
	if strings.Contains(asked.Mission, "same-account") {
		t.Fatalf("mission names a dimension that was not asked for:\n%s", asked.Mission)
	}

	// An empty list asks for no dimension: the seed alone, with its context.
	alone, err := sc.WithEventSeed(testSeed, []string{})
	if err != nil {
		t.Fatal(err)
	}
	if got := familyOutline(alone); len(got) != 1 || !strings.HasPrefix(got[0], "seed-event") {
		t.Fatalf("families of the seed alone = %v", got)
	}

	// An event that names no folder, account or rule is still investigated
	// with its context.
	bare, err := sc.WithEventSeed(EventSeed{EventID: "00000000000000ab", ObjectID: "object-1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := familyOutline(bare); !reflect.DeepEqual(got, []string{"seed-event 1: object-1"}) {
		t.Fatalf("families = %v", got)
	}
	if !strings.Contains(bare.Mission, "selected no further candidates") {
		t.Fatalf("mission = %q", bare.Mission)
	}

	// The default quota, for a scenario that names none.
	plain := parseSeeded(t, strings.Replace(seededScenario, "  quota: 4\n", "  quota: 0\n", 1))
	defaulted, err := plain.WithEventSeed(testSeed, []string{"user"})
	if err != nil || defaulted.DeterministicDiscovery.Families[1].Quota != DefaultEventInvestigationQuota {
		t.Fatalf("default quota: %v, families %+v", err, defaulted)
	}
}

func TestWithEventSeedRefusesWhatCannotStart(t *testing.T) {
	sc := parseSeeded(t, seededScenario)
	for name, test := range map[string]struct {
		seed       EventSeed
		dimensions []string
		want       string
	}{
		"no object ID":      {EventSeed{EventID: "00000000000000ab"}, nil, "no object ID"},
		"no event ID":       {EventSeed{ObjectID: "object-1"}, nil, "no object ID"},
		"unknown dimension": {testSeed, []string{"hash"}, `unknown dimension "hash"`},
	} {
		if _, err := sc.WithEventSeed(test.seed, test.dimensions); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want %q", name, err, test.want)
		}
	}

	ordinary := parseSeeded(t, "version: 1\nid: plain\nname: Plain\nmission: |\n  Look around.\n")
	if _, err := ordinary.WithEventSeed(testSeed, nil); err == nil || !strings.Contains(err.Error(), "does not start from an event") {
		t.Fatalf("ordinary scenario: error = %v", err)
	}
}

func TestEventInvestigationExcludesTheOtherPoliciesAndBoundsItsQuota(t *testing.T) {
	for name, text := range map[string]string{
		"with deterministic discovery": seededScenario + "deterministic_discovery:\n  families:\n    - id: a\n      quota: 1\n      queries:\n        - text: 'x'\n      match_terms: ['x']\n",
		"quota too high":               strings.Replace(seededScenario, "quota: 4", "quota: 51", 1),
		"negative quota":               strings.Replace(seededScenario, "quota: 4", "quota: -1", 1),
	} {
		sc, err := ParseScenario([]byte(text))
		if err == nil {
			err = sc.Validate()
		}
		if err == nil || !strings.Contains(err.Error(), "event_investigation") {
			t.Errorf("%s: error = %v, want one about event_investigation", name, err)
		}
	}
}

func TestBuiltInEventInvestigationStartsFromAnEvent(t *testing.T) {
	sc, err := LoadScenario(filepath.Join("..", "..", "..", "scenarios", "built-in", "event-investigation.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if sc.EventInvestigation == nil || sc.ID != "event-investigation" {
		t.Fatalf("scenario = %+v", sc)
	}
	seeded, err := sc.WithEventSeed(testSeed, nil)
	if err != nil || len(seeded.DeterministicDiscovery.Families) != 4 {
		t.Fatalf("WithEventSeed() = %+v, error %v", seeded, err)
	}
}
