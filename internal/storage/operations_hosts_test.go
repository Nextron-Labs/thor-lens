package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

func TestGetAuditEnvironmentHostnamesContextResolvesAndDeduplicatesSources(t *testing.T) {
	engine := operationsHostTestEngine(t, []timeline.Event{
		operationsHostTestEvent("a-computername", "source-a.jsonl", "environment variable", `{"type":"environment variable","variable":"COMPUTERNAME","value":" HOST-A "}`),
		operationsHostTestEvent("a-duplicate", "source-a.jsonl", "Environment Variable", `{"type":"environment variable","variable":"computername","value":"host-a"}`),
		operationsHostTestEvent("a-irrelevant", "source-a.jsonl", "environment variable", `{"type":"environment variable","variable":"PATH","value":"C:\\Windows"}`),
		operationsHostTestEvent("a-malformed", "source-a.jsonl", "environment variable", `{`),
		operationsHostTestEvent("b-hostname", "source-b.jsonl", "environment variable", `{"type":"environment variable","variable":"HOSTNAME","value":"Host-B"}`),
	})

	lease, err := engine.AcquireQueryGeneration(0)
	if err != nil {
		t.Fatal(err)
	}
	hostnames, resolved, err := engine.GetAuditEnvironmentHostnamesContext(context.Background())
	lease.Release()
	if err != nil {
		t.Fatalf("GetAuditEnvironmentHostnamesContext() error = %v", err)
	}
	if !resolved {
		t.Fatal("GetAuditEnvironmentHostnamesContext() resolved = false, want true")
	}
	if len(hostnames) != 2 || hostnames[0] != "host-a" || hostnames[1] != "host-b" {
		t.Fatalf("hostnames = %#v, want [host-a host-b]", hostnames)
	}
}

func TestGetAuditEnvironmentHostnamesContextRejectsAmbiguousOrMissingSource(t *testing.T) {
	tests := []struct {
		name   string
		events []timeline.Event
	}{
		{
			name: "ambiguous source",
			events: []timeline.Event{
				operationsHostTestEvent("a", "source-a.jsonl", "environment variable", `{"variable":"COMPUTERNAME","value":"HOST-A"}`),
				operationsHostTestEvent("b", "source-a.jsonl", "environment variable", `{"variable":"HOSTNAME","value":"HOST-B"}`),
			},
		},
		{
			name: "source without host evidence",
			events: []timeline.Event{
				operationsHostTestEvent("a", "source-a.jsonl", "environment variable", `{"variable":"COMPUTERNAME","value":"HOST-A"}`),
				operationsHostTestEvent("b", "source-b.jsonl", "file", `{"type":"file","path":"/tmp/example"}`),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engine := operationsHostTestEngine(t, test.events)
			lease, err := engine.AcquireQueryGeneration(0)
			if err != nil {
				t.Fatal(err)
			}
			hostnames, resolved, err := engine.GetAuditEnvironmentHostnamesContext(context.Background())
			lease.Release()
			if err != nil {
				t.Fatalf("GetAuditEnvironmentHostnamesContext() error = %v", err)
			}
			if resolved || hostnames != nil {
				t.Fatalf("hostnames = %#v, resolved = %t; want nil, false", hostnames, resolved)
			}
		})
	}
}

func operationsHostTestEngine(t *testing.T, events []timeline.Event) *DuckDBEngine {
	t.Helper()
	caseDir := t.TempDir()
	writer, err := NewParquetWriter(filepath.Join(caseDir, "events"))
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if err := writer.Write(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	engine, err := NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine
}

func operationsHostTestEvent(id, sourceFile, objectType, rawObject string) timeline.Event {
	return timeline.Event{
		EventID: id, ObjectID: id,
		Ts:          time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC),
		TsPrecision: "second", TimeKind: "OBSERVED",
		ObjectType: objectType, Title: id, Entity: id,
		RawObject: rawObject, SourceFile: sourceFile,
	}
}
