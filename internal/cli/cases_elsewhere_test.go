package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/server"
)

func TestServeBannerNamesTheCasesOfThePreviousVersion(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "thorlens_1", "cases", "incident")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "meta.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := server.ResolveRuntimePaths(server.Config{Port: 8080, DataDir: filepath.Join(root, "thorlens_2")})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	printServeBanner(&stdout, &stderr, cfg, nil, startEnvironment{})
	for _, want := range []string{"Cases of another THOR Lens folder", "1 case ", "serve --data-dir ", filepath.Join(root, "thorlens_1")} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("start output lacks %q:\n%s", want, stdout.String())
		}
	}
}
