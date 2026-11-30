package scenario

import (
	"fmt"
	"strings"
)

// EventInvestigationConfig is the policy of a scenario that starts from one
// event. A run of such a scenario investigates that event along dimensions:
// what else is in its folder, what else names its account, and where else
// its rules matched. The engine reads the time neighborhood of every event it
// assesses, so the time around the event needs no dimension.
type EventInvestigationConfig struct {
	// Quota is the number of candidates each dimension contributes. Zero
	// uses DefaultEventInvestigationQuota.
	Quota int `yaml:"quota,omitempty" json:"quota,omitempty"`
}

const (
	// DefaultEventInvestigationQuota is the number of candidates a dimension
	// contributes when the scenario names none.
	DefaultEventInvestigationQuota = 10
	maxEventInvestigationQuota     = 50

	// The dimensions of an event investigation.
	EventDimensionFolder = "folder"
	EventDimensionUser   = "user"
	EventDimensionRule   = "rule"

	// The discovery families an event seed adds.
	eventSeedFamily   = "seed-event"
	eventFolderFamily = "same-folder"
	eventUserFamily   = "same-account"
	eventRuleFamily   = "same-rule"

	// maxEventSeedRules bounds the rules of a seed that become searches.
	maxEventSeedRules = 3
)

// EventAccountObjectTypes are the object types the account dimension
// searches: what an account does or has, such as its processes, log entries,
// sessions and tasks. A file below a user's profile names the account in its
// path without saying anything the account did, and in a real case such
// files were 97 of 100 events that name an account; they are left out.
var EventAccountObjectTypes = []string{
	"process", "process start", "eventlog entry", "log line",
	"LSA session", "logged in user", "Windows user", "Unix user", "user profile",
	"scheduled task", "registry scheduled task", "cron job",
	"Windows service", "systemd service", "autorun entry", "authorized_keys entry",
	"web page visit", "web download", "jump list entry", "shellbag entry", "network share",
}

// EventDimensions lists the dimensions in the order they are offered.
var EventDimensions = []string{EventDimensionFolder, EventDimensionUser, EventDimensionRule}

func (s *Scenario) validateEventInvestigation() error {
	if s.EventInvestigation == nil {
		return nil
	}
	if quota := s.EventInvestigation.Quota; quota < 0 || quota > maxEventInvestigationQuota {
		return fmt.Errorf("event_investigation.quota must be between 0 and %d", maxEventInvestigationQuota)
	}
	return nil
}

// EventSeed is the event a run starts from, and the literals of that event
// that its dimensions search for. The literals are evidence: they are given
// to the engine's searches and never written into the mission.
type EventSeed struct {
	EventID string
	// ObjectID finds the seed itself: THOR's ID of its object.
	ObjectID string
	// Folder is the folder of the seed's file, with its trailing separator;
	// User the account it names, without a domain; Rules the names of the
	// rules that matched it. Each is empty when the seed has none.
	Folder string
	User   string
	Rules  []string
}

// Literal returns what dimension searches for, the first of the rules for
// the rule dimension; empty when the seed has nothing for it.
func (seed EventSeed) Literal(dimension string) string {
	switch dimension {
	case EventDimensionFolder:
		return strings.TrimSpace(seed.Folder)
	case EventDimensionUser:
		return strings.TrimSpace(seed.User)
	case EventDimensionRule:
		for _, rule := range seed.Rules {
			if rule = strings.TrimSpace(rule); rule != "" {
				return rule
			}
		}
	}
	return ""
}

// WithEventSeed returns a copy of the scenario that investigates seed along
// dimensions: a deterministic discovery of the seed and of what each
// dimension names, and the mission with a note on where the run starts. A
// dimension the seed has nothing for is left out, as is one that is not
// asked for. Nil dimensions ask for every one; an empty list asks for none,
// which investigates the seed alone. The run assesses these candidates only:
// the events around them are context, and none of them becomes a candidate.
//
// The mission is an instruction to the model, and an event is evidence an
// attacker may have written. The note therefore names the seed by its event
// ID and the dimensions by fixed words only: no title, path, account or rule
// name of the event reaches the mission.
func (s *Scenario) WithEventSeed(seed EventSeed, dimensions []string) (*Scenario, error) {
	if s.EventInvestigation == nil {
		return nil, fmt.Errorf("scenario %q does not start from an event: it has no event_investigation section", s.ID)
	}
	eventID, objectID := strings.TrimSpace(seed.EventID), strings.TrimSpace(seed.ObjectID)
	if eventID == "" || objectID == "" {
		return nil, fmt.Errorf("the event has no object ID to find it by")
	}
	wanted := make(map[string]bool)
	for _, dimension := range dimensions {
		dimension = strings.ToLower(strings.TrimSpace(dimension))
		if dimension == "" {
			continue
		}
		if dimension != EventDimensionFolder && dimension != EventDimensionUser && dimension != EventDimensionRule {
			return nil, fmt.Errorf("unknown dimension %q: use %s", dimension, strings.Join(EventDimensions, ", "))
		}
		wanted[dimension] = true
	}
	all := dimensions == nil

	quota := s.EventInvestigation.Quota
	if quota == 0 {
		quota = DefaultEventInvestigationQuota
	}
	family := func(id string, familyQuota int, literals ...string) DeterministicDiscoveryFamily {
		added := DeterministicDiscoveryFamily{ID: id, Quota: familyQuota}
		for _, literal := range literals {
			added.Queries = append(added.Queries, DeterministicDiscoveryQuery{Text: literal})
			added.MatchTerms = append(added.MatchTerms, literal)
		}
		return added
	}
	// The seed is read by its event ID. Its object ID is what the family's
	// search would ask for, and other events name it too: the other rows of
	// the object, one for each of its timestamps, and what refers to it.
	seedFamily := family(eventSeedFamily, 1, objectID)
	seedFamily.EventIDs = []string{eventID}
	families := []DeterministicDiscoveryFamily{seedFamily}
	var notes []string
	if folder := seed.Literal(EventDimensionFolder); folder != "" && (all || wanted[EventDimensionFolder]) {
		families = append(families, family(eventFolderFamily, quota, folder))
		notes = append(notes, eventFolderFamily+": events that name the folder of the seed's file")
	}
	if user := seed.Literal(EventDimensionUser); user != "" && (all || wanted[EventDimensionUser]) {
		// One search for each kind of account activity: a search of every
		// event would spend its pages on the files of the user's profile.
		account := DeterministicDiscoveryFamily{
			ID: eventUserFamily, Quota: quota, MatchTerms: []string{user}, ObjectTypes: EventAccountObjectTypes,
		}
		for _, objectType := range EventAccountObjectTypes {
			account.Queries = append(account.Queries, DeterministicDiscoveryQuery{Text: user, ObjectType: objectType})
		}
		families = append(families, account)
		notes = append(notes, eventUserFamily+": processes, log entries, sessions, tasks and other activity that name the account of the seed")
	}
	if all || wanted[EventDimensionRule] {
		var rules []string
		seen := make(map[string]bool)
		for _, rule := range seed.Rules {
			rule = strings.TrimSpace(rule)
			if key := strings.ToLower(rule); rule != "" && !seen[key] && len(rules) < maxEventSeedRules {
				seen[key] = true
				rules = append(rules, rule)
			}
		}
		if len(rules) > 0 {
			families = append(families, family(eventRuleFamily, quota, rules...))
			notes = append(notes, eventRuleFamily+": events that a rule of the seed also matched")
		}
	}

	seeded := *s
	seeded.EventInvestigation = nil
	// The run list tells one investigation from another by its event.
	seeded.Name = fmt.Sprintf("%s (event %s)", s.Name, eventID)
	// The run assesses the seed and what its dimensions select, and follows
	// nothing from there: the analyst chose its extent in the dialog.
	seeded.DeterministicDiscovery = &DeterministicDiscoveryConfig{Families: families, RootsOnly: true}
	var note strings.Builder
	note.WriteString(strings.TrimRight(s.Mission, "\n"))
	note.WriteString("\n\nWhere this run starts:\n")
	fmt.Fprintf(&note, "  The seed is the event with ID %s, the one candidate of the family %s.\n", eventID, eventSeedFamily)
	if len(notes) == 0 {
		note.WriteString("  The engine selected no further candidates: assess the seed with its context.\n")
	} else {
		note.WriteString("  The engine selected the other candidates from the case, by family:\n")
		for _, line := range notes {
			note.WriteString("  - " + line + "\n")
		}
	}
	note.WriteString("  The events around the time of each candidate are part of its context.\n")
	seeded.Mission = note.String()
	if err := seeded.Validate(); err != nil {
		return nil, fmt.Errorf("the event gives no valid investigation: %w", err)
	}
	return &seeded, nil
}
