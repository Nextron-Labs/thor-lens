package ingest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// receivedLogOf returns the log of the only scan that frames hold, after a
// receiver took them.
func receivedLogOf(t *testing.T, frames []string) ReceivedLog {
	t.Helper()
	casesDir := t.TempDir()
	receiver, err := Open(Config{CasesDir: casesDir, CaseName: "init", ListenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	sendOverOneConnection(t, receiver, frames)
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	logs, err := ReceivedLogs(casesDir, "init")
	if err != nil || len(logs) != 1 {
		t.Fatalf("ReceivedLogs = %v, %v; want one log", logs, err)
	}
	return logs[0]
}

func TestReadInitEndsWhereTheFirstModuleStarts(t *testing.T) {
	init, err := receivedLogOf(t, []string{
		v3Record("THOR message", "Info", "Startup", "HOST-A", "S-one", "Thor Version: 11.0.0", `{}`),
		v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "System Information", macOSSystemInformation),
		v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "Scan Information", scanInformation),
		v3Record("THOR message", "Info", "Yara", "HOST-A", "S-one", "Successfully compiled 39149 default YARA rules", `{}`),
		moduleRecord("Autoruns", "Starting module"),
		v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "Late", `{}`),
	}).ReadInit()
	if err != nil {
		t.Fatalf("ReadInit: %v", err)
	}
	var system struct {
		Platform map[string]string `json:"platform"`
	}
	var scan struct {
		Elevated      bool     `json:"elevated"`
		ActiveModules []string `json:"active_modules"`
	}
	if json.Unmarshal(init.System, &system) != nil || system.Platform["name"] != "macOS" {
		t.Fatalf("system = %s", init.System)
	}
	if json.Unmarshal(init.Scan, &scan) != nil || !scan.Elevated || len(scan.ActiveModules) != 5 {
		t.Fatalf("scan = %s", init.Scan)
	}
	var messages []string
	for _, message := range init.Messages {
		messages = append(messages, message.Module+": "+message.Message)
	}
	if want := []string{"Startup: Thor Version: 11.0.0", "Yara: Successfully compiled 39149 default YARA rules"}; !slices.Equal(messages, want) {
		t.Fatalf("messages = %q, want %q", messages, want)
	}
	// The record that starts the first module is the last one read.
	if init.Records != 5 || init.MoreMessages {
		t.Fatalf("records/more = %d/%v, want 5/false", init.Records, init.MoreMessages)
	}
}

func TestReadInitOfAJSONLogV2Scan(t *testing.T) {
	init, err := receivedLogOf(t, completeV2Scan("HOST-V2", "S-v2", 0)).ReadInit()
	if err != nil {
		t.Fatalf("ReadInit: %v", err)
	}
	// A v2 record carries no objects; its startup messages are listed.
	if init.System != nil || init.Scan != nil || len(init.Messages) == 0 || init.Messages[0].Message != "Thor Version: 10.7.20" {
		t.Fatalf("init = %+v", init)
	}
}

func TestReadInitBoundsWhatItKeeps(t *testing.T) {
	frames := make([]string, 0, maxInitMessages+20)
	for index := range maxInitMessages + 10 {
		frames = append(frames, v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", fmt.Sprintf("Adding rule set %d", index), `{}`))
	}
	// Fields of more than a few lines are left out; the message stays.
	frames = append(frames, v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "Large", `{"text":"`+strings.Repeat("x", maxInitFieldsBytes)+`"}`))
	init, err := receivedLogOf(t, frames).ReadInit()
	if err != nil {
		t.Fatalf("ReadInit: %v", err)
	}
	if len(init.Messages) != maxInitMessages || !init.MoreMessages || init.Records != len(frames) {
		t.Fatalf("messages/more/records = %d/%v/%d", len(init.Messages), init.MoreMessages, init.Records)
	}

	large, err := receivedLogOf(t, frames[len(frames)-1:]).ReadInit()
	if err != nil {
		t.Fatalf("ReadInit: %v", err)
	}
	if len(large.Messages) != 1 || large.Messages[0].Message != "Large" || large.Messages[0].Fields != nil {
		t.Fatalf("large message = %+v", large.Messages)
	}
}

func TestRedactArguments(t *testing.T) {
	for _, test := range []struct{ arguments, want []string }{
		{[]string{"--path", "/data"}, []string{"--path", "/data"}},
		{[]string{"--portal-api-key", "abc", "--soft"}, []string{"--portal-api-key", redactedArgument, "--soft"}},
		{[]string{"--token=abc", "-p", "/x"}, []string{"--token=" + redactedArgument, "-p", "/x"}},
		// A secret flag that is followed by another flag has no value.
		{[]string{"--license-key", "--soft", "x"}, []string{"--license-key", "--soft", "x"}},
		{[]string{"--management-center-token", "t0k"}, []string{"--management-center-token", redactedArgument}},
		{[]string{"--password"}, []string{"--password"}},
	} {
		if got := redactArguments(test.arguments); !slices.Equal(got, test.want) {
			t.Errorf("redactArguments(%q) = %q, want %q", test.arguments, got, test.want)
		}
	}
}

func TestWithoutSecretsDropsWhatItCannotRead(t *testing.T) {
	cleaned := withoutSecrets(json.RawMessage(`{"user":"root","arguments":"--token abc","license":"4e20"}`))
	if string(cleaned) != `{"user":"root"}` {
		t.Fatalf("cleaned = %s", cleaned)
	}
}
