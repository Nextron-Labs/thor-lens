package storage

import (
	"errors"
	"strings"
	"testing"
)

// Each rule trims blanks first and then counts bytes, so a value with
// two-byte characters reaches the limit at half as many characters.
func TestNormalizeFunctionsTrimAndLimitBytes(t *testing.T) {
	rules := []struct {
		name      string
		normalize func(string) (string, error)
		maxBytes  int
		required  bool
	}{
		{"tag", NormalizeTag, 64, true},
		{"comment", NormalizeComment, 10_000, true},
		{"bookmark label", NormalizeBookmarkLabel, 256, false},
		{"selection name", NormalizeSelectionName, 128, true},
		{"exclusion pattern", NormalizeExclusionPattern, 1000, true},
	}
	for _, rule := range rules {
		t.Run(rule.name, func(t *testing.T) {
			longest := strings.Repeat("a", rule.maxBytes)
			for _, test := range []struct {
				name, input, want string
				refusedBytes      int // -1: accepted
			}{
				{"surrounding blanks", " \t value \n", "value", -1},
				{"at the limit with blanks", "  " + longest + "  ", longest, -1},
				{"one byte over", longest + "b", "", rule.maxBytes + 1},
				{"two-byte characters at the limit", strings.Repeat("é", rule.maxBytes/2), strings.Repeat("é", rule.maxBytes/2), -1},
				{"two-byte characters over the limit", strings.Repeat("é", rule.maxBytes/2+1), "", rule.maxBytes + 2},
			} {
				got, err := rule.normalize(test.input)
				if test.refusedBytes < 0 {
					if err != nil || got != test.want {
						t.Errorf("%s: got %q, %v; want %q", test.name, got, err, test.want)
					}
					continue
				}
				var limit *InputLimitError
				if !errors.As(err, &limit) || got != "" || limit.Input != rule.name || limit.Bytes != test.refusedBytes || limit.MaxBytes != rule.maxBytes {
					t.Errorf("%s: got %q, %#v; want an InputLimitError for %d of %d bytes", test.name, got, err, test.refusedBytes, rule.maxBytes)
				}
			}

			got, err := rule.normalize("   ")
			if rule.required {
				var limit *InputLimitError
				if !errors.As(err, &limit) || limit.Bytes != 0 || err.Error() != rule.name+" is required" {
					t.Errorf("blank: got %q, %v; want %q", got, err, rule.name+" is required")
				}
			} else if err != nil || got != "" {
				t.Errorf("blank: got %q, %v; want an empty value", got, err)
			}
		})
	}
}
