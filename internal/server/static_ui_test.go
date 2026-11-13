package server

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

// A binary built without the web UI, such as `go build` on a fresh clone,
// embeds only the committed placeholder page. It must say what is missing and
// how to build the UI.
func TestEmbeddedPlaceholderExplainsHowToBuildTheWebUI(t *testing.T) {
	data, err := fs.ReadFile(staticFS, "static/placeholder/index.html")
	if err != nil {
		t.Fatalf("read the placeholder page: %v", err)
	}
	page := string(data)
	for _, want := range []string{"built without its web interface", "make build"} {
		if !strings.Contains(page, want) {
			t.Fatalf("placeholder page does not contain %q:\n%s", want, page)
		}
	}
}

func TestWebUIServesTheBuildWhenPresentAndThePlaceholderOtherwise(t *testing.T) {
	placeholder := &fstest.MapFile{Data: []byte("placeholder page")}
	tests := []struct {
		name      string
		fsys      fstest.MapFS
		wantIndex string
		wantBuilt bool
	}{
		{
			name:      "no UI build",
			fsys:      fstest.MapFS{"static/placeholder/index.html": placeholder},
			wantIndex: "placeholder page",
		},
		{
			name: "UI build without its index",
			fsys: fstest.MapFS{
				"static/placeholder/index.html": placeholder,
				"static/dist/assets/index.js":   {Data: []byte("app()")},
			},
			wantIndex: "placeholder page",
		},
		{
			name: "UI build",
			fsys: fstest.MapFS{
				"static/placeholder/index.html": placeholder,
				"static/dist/index.html":        {Data: []byte("application")},
				"static/dist/assets/index.js":   {Data: []byte("app()")},
			},
			wantIndex: "application",
			wantBuilt: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ui, built, err := webUI(tt.fsys)
			if err != nil {
				t.Fatalf("webUI() error = %v", err)
			}
			if built != tt.wantBuilt {
				t.Fatalf("webUI() built = %v, want %v", built, tt.wantBuilt)
			}
			index, err := fs.ReadFile(ui, "index.html")
			if err != nil {
				t.Fatalf("read index.html: %v", err)
			}
			if string(index) != tt.wantIndex {
				t.Fatalf("index.html = %q, want %q", index, tt.wantIndex)
			}
			_, err = fs.Stat(ui, "assets/index.js")
			if gotAsset := err == nil; gotAsset != tt.wantBuilt {
				t.Fatalf("assets/index.js served = %v, want %v (err=%v)", gotAsset, tt.wantBuilt, err)
			}
		})
	}
}
