package engine

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"regexp"
	"sort"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// The legacy* functions are a frozen copy of the original hostname redaction:
// one full redactString pass per observed hostname, longest first, each pass
// followed by the user, path and IP replacements, and a final pass without a
// hostname. The parity tests require the production redaction to return
// exactly the same bytes, so any change in what reaches the model shows up
// here, including placeholders that a short hostname rewrites and IP-shaped
// hostnames that an earlier pass already replaced.

func legacyRedactionHostnames(hostnames []string, cfg agentconfig.RedactionConfig) []string {
	if !cfg.StripHostnames {
		return []string{""}
	}
	seen := make(map[string]struct{})
	for _, hostname := range hostnames {
		if hostname := strings.ToLower(strings.TrimSpace(hostname)); hostname != "" {
			seen[hostname] = struct{}{}
		}
	}
	result := make([]string, 0, len(seen)+1)
	for hostname := range seen {
		result = append(result, hostname)
	}
	sort.Slice(result, func(i, j int) bool {
		if len(result[i]) != len(result[j]) {
			return len(result[i]) > len(result[j])
		}
		return result[i] < result[j]
	})
	return append(result, "")
}

func legacyRedactLLMRequest(hostnames []string, cfg agentconfig.RedactionConfig, primary *llm.EventData, context []llm.EventData) {
	if cfg == (agentconfig.RedactionConfig{}) {
		return
	}
	for _, hostname := range legacyRedactionHostnames(hostnames, cfg) {
		legacyRedactEventDataForHost(primary, hostname, cfg)
		for index := range context {
			legacyRedactEventDataForHost(&context[index], hostname, cfg)
		}
	}
}

func legacyRedactLLMText(hostnames []string, cfg agentconfig.RedactionConfig, value string) string {
	if cfg == (agentconfig.RedactionConfig{}) {
		return value
	}
	for _, hostname := range legacyRedactionHostnames(hostnames, cfg) {
		value = legacyRedactString(value, hostname, cfg)
	}
	return value
}

func legacyRedactEventDataForHost(data *llm.EventData, hostname string, cfg agentconfig.RedactionConfig) {
	if cfg.StripHostnames {
		data.Hostname = "[REDACTED_HOSTNAME]"
	}
	data.Title = legacyRedactString(data.Title, hostname, cfg)
	data.Entity = legacyRedactString(data.Entity, hostname, cfg)
	if cfg.StripPaths && looksLikePath(data.Entity) {
		data.Entity = "[REDACTED_PATH]"
	}
	data.Details, _ = legacyRedactEvidenceValue(data.Details, "", hostname, cfg).(map[string]interface{})
	data.Reasons = legacyRedactEvidenceValue(data.Reasons, "", hostname, cfg)
	data.References = legacyRedactEvidenceValue(data.References, "", hostname, cfg)
	if data.Investigation != nil {
		data.Investigation.Mission = legacyRedactString(data.Investigation.Mission, hostname, cfg)
		data.Investigation.Relationship = legacyRedactString(data.Investigation.Relationship, hostname, cfg)
		for index := range data.Investigation.Goals {
			goal := &data.Investigation.Goals[index]
			goal.Description = legacyRedactString(goal.Description, hostname, cfg)
			goal.SuccessCriteria = legacyRedactString(goal.SuccessCriteria, hostname, cfg)
		}
		for index, gap := range data.Investigation.EvidenceGaps {
			data.Investigation.EvidenceGaps[index] = legacyRedactString(gap, hostname, cfg)
		}
	}
	if data.Annotations != nil {
		for index := range data.Annotations.Tags {
			data.Annotations.Tags[index].Name = legacyRedactString(data.Annotations.Tags[index].Name, hostname, cfg)
			legacyRedactExistingProvenance(data.Annotations.Tags[index].Provenance, hostname, cfg)
		}
		for index := range data.Annotations.Comments {
			data.Annotations.Comments[index].Text = legacyRedactString(data.Annotations.Comments[index].Text, hostname, cfg)
			legacyRedactExistingProvenance(data.Annotations.Comments[index].Provenance, hostname, cfg)
		}
		if data.Annotations.CaseDisposition != nil {
			data.Annotations.CaseDisposition.Note = legacyRedactString(data.Annotations.CaseDisposition.Note, hostname, cfg)
		}
	}
}

func legacyRedactExistingProvenance(provenance *llm.ExistingAnnotationProvenance, hostname string, cfg agentconfig.RedactionConfig) {
	if provenance == nil {
		return
	}
	provenance.Relationship = legacyRedactString(provenance.Relationship, hostname, cfg)
	provenance.Reason = legacyRedactString(provenance.Reason, hostname, cfg)
}

func legacyRedactEvidenceValue(value interface{}, key, hostname string, cfg agentconfig.RedactionConfig) interface{} {
	normalizedKey := strings.ToLower(key)
	if cfg.StripHostnames && (strings.Contains(normalizedKey, "hostname") || normalizedKey == "host" || normalizedKey == "computername") {
		return "[REDACTED_HOSTNAME]"
	}
	if cfg.StripUsernames && (strings.Contains(normalizedKey, "username") || normalizedKey == "user") {
		return "[REDACTED_USER]"
	}
	if cfg.StripPaths && (strings.Contains(normalizedKey, "path") || strings.Contains(normalizedKey, "directory")) {
		return "[REDACTED_PATH]"
	}
	switch typed := value.(type) {
	case string:
		return legacyRedactString(typed, hostname, cfg)
	case []interface{}:
		result := make([]interface{}, len(typed))
		for i := range typed {
			result[i] = legacyRedactEvidenceValue(typed[i], key, hostname, cfg)
		}
		return result
	case map[string]interface{}:
		result := make(map[string]interface{}, len(typed))
		for nestedKey, nestedValue := range typed {
			result[nestedKey] = legacyRedactEvidenceValue(nestedValue, nestedKey, hostname, cfg)
		}
		return result
	default:
		return value
	}
}

func legacyRedactString(value, hostname string, cfg agentconfig.RedactionConfig) string {
	if cfg.StripHostnames && hostname != "" {
		pattern := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(hostname))
		value = pattern.ReplaceAllString(value, "[REDACTED_HOSTNAME]")
	}
	if cfg.StripUsernames {
		value = windowsUserPattern.ReplaceAllString(value, `${1}[REDACTED_USER]`)
		value = unixUserPattern.ReplaceAllString(value, `${1}[REDACTED_USER]`)
	}
	if cfg.StripPaths {
		value = windowsPathPattern.ReplaceAllString(value, "[REDACTED_PATH]")
		value = unixPathPattern.ReplaceAllString(value, `${1}[REDACTED_PATH]`)
	}
	if cfg.StripIPs {
		value = ipv4Pattern.ReplaceAllString(value, "[REDACTED_IP]")
	}
	return value
}

// redactionConfigs returns all sixteen combinations of the redaction switches.
func redactionConfigs() []agentconfig.RedactionConfig {
	configs := make([]agentconfig.RedactionConfig, 0, 16)
	for mask := 0; mask < 16; mask++ {
		configs = append(configs, agentconfig.RedactionConfig{
			StripHostnames: mask&1 != 0,
			StripUsernames: mask&2 != 0,
			StripPaths:     mask&4 != 0,
			StripIPs:       mask&8 != 0,
		})
	}
	return configs
}

func redactionTestEngine(cfg agentconfig.RedactionConfig, hostnames []string) *Engine {
	engine := &Engine{config: &agentconfig.Config{}, eventCache: make(map[string]mcpclient.Event, len(hostnames))}
	engine.config.Safety.Redaction = cfg
	for index, hostname := range hostnames {
		id := fmt.Sprintf("event-%d", index)
		engine.eventCache[id] = mcpclient.Event{EventID: id, Hostname: hostname}
	}
	return engine
}

var hostnameRedactionCases = []struct {
	name      string
	hostnames []string
	texts     []string
}{
	{
		name:      "no observed hostname",
		hostnames: nil,
		texts:     []string{"HOST-A at 192.0.2.8 opened C:\\Users\\alice\\a.exe and /home/alice/b"},
	},
	{
		name:      "case differences and names inside longer names",
		hostnames: []string{"WORKSTATION-01", " workstation-01.corp.example.com ", "Corp", "EXAMPLE", "workstation-01"},
		texts: []string{
			"workstation-01.CORP.example.com talked to WORKSTATION-01 and corp-dc.Example.org",
			"Workstation-01x workstation-011 xworkstation-01",
			"no hostname here",
			"",
		},
	},
	{
		name:      "overlapping names",
		hostnames: []string{"bcd", "ab", "abc", "cd", "dab"},
		texts:     []string{"seen on abcd", "ABCDAB", "dabcd cdab abab", "a b c d"},
	},
	{
		name:      "regular expression metacharacters",
		hostnames: []string{"host.(1)+", "a.b", "srv$|^x", `back\slash`, "q?*", "{2}", "x-[y]"},
		texts: []string{
			"host.(1)+ HOST.(1)+ hostx(1)+ host.(1)",
			"a.b axb AxB A.B",
			`srv$|^x srv back\slash back/slash q?* qq {2} x-[y] x-y`,
		},
	},
	{
		name:      "hostnames inside redaction placeholders",
		hostnames: []string{"srv-01", "host", "name", "redacted", "user", "path", "ip", "_", "[", "]", "d_h", "e]", "[r"},
		texts: []string{
			"srv-01 opened C:\\Users\\alice\\x.exe from 192.0.2.8 on host",
			"[REDACTED_HOSTNAME] [REDACTED_USER] [REDACTED_PATH] [REDACTED_IP]",
			"user_name=alice path=/tmp/x ip 10.0.0.1",
		},
	},
	{
		name:      "IP-shaped hostnames",
		hostnames: []string{"web-frontend", "10.0.0.5", "10.0.0", "192.0.2.8"},
		texts: []string{
			"peer 10.0.0.5 via web-frontend",
			"10.0.0.55 10.0.0.5.7 x10.0.0.5 192.0.2.8:443",
		},
	},
	{
		name:      "hostnames inside user names and paths",
		hostnames: []string{"alice", "users", "home", "c:", "tmp", "dc01"},
		texts: []string{
			`C:\Users\alice\AppData\dc01\x.exe`,
			"c:/users/alice/secret.exe and /home/alice/dc01 (/tmp/dc01) ='/Users/bob'",
			"\"C:\\tmp\\a\" 'D:/x' alice@dc01",
		},
	},
	{
		name:      "Unicode case folding",
		hostnames: []string{"\u212a-host", "\u017frv", "\u0130stanbul", "stra\u00dfe", "\u01c5ab", "\u00e9t\u00e9"},
		texts: []string{
			"k-host K-HOST \u212a-HOST srv SRV \u017fRV",
			// Each of these contains only a non-ASCII spelling of a hostname.
			"seen on \u212a-HOST",
			"seen on \u017fRV",
			"seen on STRA\u1e9eE",
			"seen on \u01c4AB",
			"seen on \u00c9T\u00c9",
			"istanbul \u0130STANBUL i\u0307stanbul STRASSE stra\u00dfe STRA\u1e9eE",
			"\u01c4ab \u01c6AB \u00c9T\u00c9 \u00e9t\u00e9",
			"invalid \xff utf-8 \xfe",
		},
	},
}

func TestRedactLLMTextMatchesPerHostnameReplacement(t *testing.T) {
	for _, tc := range hostnameRedactionCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, cfg := range redactionConfigs() {
				engine := redactionTestEngine(cfg, tc.hostnames)
				for _, text := range tc.texts {
					want := legacyRedactLLMText(tc.hostnames, cfg, text)
					if got := engine.redactLLMText(text); got != want {
						t.Fatalf("config %+v, text %q:\n got  %q\n want %q", cfg, text, got, want)
					}
				}
			}
		})
	}
}

func TestRedactLLMTextMatchesPerHostnameReplacementWithManyHostnames(t *testing.T) {
	hostnames := make([]string, 0, 600)
	for index := 0; index < 600; index++ {
		hostnames = append(hostnames, fmt.Sprintf("WORKSTATION-%04d", index))
	}
	hostnames = append(hostnames, "workstation", "0001", "dc01.corp.example.com", "dc01")
	texts := []string{
		`C:\Users\bob\AppData\Local\Temp\file1.exe run on WORKSTATION-0001`,
		"workstation-0599 -> WORKSTATION-05999 -> workstation-0600 -> dc01.CORP.example.com:445",
		"nothing to replace",
	}
	for _, cfg := range []agentconfig.RedactionConfig{
		{StripHostnames: true},
		{StripHostnames: true, StripUsernames: true, StripPaths: true, StripIPs: true},
	} {
		engine := redactionTestEngine(cfg, hostnames)
		for _, text := range texts {
			want := legacyRedactLLMText(hostnames, cfg, text)
			if got := engine.redactLLMText(text); got != want {
				t.Fatalf("config %+v, text %q:\n got  %q\n want %q", cfg, text, got, want)
			}
		}
	}
}

// TestRedactLLMTextMatchesPerHostnameReplacementOnGeneratedInput builds texts
// from hostname fragments, placeholders, path, user and IP pieces so that
// overlaps between hostnames and the other redactions are frequent.
func TestRedactLLMTextMatchesPerHostnameReplacementOnGeneratedInput(t *testing.T) {
	random := rand.New(rand.NewPCG(11, 2026))
	pieces := []string{
		"a", "b", "c", "d", "e", "h", "o", "s", "t", "x", "A", "B", "D", "H", "S", "0", "1", "5", "9",
		".", "-", "_", " ", "\t", "\n", "\"", "'", "=", "(", ")", "<", "[", "]", ":", "\\", "/",
		"host", "HOST-A", "srv", "dc01", "corp", "example.com", "10.0.0.", "192.0.2.8", "1.2.3",
		`C:\`, "c:/users/", `C:\Users\`, "/home/", "/Users/", "/tmp/", "alice",
		"[REDACTED_HOSTNAME]", "[REDACTED_USER]", "[REDACTED_PATH]", "[REDACTED_IP]", "REDACTED", "_IP]",
		"\u212a", "\u017f", "\u00df", "\xff",
	}
	text := func(maxPieces int) string {
		var builder strings.Builder
		for count := random.IntN(maxPieces + 1); count > 0; count-- {
			builder.WriteString(pieces[random.IntN(len(pieces))])
		}
		return builder.String()
	}
	configs := redactionConfigs()
	for iteration := 0; iteration < 3000; iteration++ {
		value := text(24)
		hostnames := make([]string, 0, 8)
		for count := random.IntN(8); count > 0; count-- {
			if runes := []rune(value); len(runes) > 0 && random.IntN(2) == 0 {
				// A substring of the text makes a match certain and lets
				// hostnames overlap each other.
				start := random.IntN(len(runes))
				end := start + 1 + random.IntN(min(6, len(runes)-start))
				hostnames = append(hostnames, string(runes[start:end]))
			} else {
				hostnames = append(hostnames, text(3))
			}
		}
		cfg := configs[random.IntN(len(configs))]
		want := legacyRedactLLMText(hostnames, cfg, value)
		if got := redactionTestEngine(cfg, hostnames).redactLLMText(value); got != want {
			t.Fatalf("iteration %d, config %+v, hostnames %q, text %q:\n got  %q\n want %q", iteration, cfg, hostnames, value, got, want)
		}
	}
}

func redactionTestEventData(id, hostname string) llm.EventData {
	return llm.EventData{
		EventID:  id,
		Title:    hostname + " contacted 10.0.0.5 as alice",
		Entity:   `C:\Users\alice\` + hostname + `\payload.exe`,
		Hostname: hostname,
		Details: map[string]interface{}{
			"hostname":     hostname,
			"ComputerName": hostname,
			"user":         "alice",
			"image_path":   `C:\Windows\` + hostname + `.exe`,
			"command":      "ping " + strings.ToUpper(hostname) + " from /home/alice/tools on HOST",
			"count":        float64(3),
			"flag":         true,
			"nothing":      nil,
			"nested": map[string]interface{}{
				"peers":    []interface{}{hostname, "10.0.0.5", "[REDACTED_HOSTNAME]", float64(1)},
				"Username": []interface{}{"alice"},
				"note":     "dir " + hostname + `\share`,
			},
			"typed": []string{hostname, "left unchanged"},
		},
		Reasons:    []interface{}{map[string]interface{}{"rule": "seen on " + hostname, "host": "x"}},
		References: "ref " + hostname,
		Annotations: &llm.ExistingAnnotations{
			Tags: []llm.ExistingTag{{Name: "tag-" + hostname, Provenance: &llm.ExistingAnnotationProvenance{
				Relationship: "shared path /home/alice/" + hostname, Reason: hostname + " seed",
			}}},
			Comments:        []llm.ExistingComment{{Text: "comment on " + hostname + " by alice", Provenance: nil}},
			CaseDisposition: &llm.HumanCaseDisposition{Note: "note " + hostname + " 10.0.0.5"},
		},
		Investigation: &llm.InvestigationContext{
			Mission:      "Review " + hostname + " at 192.0.2.8",
			Relationship: "shared specific artifact path c:/users/alice/" + hostname + ".exe",
			Goals:        []llm.GoalData{{Description: "goal " + hostname, SuccessCriteria: "criteria " + hostname}},
			EvidenceGaps: []string{"query on " + hostname + " failed"},
		},
	}
}

func redactionTestRequest(hostnames []string) (llm.EventData, []llm.EventData) {
	primary := redactionTestEventData("primary", hostnames[0])
	context := make([]llm.EventData, 0, len(hostnames))
	for index, hostname := range hostnames {
		context = append(context, redactionTestEventData(fmt.Sprintf("context-%d", index), hostname))
	}
	// A share path has no drive letter, so only the entity check replaces it.
	share := redactionTestEventData("share", hostnames[0])
	share.Entity = `\\fileserver\share\` + hostnames[0] + `\tool.exe`
	context = append(context, share, llm.EventData{EventID: "empty"})
	return primary, context
}

func TestRedactLLMRequestMatchesPerHostnameReplacement(t *testing.T) {
	hostnameSets := [][]string{
		{"HOST-A", "host-a.corp.example.com", "corp", "10.0.0.5"},
		{"srv-01", "host", "user", "path", "ip", "alice"},
		{"bcd", "ab", "dc01", "\u212a-host"},
	}
	for _, hostnames := range hostnameSets {
		for _, cfg := range redactionConfigs() {
			primary, context := redactionTestRequest(hostnames)
			redactionTestEngine(cfg, hostnames).redactLLMRequest(&primary, context)
			got, err := json.Marshal([]interface{}{primary, context})
			if err != nil {
				t.Fatal(err)
			}
			wantPrimary, wantContext := redactionTestRequest(hostnames)
			legacyRedactLLMRequest(hostnames, cfg, &wantPrimary, wantContext)
			want, err := json.Marshal([]interface{}{wantPrimary, wantContext})
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Fatalf("hostnames %q, config %+v:\n got  %s\n want %s", hostnames, cfg, got, want)
			}
		}
	}
}

func TestRedactEventDataMatchesSingleHostnameReplacement(t *testing.T) {
	for _, hostname := range []string{"HOST-A", "Host-A.Corp", "host", "10.0.0.5", "a.b", ""} {
		for _, cfg := range redactionConfigs() {
			got := redactionTestEventData("event", hostname)
			redactEventData(&got, cfg)
			want := redactionTestEventData("event", hostname)
			legacyRedactEventDataForHost(&want, want.Hostname, cfg)
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("hostname %q, config %+v:\n got  %s\n want %s", hostname, cfg, gotJSON, wantJSON)
			}
		}
	}
}

func FuzzRedactLLMTextMatchesPerHostnameReplacement(f *testing.F) {
	f.Add("seen on abcd at 10.0.0.5", "bcd", "ab", "10.0.0", uint8(15))
	f.Add(`C:\Users\alice\host\x.exe [REDACTED_PATH]`, "host", "alice", "path", uint8(7))
	f.Add("K-HOST \u212a-host", "\u212a-host", "k", "[r", uint8(1))
	f.Fuzz(func(t *testing.T, text, first, second, third string, flags uint8) {
		if len(text) > 4096 || len(first)+len(second)+len(third) > 256 {
			t.Skip()
		}
		cfg := redactionConfigs()[flags%16]
		hostnames := []string{first, second, third}
		want := legacyRedactLLMText(hostnames, cfg, text)
		if got := redactionTestEngine(cfg, hostnames).redactLLMText(text); got != want {
			t.Fatalf("config %+v, hostnames %q, text %q:\n got  %q\n want %q", cfg, hostnames, text, got, want)
		}
	})
}

// BenchmarkRedactLLMRequest redacts one model request (a primary event and ten
// context events of 30 detail strings each) while the run has seen the given
// number of hostnames. Numbered names share a long prefix; distinct names do
// not.
func BenchmarkRedactLLMRequest(b *testing.B) {
	for _, count := range []int{1, 50, 500} {
		b.Run(fmt.Sprintf("hostnames=%d", count), func(b *testing.B) {
			hostnames := make([]string, 0, count)
			for index := 0; index < count; index++ {
				hostnames = append(hostnames, fmt.Sprintf("WORKSTATION-%04d", index))
			}
			benchmarkRedactLLMRequest(b, hostnames)
		})
	}
	b.Run("hostnames=500/distinct", func(b *testing.B) {
		const characters = "abcdefghijklmnopqrstuvwxyz0123456789-"
		random := rand.New(rand.NewPCG(5, 500))
		hostnames := make([]string, 0, 500)
		for len(hostnames) < 500 {
			name := []byte{characters[random.IntN(26)]}
			for length := 5 + random.IntN(10); length > 0; length-- {
				name = append(name, characters[random.IntN(len(characters))])
			}
			hostnames = append(hostnames, string(name))
		}
		benchmarkRedactLLMRequest(b, hostnames)
	})
}

func benchmarkRedactLLMRequest(b *testing.B, hostnames []string) {
	engine := redactionTestEngine(agentconfig.RedactionConfig{StripHostnames: true}, hostnames)
	hostname := strings.ToUpper(hostnames[0])
	event := func(id string) llm.EventData {
		details := make(map[string]interface{}, 30)
		for index := 0; index < 30; index++ {
			details[fmt.Sprintf("field%d", index)] = fmt.Sprintf(`C:\Users\bob\AppData\Local\Temp\file%d.exe run on %s`, index, hostname)
		}
		return llm.EventData{EventID: id, Title: "title", Entity: "entity", Hostname: hostname, Details: details}
	}
	for b.Loop() {
		primary := event("primary")
		context := make([]llm.EventData, 10)
		for index := range context {
			context[index] = event(fmt.Sprintf("context-%d", index))
		}
		engine.redactLLMRequest(&primary, context)
	}
}
