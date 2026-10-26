package timeline

import (
	"fmt"
	"runtime"
	"testing"
)

func TestValidateCaseName(t *testing.T) {
	valid := []string{
		"incident-42",
		"Incident 42",
		"host.audit.jsonl",
	}
	for _, name := range valid {
		t.Run("valid_"+name, func(t *testing.T) {
			if err := ValidateCaseName(name); err != nil {
				t.Fatalf("ValidateCaseName(%q) error = %v", name, err)
			}
		})
	}

	invalid := []string{
		"",
		" ",
		".",
		"..",
		".hidden",
		"../escape",
		"nested/case",
		`nested\case`,
		" leading",
		"trailing ",
		"control\x1fcharacter",
	}
	for _, name := range invalid {
		t.Run(fmt.Sprintf("invalid_%q", name), func(t *testing.T) {
			if err := ValidateCaseName(name); err == nil {
				t.Fatalf("ValidateCaseName(%q) succeeded, want error", name)
			}
		})
	}
}

func TestValidateNewCaseName(t *testing.T) {
	valid := []string{
		"incident-42", "Incident 42", "host.audit.jsonl", "report.v2", "Ärger-日本",
		"console", "CON-2026", "nul-host", "COM10", "LPT", "auxiliary.case",
	}
	for _, name := range valid {
		if err := ValidateNewCaseName(name); err != nil {
			t.Errorf("ValidateNewCaseName(%q) = %v, want nil", name, err)
		}
	}
	invalid := []string{
		"", ".hidden", "nested/case", "trailing ",
		"a:b", "a*b", "a?b", "a<b", "a>b", "a|b", `a"b`,
		"CON", "con", "Con.audit", "NUL .case", "COM0", "COM9", "COM²", "LPT1", "lpt³.log",
		"report.", "report..",
	}
	for _, name := range invalid {
		if err := ValidateNewCaseName(name); err == nil {
			t.Errorf("ValidateNewCaseName(%q) = nil, want an error", name)
		}
	}
	// Existing cases are resolved with the platform-independent rules only.
	existing := []string{"CON", "report."}
	if runtime.GOOS == "windows" {
		// There "a:b" is the file b on drive A:, so no case directory can
		// have that name.
		if err := ValidateCaseName("a:b"); err == nil {
			t.Error(`ValidateCaseName("a:b") = nil, want an error: on Windows the name is a path on drive A:`)
		}
	} else {
		existing = append(existing, "a:b")
	}
	for _, name := range existing {
		if err := ValidateCaseName(name); err != nil {
			t.Errorf("ValidateCaseName(%q) = %v; an existing case with this name must stay available", name, err)
		}
	}
}
