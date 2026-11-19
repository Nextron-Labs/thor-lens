package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/NextronSystems/thor-lens/"

// layerOf names the layer of each package below internal/, by its directory
// or the first directory of it that is listed.
var layerOf = map[string]string{
	"internal/timeline":     "core",
	"internal/types":        "core",
	"internal/storage":      "core",
	"internal/ingest":       "core",
	"internal/importer":     "core",
	"internal/mcp":          "core",
	"internal/config":       "core",
	"internal/filelock":     "core",
	"internal/fileretry":    "core",
	"internal/logging":      "core",
	"internal/version":      "core",
	"internal/agents":       "agents",
	"internal/server":       "server",
	"internal/cli":          "cli",
	"internal/architecture": "tooling",
	// The built-in scenarios, embedded for the server to write out.
	"scenarios": "scenarios",
}

// mayImport lists the layers a layer's packages may import.
var mayImport = map[string][]string{
	"core":      {"core"},
	"agents":    {"core", "agents"},
	"server":    {"core", "agents", "server", "scenarios"},
	"cli":       {"core", "agents", "server", "cli"},
	"tooling":   {},
	"scenarios": {},
}

// layer returns the layer of the package in directory, a slash-separated
// path from the repository root, and false when none is assigned.
func layer(directory string) (string, bool) {
	for path := directory; path != "." && path != ""; path = filepath.ToSlash(filepath.Dir(path)) {
		if name, ok := layerOf[path]; ok {
			return name, true
		}
	}
	return "", false
}

// packageImports returns, for every directory below root that holds Go files
// other than tests, the THOR Lens packages those files import. It reads the
// files of every platform, so a rule cannot be broken behind a build tag.
func packageImports(t *testing.T, repository, root string) map[string][]string {
	t.Helper()
	imports := map[string][]string{}
	files := token.NewFileSet()
	err := filepath.WalkDir(filepath.Join(repository, root), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); name == "testdata" || name == "static" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(files, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(repository, filepath.Dir(path))
		if err != nil {
			return err
		}
		directory := filepath.ToSlash(relative)
		if _, seen := imports[directory]; !seen {
			imports[directory] = nil
		}
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if local, ok := strings.CutPrefix(imported, modulePath); ok && !slices.Contains(imports[directory], local) {
				imports[directory] = append(imports[directory], local)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("read the Go files below %s: %v", root, err)
	}
	return imports
}

// The importer, the receiver, storage and MCP are what both operating
// profiles, the web interface and the AI workers are built on. Once one of
// them imports the server, it can no longer be used without it.
func TestPackagesImportOnlyTheLayersBelowThem(t *testing.T) {
	repository, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repository, "go.mod")); err != nil {
		t.Fatalf("the repository root is not two directories up: %v", err)
	}

	imports := packageImports(t, repository, "internal")
	for directory, list := range packageImports(t, repository, "scenarios") {
		imports[directory] = list
	}
	checked := 0
	for _, directory := range slices.Sorted(mapKeys(imports)) {
		from, ok := layer(directory)
		if !ok {
			t.Errorf("%s has no layer: add it to layerOf in this test (see doc.go for the layers)", directory)
			continue
		}
		for _, imported := range imports[directory] {
			to, ok := layer(imported)
			if !ok {
				t.Errorf("%s imports %s, which has no layer", directory, imported)
				continue
			}
			checked++
			if !slices.Contains(mayImport[from], to) {
				t.Errorf("%s (%s) imports %s (%s): a %s package may import only %s",
					directory, from, imported, to, from, strings.Join(mayImport[from], ", "))
			}
		}
	}
	// A walk that finds nothing must not pass for a moved repository.
	if _, core := imports["internal/importer"]; !core || checked < 30 {
		t.Fatalf("checked %d imports of %d packages, which is not the THOR Lens source tree", checked, len(imports))
	}
}

func mapKeys(packages map[string][]string) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for key := range packages {
			if !yield(key) {
				return
			}
		}
	}
}

// The rule itself: a core package that imports the server is reported.
func TestLayerRulesRefuseAnUpwardImport(t *testing.T) {
	for _, test := range []struct {
		from, to string
		allowed  bool
	}{
		{"internal/importer", "internal/storage", true},
		{"internal/mcp", "internal/mcp/protocol", true},
		{"internal/importer", "internal/server", false},
		{"internal/mcp", "internal/agents/mcpclient", false},
		{"internal/ingest", "internal/cli", false},
		{"internal/storage", "scenarios", false},
		{"internal/agents/engine", "internal/timeline", true},
		{"internal/agents/cli", "internal/server", false},
		{"internal/server", "internal/agents/runtime", true},
		{"internal/server", "internal/cli", false},
		{"internal/cli", "internal/server", true},
	} {
		from, _ := layer(test.from)
		to, _ := layer(test.to)
		if allowed := slices.Contains(mayImport[from], to); allowed != test.allowed {
			t.Errorf("%s -> %s allowed = %v, want %v", test.from, test.to, allowed, test.allowed)
		}
	}
	if _, ok := layer("internal/newpackage"); ok {
		t.Error("a package that is not listed has a layer")
	}
}
