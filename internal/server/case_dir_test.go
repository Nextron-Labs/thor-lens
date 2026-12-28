package server

import (
	"path/filepath"
	"testing"
)

func TestCaseDirForNameStaysBelowTheCasesDirectory(t *testing.T) {
	host := &caseHost{casesDir: t.TempDir()}
	for _, name := range []string{"incident-1", "a..b", "q a", "case[1]", "k=v"} {
		dir, err := host.caseDirForName(name)
		if err != nil || dir != filepath.Join(host.casesDir, name) {
			t.Errorf("caseDirForName(%q) = %q, %v", name, dir, err)
		}
	}
	for _, name := range []string{"", ".", "..", "../x", "x/..", "x/../../y", `..\x`, `x\y`, "/etc", ".hidden", "a\x00b"} {
		if dir, err := host.caseDirForName(name); err == nil {
			t.Errorf("caseDirForName(%q) = %q, want an error", name, dir)
		}
	}
}
