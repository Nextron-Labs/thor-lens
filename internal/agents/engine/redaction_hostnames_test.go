package engine

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// The redaction replaces spans of the original text with pseudonyms, so its
// tests check properties rather than exact bytes: rehydrating the redacted
// text gives the original back (up to the case of an identity, whose first
// spelling stands for all of them), redacting twice changes nothing, and no
// observed hostname is left as a word.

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
	engine := &Engine{config: &agentconfig.Config{}, runState: newRunState()}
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

// checkRedactedText checks the properties of one redacted text. On arbitrary
// input, such as a@b@c, a second pass can find more to mask in what the first
// left, which is safe; realistic texts must not change on a second pass,
// because the engine redacts a request twice.
func checkRedactedText(t *testing.T, engine *Engine, hostnames []string, text, got string, idempotent bool) {
	t.Helper()
	cfg := engine.config.Safety.Redaction
	if back := engine.rehydrate(got); foldCase(back) != foldCase(text) {
		t.Fatalf("config %+v, text %q: redacted %q rehydrates to %q", cfg, text, got, back)
	}
	if again := engine.redactLLMText(got); idempotent && again != got {
		t.Fatalf("config %+v, text %q: redacting %q again gives %q", cfg, text, got, again)
	}
	if !cfg.StripHostnames {
		return
	}
	blanked := []byte(got)
	for _, loc := range engine.pseudonyms.placeholders(got) {
		for index := loc[0]; index < loc[1]; index++ {
			blanked[index] = ' '
		}
	}
	outside := string(blanked)
	for _, hostname := range hostnames {
		hostname = strings.TrimSpace(hostname)
		if !searchableName(hostname) || wellKnownAccounts[strings.ToLower(strings.TrimSpace(hostname))] {
			continue
		}
		pattern := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(string([]rune(hostname))))
		for _, loc := range pattern.FindAllStringIndex(outside, -1) {
			if nameBounded(outside, loc[0], loc[1]) {
				t.Fatalf("config %+v, text %q: hostname %q is left in %q", cfg, text, hostname, got)
			}
		}
	}
}

func TestRedactLLMTextRehydratesAndMasksObservedHostnames(t *testing.T) {
	for _, tc := range hostnameRedactionCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, cfg := range redactionConfigs() {
				engine := redactionTestEngine(cfg, tc.hostnames)
				for _, text := range tc.texts {
					checkRedactedText(t, engine, tc.hostnames, text, engine.redactLLMText(text), true)
				}
			}
		})
	}
}

func TestRedactLLMTextWithManyHostnames(t *testing.T) {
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
			checkRedactedText(t, engine, hostnames, text, engine.redactLLMText(text), true)
		}
		// workstation is observed too, so it is masked as a word of the
		// unobserved WORKSTATION-05999; the longer observed FQDN wins over dc01.
		got := engine.redactLLMText(texts[1])
		if !regexp.MustCompile(`^HOST_\d+ -> (HOST_\d+)-05999 -> (HOST_\d+)-0600 -> HOST_\d+:445$`).MatchString(got) {
			t.Fatalf("config %+v: %q, want every observed name masked as a word", cfg, got)
		}
	}
}

// TestRedactLLMTextOnGeneratedInput builds texts from hostname fragments,
// placeholders, path, user and IP pieces so that overlaps between hostnames
// and the other redactions are frequent.
func TestRedactLLMTextOnGeneratedInput(t *testing.T) {
	random := rand.New(rand.NewPCG(11, 2026))
	pieces := []string{
		"a", "b", "c", "d", "e", "h", "o", "s", "t", "x", "A", "B", "D", "H", "S", "0", "1", "5", "9",
		".", "-", "_", " ", "\t", "\n", "\"", "'", "=", "(", ")", "<", "[", "]", ":", "\\", "/", "@", "$",
		"host", "HOST-A", "srv", "dc01", "corp", "CORP", "example.com", "10.0.0.", "192.0.2.8", "1.2.3",
		`C:\`, "c:/users/", `C:\Users\`, `\\`, "/home/", "/Users/", "/tmp/", "alice", "Program Files",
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
		engine := redactionTestEngine(configs[random.IntN(len(configs))], hostnames)
		checkRedactedText(t, engine, hostnames, value, engine.redactLLMText(value), false)
	}
}

// rehydratedJSON decodes a request and rehydrates and case-folds its strings.
func rehydratedJSON(t *testing.T, engine *Engine, request interface{}) interface{} {
	t.Helper()
	payload, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var decoded interface{}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	var walk func(interface{}) interface{}
	walk = func(value interface{}) interface{} {
		switch typed := value.(type) {
		case string:
			return foldCase(engine.rehydrate(typed))
		case []interface{}:
			for index := range typed {
				typed[index] = walk(typed[index])
			}
		case map[string]interface{}:
			for key := range typed {
				typed[key] = walk(typed[key])
			}
		}
		return value
	}
	return walk(decoded)
}

func TestRedactLLMRequestRehydratesToTheOriginal(t *testing.T) {
	hostnameSets := [][]string{
		{"HOST-A", "host-a.corp.example.com", "corp", "10.0.0.5"},
		{"srv-01", "host", "user", "path", "ip", "alice"},
		{"bcd", "ab", "dc01", "\u212a-host"},
	}
	for _, hostnames := range hostnameSets {
		for _, cfg := range redactionConfigs() {
			engine := redactionTestEngine(cfg, hostnames)
			primary, context := redactionTestRequest(hostnames)
			engine.redactLLMRequest(&primary, context)
			redacted, _ := json.Marshal([]interface{}{primary, context})
			wantPrimary, wantContext := redactionTestRequest(hostnames)
			got := rehydratedJSON(t, engine, []interface{}{primary, context})
			want := rehydratedJSON(t, &Engine{}, []interface{}{wantPrimary, wantContext})
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("hostnames %q, config %+v: redacted\n %s\nrehydrates to\n %s\nwant\n %s", hostnames, cfg, redacted, gotJSON, wantJSON)
			}
			again, _ := json.Marshal([]interface{}{primary, context})
			engine.redactLLMRequest(&primary, context)
			if twice, _ := json.Marshal([]interface{}{primary, context}); string(twice) != string(again) {
				t.Fatalf("hostnames %q, config %+v: a second redaction changed\n %s\nto\n %s", hostnames, cfg, again, twice)
			}
		}
	}
}

func FuzzRedactLLMTextRehydrates(f *testing.F) {
	f.Add("seen on abcd at 10.0.0.5", "bcd", "ab", "10.0.0", uint8(15))
	f.Add(`C:\Users\alice\host\x.exe \\srv\share\y CORP\bob bob@corp.example.com`, "host", "alice", "path", uint8(15))
	f.Add("K-HOST \u212a-host", "\u212a-host", "k", "[r", uint8(1))
	f.Fuzz(func(t *testing.T, text, first, second, third string, flags uint8) {
		if len(text) > 4096 || len(first)+len(second)+len(third) > 256 || placeholderPattern.MatchString(text) {
			t.Skip()
		}
		hostnames := []string{first, second, third}
		engine := redactionTestEngine(redactionConfigs()[flags%16], hostnames)
		checkRedactedText(t, engine, hostnames, text, engine.redactLLMText(text), false)
	})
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
