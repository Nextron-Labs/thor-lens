package importer

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// TestReadObjectTypeMatchesTheHeaderDecode compares readObjectType with
// decoding the object into timeline.ObjectHeader, which the importer did
// before, on objects whose members have type keys in other spellings and
// cases, repeated, with values of every JSON kind, and keys that end in
// "type", in random order and spacing.
func TestReadObjectTypeMatchesTheHeaderDecode(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	keys := []func() string{
		func() string { return "type" },
		func() string { return "Type" },
		func() string { return spellJSON(random, "type", true) },
		func() string { return "handle_type" },
		func() string { return "logon_type" },
		func() string { return "types" },
		func() string { return "path" },
	}
	values := []string{
		`"file"`, `"process"`, `"fi\u006ce"`, `""`, `"\"type\": 5"`, `null`, `5`, `-1`, `true`, `false`,
		`[]`, `["file"]`, `{}`, `{"type":5}`, `{"type":"file"}`,
	}
	space := func() string { return []string{"", " ", "\n\t", "\r\n  "}[random.Intn(4)] }
	fastPaths := 0
	for range 20000 {
		var members []string
		for range random.Intn(5) {
			key := keys[random.Intn(len(keys))]()
			members = append(members, space()+`"`+key+`"`+space()+":"+space()+values[random.Intn(len(values))]+space())
		}
		text := "{" + strings.Join(members, ",") + "}"
		if random.Intn(20) == 0 {
			text = []string{`[{"type":"file"}]`, `"file"`, `5`, `null`, `true`}[random.Intn(5)]
		}

		var header timeline.ObjectHeader
		wantErr := json.Unmarshal([]byte(text), &header)
		object := types.NewObject(json.RawMessage(text))
		got, gotErr := readObjectType(object)
		if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || (wantErr == nil && got != header.Type) {
			t.Fatalf("readObjectType(%s) = %q, %v; the header decode reads %q, %v", text, got, gotErr, header.Type, wantErr)
		}
		if _, ok := decodedObjectType(types.NewObject(json.RawMessage(text))); ok {
			fastPaths++
		}
	}
	if fastPaths < 5000 {
		t.Fatalf("the decoded fields told the type of %d of 20000 objects", fastPaths)
	}
}

func TestDecodedObjectTypeReadsTypicalObjects(t *testing.T) {
	for _, text := range []string{
		benchmarkFileObject(1, `C:\Windows\System32\drivers\1\lib1.dll`),
		`{"type":"process handle","name":"\\REGISTRY\\MACHINE","handle":364,"handle_type":"Key"}`,
		`{"type":"LSA session","logon_type":2,"session_type":"Interactive"}`,
		`{"type":"eventlog entry","entry":{"EventID":"4688","Provider_Name":"Security","type":"x"}}`,
		`{"type":"log line","line_index":1,"line":"\"type\": 5"}`,
	} {
		if _, ok := decodedObjectType(types.NewObject(json.RawMessage(text))); !ok {
			t.Errorf("decodedObjectType(%s) cannot tell the type", text)
		}
	}
}
