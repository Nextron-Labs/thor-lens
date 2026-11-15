package importer

import (
	"bufio"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/types"
)

// standardLogSeeds returns the seed lines of the parse fuzz targets: a few
// records of the THOR JSON log v3 test scans, reviewed and kept in the
// repository (the scans themselves are local and ignored).
func standardLogSeeds(tb testing.TB) []string {
	tb.Helper()
	file, err := os.Open(filepath.Join("..", "..", "testdata", "standard-log-seeds.jsonl"))
	if err != nil {
		tb.Fatal(err)
	}
	defer file.Close()
	var lines []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil || len(lines) == 0 {
		tb.Fatalf("seed lines: %v (%d lines)", err, len(lines))
	}
	return lines
}

// FuzzParseLine runs the normaliser on one line as the file importer and the
// live projection of received records do: parse, timestamp normalisation,
// event IDs, scan evidence and the batch counters. Every line, whatever it
// holds, must become at least one event and must not panic. go test runs only
// the seeds; the nightly Platforms workflow fuzzes it.
func FuzzParseLine(f *testing.F) {
	for _, line := range standardLogSeeds(f) {
		f.Add(false, line)
		f.Add(true, line)
	}
	location, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		f.Fatal(err)
	}
	registry := types.NewRegistryWithLogLocation(location)
	f.Fuzz(func(t *testing.T, auditTrail bool, text string) {
		format := FormatThorLog
		if auditTrail {
			format = FormatAuditTrail
		}
		work := lineWork{
			lineNum: 7, line: text, sourceFile: "fuzz.jsonl",
			sourceIdentity: "fuzz.jsonl", sourceProvenance: "fuzz.jsonl",
		}
		parsed := parseLiveLine("fuzz-case", liveLine{work: work, format: format, source: "fuzz.jsonl"}, registry)
		if len(parsed.events) == 0 {
			t.Fatalf("line %q produced no event", text)
		}
		if parsed.fallback && parsed.diagnostic == nil {
			t.Fatalf("line %q is an unparsed record without a diagnostic", text)
		}
		for _, event := range parsed.events {
			if event.EventID == "" {
				t.Fatalf("line %q produced an event without an ID", text)
			}
		}
		delta := newLiveDelta()
		accumulateLiveParsedLine(&delta, make(map[string]struct{}), parsed)

		evidence := &fileScanEvidenceTracker{}
		evidence.Record(0, 0, evidence.Envelope(format, text))
		if parsed.diagnostic != nil {
			evidence.RecordDiagnostic(parsed.diagnostic.kind)
		}
		evidence.Build(&Result{}, time.Unix(0, 0).UTC())
	})
}
