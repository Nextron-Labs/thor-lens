package version

import (
	_ "embed"
	"strings"
)

// releaseLine is the release line, such as 0.11. The file VERSION is the only
// place that names it: the Makefile and the web build read it as well.
//
//go:embed VERSION
var releaseLine string

// Version is the version of this build. The Makefile sets it to the release
// line and the commit, such as 0.11-4f3d2e6, with
// -ldflags "-X github.com/NextronSystems/thor-lens/internal/version.Version=...".
// A build without it, such as go build or go test, reports the release line.
var Version string

func init() {
	if Version == "" {
		Version = strings.TrimSpace(releaseLine)
	}
}
