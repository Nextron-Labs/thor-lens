package engine

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

var allRedaction = agentconfig.RedactionConfig{StripHostnames: true, StripUsernames: true, StripPaths: true, StripIPs: true}

// detailString reads the string at a path of nested detail maps.
func detailString(t *testing.T, details map[string]interface{}, path ...string) string {
	t.Helper()
	var value interface{} = details
	for _, key := range path {
		object, ok := value.(map[string]interface{})
		if !ok {
			t.Fatalf("details have no object at %q: %#v", key, value)
		}
		value = object[key]
	}
	text, ok := value.(string)
	if !ok {
		t.Fatalf("details have no string at %v: %#v", path, value)
	}
	return text
}

func requirePseudonym(t *testing.T, kind, value string) {
	t.Helper()
	if !regexp.MustCompile(`^` + kind + `_[0-9]+$`).MatchString(value) {
		t.Fatalf("value = %q, want a %s_n pseudonym", value, kind)
	}
}

// The forms below name the same user alice on the host WS-ALICE-01 of the
// domain CORP: a process owner, an ACL group, the eventlog Computer and
// account fields, a machine account, a UNC path, user@domain, and DOMAIN\user
// in free text. Every form is masked, and every occurrence of one identity
// gets the same pseudonym, so the model can still correlate them.
func TestRedactionPseudonymizesEachIdentityFormStably(t *testing.T) {
	engine := redactionTestEngine(allRedaction, nil)
	process := llm.EventData{
		EventID: "process", ObjectType: "process", Title: "svch0st.exe",
		Entity: `C:\Users\alice\AppData\Local\Temp\svch0st.exe -connect \\fileserver01\finance\q3.xlsx`,
		Details: map[string]interface{}{
			"owner": `CORP\alice`,
			"image": map[string]interface{}{"permissions": map[string]interface{}{
				"owner": `CORP\alice`,
				"acl": []interface{}{
					map[string]interface{}{"group": `NT AUTHORITY\SYSTEM`, "access": "F"},
					map[string]interface{}{"group": `CORP\alice`, "access": "F"},
				},
			}},
		},
	}
	context := []llm.EventData{
		{
			EventID: "logon", ObjectType: "eventlog entry", Title: "Microsoft-Windows-Security-Auditing [4624]",
			Details: map[string]interface{}{"entry": map[string]interface{}{
				"Computer": "ws-alice-01", "TargetUserName": "alice", "TargetDomainName": "CORP",
				"SubjectUserName": "WS-ALICE-01$", "WorkstationName": "WS-ALICE-01", "IpAddress": "10.20.30.40",
			}},
			References: []interface{}{map[string]interface{}{"target_id": `File:\\fileserver01\finance\q3.xlsx`}},
		},
		{EventID: "line", ObjectType: "log line", Title: `alice@corp.example.com signed in on WS-ALICE-01 as CORP\alice`},
	}

	engine.redactLLMRequest(&process, context)

	payload, err := json.Marshal([]interface{}{process, context})
	if err != nil {
		t.Fatal(err)
	}
	for _, identity := range []string{"alice", "ws-alice-01", "fileserver01", "corp", "10.20.30.40", "finance"} {
		if strings.Contains(strings.ToLower(string(payload)), identity) {
			t.Fatalf("model request still contains %q:\n%s", identity, payload)
		}
	}

	entry := context[0].Details
	user := detailString(t, entry, "entry", "TargetUserName")
	domain := detailString(t, entry, "entry", "TargetDomainName")
	computer := detailString(t, entry, "entry", "Computer")
	requirePseudonym(t, "USER", user)
	requirePseudonym(t, "HOST", domain)
	requirePseudonym(t, "HOST", computer)
	account := domain + `\` + user
	for name, got := range map[string]string{
		"process owner":   detailString(t, process.Details, "owner"),
		"file owner":      detailString(t, process.Details, "image", "permissions", "owner"),
		"workstation":     detailString(t, entry, "entry", "WorkstationName") + `\` + user,
		"machine account": strings.TrimSuffix(detailString(t, entry, "entry", "SubjectUserName"), "$") + `\` + user,
	} {
		want := account
		if name == "workstation" || name == "machine account" {
			want = computer + `\` + user
		}
		if got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	acl, _ := process.Details["image"].(map[string]interface{})["permissions"].(map[string]interface{})["acl"].([]interface{})
	if group := acl[0].(map[string]interface{})["group"]; group != `NT AUTHORITY\SYSTEM` {
		t.Errorf("well-known principal = %q, want it kept", group)
	}
	if group := acl[1].(map[string]interface{})["group"]; group != account {
		t.Errorf("ACL group = %q, want %q", group, account)
	}
	if !strings.Contains(process.Entity, `\Users\`+user+`\AppData\Local\Temp\svch0st.exe`) {
		t.Errorf("entity = %q, want the profile segment as %s and the rest of the path kept", process.Entity, user)
	}
	share := regexp.MustCompile(`\\\\(HOST_[0-9]+)\\(DIR_[0-9]+)\\q3\.xlsx`)
	entityShare := share.FindStringSubmatch(process.Entity)
	reference, _ := context[0].References.([]interface{})[0].(map[string]interface{})["target_id"].(string)
	referenceShare := share.FindStringSubmatch(reference)
	if entityShare == nil || referenceShare == nil || entityShare[0] != referenceShare[0] {
		t.Errorf("UNC path in entity %q and reference %q, want one masked host and share with the file name kept", process.Entity, reference)
	}
	if title := context[1].Title; !strings.HasPrefix(title, user+"@HOST_") || !strings.Contains(title, " on "+computer+" as "+account) {
		t.Errorf("free-text title = %q, want %s@HOST_n, %s and %s", title, user, computer, account)
	}
}

// A command line keeps everything that is evidence (file names, arguments,
// URLs, hashes, rule names, well-known locations and shares) while its user,
// hosts and other directory names are masked one by one.
func TestRedactionMasksCommandLineIdentitiesAndKeepsIndicators(t *testing.T) {
	const command = `"C:\Users\alice\AppData\Local\Temp\svch0st.exe" -nop -enc SQBFAFgA; ` +
		`copy \\fileserver01\c$\tools\mimikatz.exe C:\ProgramData\upd.ps1 && runas /user:CORP\alice cmd.exe ` +
		`https://evil.example/stage2.bin 4d42711b63f90ff9af3d6c8e4edb3ff08cab6fe5131d9a43f4d10d1ca51f7378`
	engine := redactionTestEngine(allRedaction, nil)
	event := llm.EventData{
		EventID: "process", ObjectType: "process", Title: "svch0st.exe", Entity: command,
		Details: map[string]interface{}{
			"command": command,
			"path":    `C:\Users\alice\Downloads\Firefox Installer.exe`,
			"tree":    []interface{}{`C:\Windows\explorer.exe`, `C:\Users\alice\AppData\Local\Temp\svch0st.exe`},
		},
		Reasons: []interface{}{map[string]interface{}{
			"summary":   "YARA rule HKTL_Mimikatz_Jul22 matches",
			"signature": map[string]interface{}{"rule_name": "HKTL_Mimikatz_Jul22"},
		}},
	}
	engine.redactLLMRequest(&event, nil)

	command0 := detailString(t, event.Details, "command")
	for name, got := range map[string]string{"entity": event.Entity, "command": command0} {
		for _, identity := range []string{"alice", "fileserver01", "CORP", "tools"} {
			if strings.Contains(got, identity) {
				t.Errorf("%s = %q, still contains %q", name, got, identity)
			}
		}
		for _, indicator := range []string{
			`\AppData\Local\Temp\svch0st.exe" -nop -enc SQBFAFgA;`, `\c$\`, `\mimikatz.exe `,
			`C:\ProgramData\upd.ps1 && runas /user:`, ` cmd.exe https://evil.example/stage2.bin `,
			"4d42711b63f90ff9af3d6c8e4edb3ff08cab6fe5131d9a43f4d10d1ca51f7378",
		} {
			if !strings.Contains(got, indicator) {
				t.Errorf("%s = %q, lost the indicator %q", name, got, indicator)
			}
		}
	}
	if path := detailString(t, event.Details, "path"); !regexp.MustCompile(`^C:\\Users\\USER_[0-9]+\\Downloads\\Firefox Installer\.exe$`).MatchString(path) {
		t.Errorf("path field = %q, want only the profile segment masked", path)
	}
	tree, _ := event.Details["tree"].([]interface{})
	if len(tree) != 2 || tree[0] != `C:\Windows\explorer.exe` || !strings.HasSuffix(tree[1].(string), `\AppData\Local\Temp\svch0st.exe`) {
		t.Errorf("process tree = %#v, want system paths and file names kept", tree)
	}
	reasons, _ := json.Marshal(event.Reasons)
	if strings.Count(string(reasons), "HKTL_Mimikatz_Jul22") != 2 {
		t.Errorf("reasons = %s, want the rule name kept", reasons)
	}
}

// pseudonymEchoModel writes the masked owner and hostname it was shown into
// its assessment, a tag and a comment, together with a placeholder-shaped
// token that no evidence contains, as a model may do.
type pseudonymEchoModel struct {
	assessmentVerdictModel
	analyzed llm.EventData
}

func (m *pseudonymEchoModel) AnalyzeEvent(_ context.Context, event llm.EventData, _ []llm.EventData) (*llm.Analysis, error) {
	m.analyzed = event
	owner, _ := event.Details["owner"].(string)
	return &llm.Analysis{
		Summary:  "Started as " + owner + " on " + event.Hostname + "; USER_99 is not in the evidence",
		Severity: "high", Disposition: "malicious", Confidence: 0.9,
	}, nil
}

func (m *pseudonymEchoModel) DecideActions(_ context.Context, event llm.EventData, _ *llm.Analysis, _ []llm.GoalData) (*llm.ActionPlan, error) {
	owner, _ := event.Details["owner"].(string)
	user := owner[strings.LastIndex(owner, `\`)+1:]
	return &llm.ActionPlan{Actions: []llm.Action{
		{Type: "tag", Value: user + "-session"},
		{Type: "comment", Value: "Started by " + owner + " on " + event.Hostname + " (USER_99 is unrelated)"},
	}}, nil
}

// What the model wrote with pseudonyms is stored with the real names, so the
// analyst reads them; a placeholder-shaped token the redaction never issued
// is stored as the model wrote it.
func TestStoredAssessmentAndAnnotationsHoldRealIdentities(t *testing.T) {
	client := &assessmentVerdictClient{event: mcpclient.Event{
		EventID: "finding", Hostname: "WS-ALICE-01", ObjectType: "process", TimeKind: "UNTIMED", TsPrecision: "none",
		Title: "svch0st.exe", Entity: `C:\Users\alice\AppData\Local\Temp\svch0st.exe`, Score: 80,
		RawObject: `{"owner":"CORP\\alice","command":"C:\\Users\\alice\\AppData\\Local\\Temp\\svch0st.exe -nop"}`,
	}}
	var assessments []EventAssessment
	engine, _ := newContextGapEngine(client, func(_ context.Context, assessment EventAssessment) (AssessmentWriteOutcome, error) {
		assessments = append(assessments, assessment)
		return AssessmentWriteOutcome{Recorded: true, MaterialChange: true}, nil
	})
	model := &pseudonymEchoModel{}
	engine.llmClient = model
	engine.config = &agentconfig.Config{}
	engine.config.Safety.Redaction = allRedaction

	if err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "finding"}); err != nil {
		t.Fatalf("investigateEvent() error = %v", err)
	}
	const wantSummary = `Started as CORP\alice on WS-ALICE-01; USER_99 is not in the evidence`
	if len(assessments) != 1 || assessments[0].Summary != wantSummary {
		t.Errorf("stored assessments = %#v, want the summary %q", assessments, wantSummary)
	}
	if len(client.tagsAdded) != 1 || client.tagsAdded[0] != "finding:alice-session" {
		t.Errorf("stored tags = %q, want finding:alice-session", client.tagsAdded)
	}
	const wantComment = `Started by CORP\alice on WS-ALICE-01 (USER_99 is unrelated)`
	if len(client.commentsAdded) != 1 || !strings.HasSuffix(client.commentsAdded[0], wantComment) {
		t.Errorf("stored comments = %q, want one ending in %q", client.commentsAdded, wantComment)
	}
	if seen, _ := json.Marshal(model.analyzed); strings.Contains(string(seen), "alice") || strings.Contains(string(seen), "WS-ALICE-01") {
		t.Errorf("model saw the real identities: %s", seen)
	}
}

// Rehydration stores real names, so a later request finds them in the
// existing annotations of the events it shows: a user or host the run masked
// once is masked there too, also inside a tag.
func TestRedactionMasksRehydratedNamesInExistingAnnotations(t *testing.T) {
	engine := redactionTestEngine(allRedaction, nil)
	first := llm.EventData{EventID: "first", Hostname: "WS-ALICE-01", Details: map[string]interface{}{"owner": `CORP\alice`}}
	engine.redactLLMRequest(&first, nil)
	owner := detailString(t, first.Details, "owner")
	user := owner[strings.IndexByte(owner, '\\')+1:]
	stored := engine.rehydrate("Started by " + owner + " on " + first.Hostname)

	later := llm.EventData{EventID: "later", Annotations: &llm.ExistingAnnotations{
		Tags: []llm.ExistingTag{{Name: engine.rehydrate(user + "-session"), Category: "agent",
			Provenance: &llm.ExistingAnnotationProvenance{Reason: stored}}},
		Comments: []llm.ExistingComment{{Text: "[AI agent] " + stored, Category: "agent"}},
	}}
	engine.redactLLMRequest(&later, nil)
	payload, _ := json.Marshal(later)
	if strings.Contains(string(payload), "alice") || strings.Contains(string(payload), "WS-ALICE-01") ||
		!strings.Contains(string(payload), `"name":"`+user+`-session"`) {
		t.Fatalf("existing annotations = %s, want the real names masked as %s and the host's pseudonym", payload, user)
	}
}

// THOR names its logs after the scanned host, and those files are evidence on
// the hosts THOR Lens cases come from; the host is masked in the file name and
// everywhere after it.
func TestRedactionFindsTheHostInTHORLogNames(t *testing.T) {
	engine := redactionTestEngine(agentconfig.RedactionConfig{StripHostnames: true}, nil)
	name := engine.redactLLMText(`C:\Users\alice\Downloads\Win-2025-for-th_audit_2026-08-06_0912.jsonl.gz`)
	later := engine.redactLLMText("Win-2025-for-th_thor_2026-08-06_0912.html was found on WIN-2025-FOR-TH")
	if name != `C:\Users\alice\Downloads\HOST_1_audit_2026-08-06_0912.jsonl.gz` ||
		later != "HOST_1_thor_2026-08-06_0912.html was found on HOST_1" {
		t.Fatalf("redacted %q and %q, want the host of the THOR log names masked as HOST_1", name, later)
	}
}
