package engine

import (
	"encoding/json"
	"strings"
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

func TestLargeIntegersReachTheModelExactly(t *testing.T) {
	engine := &Engine{config: &agentconfig.Config{}}
	// Jump-list records in real audit trails carry 64-bit checksums such as
	// 3966081018769412591, above the 2^53 that a float64 holds exactly.
	data := engine.prepareEventData(&mcpclient.Event{
		EventID:       "jump-list",
		RawObject:     `{"checksum":10981441025117287415,"size":133500000000000123,"ratio":0.5,"nested":{"ids":[18446744073709551615]}}`,
		RawReasons:    `[{"count":9007199254740993}]`,
		RawReferences: `[{"target_id":"object-a","offset":9007199254740995}]`,
	})
	payload, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, literal := range []string{
		`"checksum":10981441025117287415`,
		`"size":133500000000000123`,
		`"ratio":0.5`,
		`"ids":[18446744073709551615]`,
		`"count":9007199254740993`,
		`"offset":9007199254740995`,
	} {
		if !strings.Contains(string(payload), literal) {
			t.Fatalf("model payload lost %s: %s", literal, payload)
		}
	}
}

func TestRawEvidenceWithTrailingDataStaysUnparsed(t *testing.T) {
	if object := parseRawObject(`{"a":1} trailing`); object != nil {
		t.Fatalf("parseRawObject() = %#v, want nil for trailing data", object)
	}
	if value := parseRawJSON(`[1] [2]`); value != `[1] [2]` {
		t.Fatalf("parseRawJSON() = %#v, want the raw text for trailing data", value)
	}
	if value := parseRawJSON(" [1]\n"); value == nil || value == " [1]\n" {
		t.Fatalf("parseRawJSON() = %#v, want surrounding whitespace accepted", value)
	}
}
