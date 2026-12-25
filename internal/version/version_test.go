package version

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The release line, such as 0.11, is named only in the file VERSION, which the
// Makefile and the web build read as well. A build that the Makefile did not
// stamp with -ldflags -X, such as this test, reports the release line.
func TestVersionIsTheReleaseLineFromTheVersionFile(t *testing.T) {
	data, err := os.ReadFile("VERSION")
	if err != nil {
		t.Fatalf("read the release line: %v", err)
	}
	releaseLine := strings.TrimSpace(string(data))
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+)?$`).MatchString(releaseLine) {
		t.Errorf("VERSION holds %q, want a version number such as 0.11", releaseLine)
	}
	if Version != releaseLine {
		t.Errorf("Version = %q, want the release line %q", Version, releaseLine)
	}
}
