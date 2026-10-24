package importer

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestASCIILetterFoldsHoldsEveryNonASCIIFoldOfAnASCIILetter(t *testing.T) {
	found := map[byte]rune{}
	for r := rune(utf8.RuneSelf); r <= unicode.MaxRune; r++ {
		for fold := unicode.SimpleFold(r); fold != r; fold = unicode.SimpleFold(fold) {
			if fold < utf8.RuneSelf {
				found[byte(unicode.ToLower(fold))] = r
			}
		}
	}
	if fmt.Sprint(found) != fmt.Sprint(asciiLetterFolds) {
		t.Fatalf("non-ASCII folds of ASCII letters = %q, asciiLetterFolds = %q", found, asciiLetterFolds)
	}
}

// spellJSON writes each character of name as itself, upper-cased (when fold),
// as a \u escape with upper- or lower-case digits, or (when fold) as the
// non-ASCII letter that folds to it, raw or escaped.
func spellJSON(random *rand.Rand, name string, fold bool) string {
	var spelled strings.Builder
	for i := 0; i < len(name); i++ {
		r := rune(name[i])
		choices := 3
		if fold {
			if random.Intn(2) == 0 {
				r = unicode.ToUpper(r)
			}
			if _, ok := asciiLetterFolds[name[i]]; ok {
				choices = 5
			}
		}
		switch random.Intn(choices) {
		case 0:
			spelled.WriteRune(r)
		case 1:
			fmt.Fprintf(&spelled, `\u%04x`, r)
		case 2:
			fmt.Fprintf(&spelled, `\u%04X`, r)
		case 3:
			spelled.WriteRune(asciiLetterFolds[name[i]])
		case 4:
			fmt.Fprintf(&spelled, `\u%04x`, asciiLetterFolds[name[i]])
		}
	}
	return spelled.String()
}

func TestMayHoldJSONKeyForEveryKeyEncodingJSONMatches(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	for range 5000 {
		key := spellJSON(random, "log_version", true)
		line := `{"type":"THOR assessment","` + key + `":"v3.0.0","message":"x"}`
		var record struct {
			LogVersion string `json:"log_version"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil || record.LogVersion != "v3.0.0" {
			t.Fatalf("encoding/json does not match key %q: %v", key, err)
		}
		if !mayHoldJSONKey(line, "log_version") {
			t.Fatalf("mayHoldJSONKey(%s) = false", line)
		}
	}
}

func TestMayHoldJSONStringForEveryStringEncodingJSONReads(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	for range 5000 {
		value := spellJSON(random, auditMessageType, false)
		line := `{"type":"` + value + `","module":"Init"}`
		var message auditMessage
		if err := json.Unmarshal([]byte(line), &message); err != nil || message.Type != auditMessageType {
			t.Fatalf("encoding/json reads %q as %q: %v", value, message.Type, err)
		}
		if !mayHoldJSONString(line, auditMessageType) {
			t.Fatalf("mayHoldJSONString(%s) = false", line)
		}
	}
}

func TestMayHoldJSONTextRejectsLinesWithoutTheText(t *testing.T) {
	for _, test := range []struct {
		line   string
		key    bool
		holds  bool
		reason string
	}{
		{auditTrailLine, true, false, "a legacy record has no log_version key"},
		{`{"id":"x","object":{"path":"C:\\log\\version"},"note":"\u003e\u00a9"}`, true, false, "escapes of other characters"},
		{`{"type":"THOR audit record","log_version":"v3.0.0"}`, true, true, "the key itself"},
		{`{"type":"THOR audit record","LOG_VERSION":"v3.0.0"}`, true, true, "the key in upper case"},
		{`{"type":"THOR audit record","log_version":"v3.0.0"}`, false, false, "a record is not a message"},
		{`{"type":"THOR audit record","object":{"ascii":"ELF\u003e"}}`, false, false, "an escape of another character"},
		{`{"type":"THOR audit messag\u0065"}`, false, true, "an escaped character of the message type"},
		{`{"type":"THOR audit message"}`, false, true, "the message type itself"},
	} {
		var got bool
		if test.key {
			got = mayHoldJSONKey(test.line, "log_version")
		} else {
			got = mayHoldJSONString(test.line, auditMessageType)
		}
		if got != test.holds {
			t.Errorf("%s: got %t for %s", test.reason, got, test.line)
		}
	}
}
