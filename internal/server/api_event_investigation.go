package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/NextronSystems/thor-lens/internal/storage"
)

// eventInvestigationScenarioPath is the built-in scenario an event
// investigation runs, as a path below the scenario directory.
const eventInvestigationScenarioPath = builtInScenarioDir + "/event-investigation.yaml"

// genericAccounts are the accounts that nearly every object of a system
// names: "what else did this account do" has no answer for them, and their
// names are also words of ordinary paths.
var genericAccounts = map[string]bool{
	"system": true, "local service": true, "network service": true, "localsystem": true,
	"trustedinstaller": true, "administrators": true, "users": true, "everyone": true,
	"authenticated users": true, "root": true, "nobody": true,
}

// systemFolders hold thousands of ordinary programs and libraries: "what
// else is in this folder" has no answer for them.
var systemFolders = map[string]bool{
	`c:\windows\system32\`: true, `c:\windows\syswow64\`: true,
	"/usr/bin/": true, "/usr/sbin/": true, "/usr/lib/": true, "/usr/lib64/": true, "/usr/libexec/": true,
}

// minEventLiteral is the least a dimension's search text must have: a
// shorter one matches too much of a case to be a lead.
const minEventLiteral = 4

// eventAccount returns the account an event names, without the domain or
// computer before it: the owner of a process or a file, the user of a
// session, a task or a service. It returns nothing for an account that says
// nothing about who acted.
func eventAccount(rawObject string) string {
	var object struct {
		Owner       json.RawMessage `json:"owner"`
		User        json.RawMessage `json:"user"`
		RunAsUser   json.RawMessage `json:"run_as_user"`
		Permissions struct {
			Owner json.RawMessage `json:"owner"`
		} `json:"permissions"`
	}
	if json.Unmarshal([]byte(rawObject), &object) != nil {
		return ""
	}
	for _, field := range []json.RawMessage{object.Owner, object.User, object.RunAsUser, object.Permissions.Owner} {
		var account string
		if json.Unmarshal(field, &account) != nil {
			continue
		}
		account = strings.TrimSpace(account)
		if index := strings.LastIndex(account, `\`); index >= 0 {
			account = account[index+1:]
		}
		if len(account) >= minEventLiteral && !genericAccounts[strings.ToLower(account)] {
			return account
		}
	}
	return ""
}

// eventRules returns the names of the rules that matched an event, each
// once, in the order of its reasons.
func eventRules(rawReasons string) []string {
	var reasons []struct {
		Signature struct {
			RuleName string `json:"rule_name"`
		} `json:"signature"`
	}
	if json.Unmarshal([]byte(rawReasons), &reasons) != nil {
		return nil
	}
	var rules []string
	seen := make(map[string]bool)
	for _, reason := range reasons {
		rule := strings.TrimSpace(reason.Signature.RuleName)
		if key := strings.ToLower(rule); len(rule) >= minEventLiteral && !seen[key] {
			seen[key] = true
			rules = append(rules, rule)
		}
	}
	return rules
}

// eventFolder returns the folder of a file path with its trailing separator,
// as the paths of the files in it begin. It returns nothing for a path whose
// folder is a drive, the root, a folder directly below them, or a system
// folder: "what else is in C:\Windows" is no lead.
func eventFolder(displayPath string) string {
	separator := `\`
	if strings.HasPrefix(displayPath, "/") {
		separator = "/"
	}
	index := strings.LastIndex(displayPath, separator)
	if index <= 0 {
		return ""
	}
	folder := displayPath[:index+1]
	if strings.Count(folder, separator) < 3 || systemFolders[strings.ToLower(folder)] {
		return ""
	}
	return folder
}

// eventInvestigationSeed reads the event an investigation starts from and
// what its dimensions search for. On failure it writes the error response
// and reports false.
func (h *APIHandler) eventInvestigationSeed(w http.ResponseWriter, r *http.Request, eventID string) (scenario.EventSeed, *storage.EventRow, bool) {
	event, err := h.query.GetEventDetailContext(r.Context(), eventID)
	if err == nil && strings.TrimSpace(event.ObjectID) == "" {
		writeError(w, http.StatusBadRequest, "The event has no object ID, so an investigation cannot find it")
		return scenario.EventSeed{}, nil, false
	}
	var location *storage.SystemLocation
	if err == nil {
		// The file tree's place of the event: its own path, or the image of
		// a process.
		location, err = h.query.GetSystemLocationContext(r.Context(), eventID, true)
	}
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			writeError(w, http.StatusNotFound, "Event not found")
		case requestCancelled(w, r):
		default:
			writeInternalError(w, r, "Failed to read the event to investigate", err)
		}
		return scenario.EventSeed{}, nil, false
	}
	seed := scenario.EventSeed{
		EventID:  event.EventID,
		ObjectID: strings.TrimSpace(event.ObjectID),
		User:     eventAccount(event.RawObject),
		Rules:    eventRules(event.RawReasons),
	}
	if location.Kind == storage.SystemTreeFiles {
		seed.Folder = eventFolder(location.DisplayPath)
	}
	return seed, event, true
}

// eventInvestigationDimension is one dimension of an investigation as the
// dialog offers it: what it would search for, or that the event has nothing
// for it.
type eventInvestigationDimension struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Value is the text the dimension searches the case for.
	Value     string `json:"value,omitempty"`
	Available bool   `json:"available"`
}

// eventInvestigationResponse says what an investigation of an event would
// do, before it is started.
type eventInvestigationResponse struct {
	EventID      string `json:"event_id"`
	ScenarioPath string `json:"scenario_path"`
	// Available reports that the service can start the investigation; Reason
	// says why not.
	Available  bool                          `json:"available"`
	Reason     string                        `json:"reason,omitempty"`
	Dimensions []eventInvestigationDimension `json:"dimensions"`
	// Quota is the number of events each dimension contributes.
	Quota int `json:"quota"`
}

var eventDimensionLabels = map[string]string{
	scenario.EventDimensionFolder: "Same folder",
	scenario.EventDimensionUser:   "Same account",
	scenario.EventDimensionRule:   "Same rule",
}

// HandleEventInvestigation returns what an AI investigation that starts from
// an event would search the case for: the folder, the account and the rules
// of the event.
func (h *APIHandler) HandleEventInvestigation(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	if eventID == "" {
		writeError(w, http.StatusBadRequest, "Event ID required")
		return
	}
	seed, _, ok := h.eventInvestigationSeed(w, r, eventID)
	if !ok {
		return
	}
	response := &eventInvestigationResponse{
		EventID:      seed.EventID,
		ScenarioPath: eventInvestigationScenarioPath,
		Quota:        scenario.DefaultEventInvestigationQuota,
		Dimensions:   make([]eventInvestigationDimension, 0, len(scenario.EventDimensions)),
	}
	for _, dimension := range scenario.EventDimensions {
		value := seed.Literal(dimension)
		if dimension == scenario.EventDimensionRule && len(seed.Rules) > 1 {
			value = strings.Join(seed.Rules[:min(len(seed.Rules), 3)], ", ")
		}
		response.Dimensions = append(response.Dimensions, eventInvestigationDimension{
			ID: dimension, Label: eventDimensionLabels[dimension], Value: value, Available: value != "",
		})
	}
	if h.agentService == nil {
		response.Reason = "AI agents are not available for this case; the server log says why"
	} else if sc, err := h.agentService.EventInvestigationScenario(eventInvestigationScenarioPath); err != nil {
		response.Reason = err.Error()
	} else {
		response.Available = true
		if sc.EventInvestigation.Quota > 0 {
			response.Quota = sc.EventInvestigation.Quota
		}
	}
	writeJSON(w, response)
}
