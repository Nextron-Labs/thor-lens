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
		const colon = `case name must not contain any of < > : " | ? * (Windows does not allow them in folder names)`
		if err := ValidateCaseName("a:b"); err == nil || err.Error() != colon {
			t.Errorf(`ValidateCaseName("a:b") = %v, want the error for a colon: on Windows the name is a path on drive A:`, err)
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

// DuckDB reads the case's evidence through a file pattern in which [ and ]
// enclose a set of characters (like ? and *, which Windows refuses anyway), so
// a new case name must not contain them. Braces mean nothing to DuckDB.
func TestValidateNewCaseNameRefusesFilePatternBrackets(t *testing.T) {
	for _, name := range []string{"demo[1]", "a[b", "a]b", "[x]"} {
		err := ValidateNewCaseName(name)
		if err == nil || err.Error() != "case name must not contain [ or ] (they would make it a file pattern)" {
			t.Errorf("ValidateNewCaseName(%q) = %v, want the error for [ and ]", name, err)
		}
		if err := ValidateCaseName(name); err != nil {
			t.Errorf("ValidateCaseName(%q) = %v; an existing case with this name must stay available", name, err)
		}
	}
	if err := ValidateNewCaseName("x{a,b}"); err != nil {
		t.Errorf(`ValidateNewCaseName("x{a,b}") = %v, want nil`, err)
	}
}

// DuckDB reads a folder named key=value in a case path as a column, so a case
// named score=5 would show every score as 5: a new case name must not contain
// =. An existing case with one stays listed, and opening it reports the folder.
func TestValidateNewCaseNameRefusesEquals(t *testing.T) {
	for _, name := range []string{"score=5", "client=acme", "a=b=c", "=x", "x="} {
		err := ValidateNewCaseName(name)
		if err == nil || err.Error() != "case name must not contain = (the query engine would read the folder as a column)" {
			t.Errorf("ValidateNewCaseName(%q) = %v, want the error for =", name, err)
		}
		if err := ValidateCaseName(name); err != nil {
			t.Errorf("ValidateCaseName(%q) = %v; an existing case with this name must stay available", name, err)
		}
	}
}
