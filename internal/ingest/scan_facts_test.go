package ingest

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

// A "System Information" record as THOR 11 writes it on macOS.
const macOSSystemInformation = `{"object":{"type":"system information","hostname":"HOST-A","platform":{"type":"MacOS platform information","name":"macOS","version":"27.2","kernel_name":"Darwin","arch":"arm64"},"cpu_count":15}}`

// A "Scan Information" record with the modules THOR will run.
const scanInformation = `{"object":{"type":"THOR invocation information","scan_id":"S-one","user":"root","elevated":true,"active_modules":["Autoruns","ProcessCheck","Filescan"," Filescan ",""],"active_features":["Amcache"]}}`

func moduleRecord(module, message string) string {
	return v3Record("THOR message", "Info", module, "HOST-A", "S-one", message, `{}`)
}

func TestReceiverFollowsTheModulesOfAScan(t *testing.T) {
	frames := []string{
		v3Record("THOR message", "Info", "Startup", "HOST-A", "S-one", "Thor Version: 11.0.0-rc.3", `{}`),
		v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "System Information", macOSSystemInformation),
		v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "Scan Information", scanInformation),
		moduleRecord("Autoruns", "Starting module"),
		v3Record("THOR assessment", "Notice", "Autoruns", "HOST-A", "S-one", "finding", `{}`),
		moduleRecord("Autoruns", "Finished module"),
		moduleRecord("ProcessCheck", "Starting module"),
		// A feature that sends records is no module that starts or ends.
		v3Record("THOR message", "Info", "ProcessConnections", "HOST-A", "S-one", "Established connection", `{}`),
	}
	scan := receiverAfterFrames(t, frames).Snapshot().Scans[0]
	if want := []string{"Autoruns", "ProcessCheck", "Filescan"}; !slices.Equal(scan.ActiveModules, want) {
		t.Fatalf("active modules = %v, want %v", scan.ActiveModules, want)
	}
	if !slices.Equal(scan.RunningModules, []string{"ProcessCheck"}) || !slices.Equal(scan.FinishedModules, []string{"Autoruns"}) {
		t.Fatalf("running/finished = %v/%v, want [ProcessCheck]/[Autoruns]", scan.RunningModules, scan.FinishedModules)
	}
	if scan.LastModule != "ProcessConnections" {
		t.Fatalf("last module = %q, want ProcessConnections", scan.LastModule)
	}
	if scan.THORVersion != "11.0.0-rc.3" || scan.OSFamily != "macos" || scan.OSName != "macOS 27.2" {
		t.Fatalf("version/family/name = %q/%q/%q, want 11.0.0-rc.3/macos/macOS 27.2",
			scan.THORVersion, scan.OSFamily, scan.OSName)
	}
}

func TestReceiverKeepsTheModulesOfAScanAcrossARestart(t *testing.T) {
	casesDir := t.TempDir()
	config := Config{CasesDir: casesDir, CaseName: "restart", ListenAddress: "127.0.0.1:0"}
	receiver, err := Open(config)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	sendOverOneConnection(t, receiver, []string{
		v3Record("THOR message", "Info", "Startup", "HOST-A", "S-one", "Thor Version: 11.0.0", `{}`),
		v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "System Information", macOSSystemInformation),
		v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "Scan Information", scanInformation),
		moduleRecord("Autoruns", "Starting module"),
	})
	if err := receiver.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := Open(config)
	if err != nil {
		t.Fatalf("Open again: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	sendOverOneConnection(t, reopened, []string{
		moduleRecord("Autoruns", "Finished module"),
		moduleRecord("ProcessCheck", "Starting module"),
		moduleRecord("ProcessCheck", "Finished module"),
		moduleRecord("Filescan", "Starting module"),
	})
	scan := reopened.Snapshot().Scans[0]
	if !slices.Equal(scan.ActiveModules, []string{"Autoruns", "ProcessCheck", "Filescan"}) ||
		!slices.Equal(scan.FinishedModules, []string{"Autoruns", "ProcessCheck"}) ||
		!slices.Equal(scan.RunningModules, []string{"Filescan"}) {
		t.Fatalf("active/finished/running after a restart = %v/%v/%v", scan.ActiveModules, scan.FinishedModules, scan.RunningModules)
	}
	if scan.OSFamily != "macos" || scan.THORVersion != "11.0.0" {
		t.Fatalf("family/version after a restart = %q/%q", scan.OSFamily, scan.THORVersion)
	}
}

func TestReceiverCountsAModuleThatStartsAgainAsRunning(t *testing.T) {
	scan := receiverAfterFrames(t, []string{
		moduleRecord("Filescan", "Starting module"),
		moduleRecord("Filescan", "Starting module"),
		moduleRecord("Filescan", "Finished module"),
		moduleRecord("Filescan", "Finished module"),
		moduleRecord("Filescan", "Starting module"),
		// A module that only ends was never seen to start.
		moduleRecord("Hosts", "Finished module"),
	}).Snapshot().Scans[0]
	if !slices.Equal(scan.RunningModules, []string{"Filescan"}) || !slices.Equal(scan.FinishedModules, []string{"Hosts"}) {
		t.Fatalf("running/finished = %v/%v, want [Filescan]/[Hosts]", scan.RunningModules, scan.FinishedModules)
	}
}

func TestReceiverBoundsTheModulesOfAScan(t *testing.T) {
	names := make([]string, 0, maxScanModules+10)
	frames := make([]string, 0, 2*(maxScanModules+10)+1)
	for index := range maxScanModules + 10 {
		names = append(names, fmt.Sprintf("Module%d", index))
	}
	active, err := json.Marshal(map[string]any{"object": map[string]any{"active_modules": names}})
	if err != nil {
		t.Fatal(err)
	}
	frames = append(frames, v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "Scan Information", string(active)))
	for _, name := range names {
		frames = append(frames, moduleRecord(name, "Starting module"))
	}
	running := receiverAfterFrames(t, frames).Snapshot().Scans[0]
	if len(running.ActiveModules) != maxScanModules || len(running.RunningModules) != maxScanModules {
		t.Fatalf("active/running = %d/%d, want the limit %d", len(running.ActiveModules), len(running.RunningModules), maxScanModules)
	}
	for _, name := range names {
		frames = append(frames, moduleRecord(name, "Finished module"))
	}
	finished := receiverAfterFrames(t, frames).Snapshot().Scans[0]
	if len(finished.FinishedModules) != maxScanModules || len(finished.RunningModules) != 0 {
		t.Fatalf("finished/running = %d/%d, want %d/0", len(finished.FinishedModules), len(finished.RunningModules), maxScanModules)
	}
}

func TestActiveModulesOfARecord(t *testing.T) {
	record := func(module, message, fields string) recordEnvelope {
		_, envelope, err := parseRecord([]byte(v3Record("THOR message", "Info", module, "HOST-A", "S-one", message, fields)))
		if err != nil {
			t.Fatalf("parseRecord: %v", err)
		}
		return envelope
	}
	for _, test := range []struct {
		name, module, message, fields string
		ok                            bool
	}{
		{"another module", "Filescan", "Scan Information", scanInformation, false},
		{"another message", "Init", "System Information", scanInformation, false},
		{"no list", "Init", "Scan Information", `{"object":{"scan_id":"S-one"}}`, false},
		{"a list of another shape", "Init", "Scan Information", `{"object":{"active_modules":"Filescan"}}`, false},
		{"an empty list", "Init", "Scan Information", `{"object":{"active_modules":[" "]}}`, false},
	} {
		if active, ok := record(test.module, test.message, test.fields).activeModules(); ok != test.ok {
			t.Errorf("%s: activeModules = %v, %v", test.name, active, ok)
		}
	}
}

func TestSystemPlatformOfARecord(t *testing.T) {
	platform := func(fields string) recordEnvelope {
		_, envelope, err := parseRecord([]byte(v3Record("THOR message", "Info", "Init", "HOST-A", "S-one", "System Information", fields)))
		if err != nil {
			t.Fatalf("parseRecord: %v", err)
		}
		return envelope
	}
	for _, test := range []struct {
		name, fields, family, osName string
		ok                           bool
	}{
		{"Windows by type", `{"object":{"platform":{"type":"Windows platform information","name":"Windows Server 2025"}}}`, "windows", "Windows Server 2025", true},
		{"Linux by kernel", `{"object":{"platform":{"name":"Ubuntu","version":"24.04","kernel_name":"Linux"}}}`, "linux", "Ubuntu 24.04", true},
		{"version already in the name", `{"object":{"platform":{"type":"Linux platform information","name":"Debian 12","version":"12"}}}`, "linux", "Debian 12", true},
		{"unknown family", `{"object":{"platform":{"name":"Solaris"}}}`, "", "Solaris", true},
		{"no platform", `{"object":{"hostname":"HOST-A"}}`, "", "", false},
		{"fields of another shape", `{"object":"text"}`, "", "", false},
	} {
		family, name, ok := platform(test.fields).systemPlatform()
		if family != test.family || name != test.osName || ok != test.ok {
			t.Errorf("%s: systemPlatform = %q, %q, %v; want %q, %q, %v", test.name, family, name, ok, test.family, test.osName, test.ok)
		}
	}
	// Only the record of the Init module that is named "System Information".
	_, other, err := parseRecord([]byte(v3Record("THOR message", "Info", "Filescan", "HOST-A", "S-one", "System Information", macOSSystemInformation)))
	if err != nil {
		t.Fatalf("parseRecord: %v", err)
	}
	if _, _, ok := other.systemPlatform(); ok {
		t.Error("a record of another module named a platform")
	}
}

func TestJSONLogV2ScanNamesItsTHORVersion(t *testing.T) {
	scan := receiverAfterFrames(t, completeV2Scan("HOST-V2", "S-v2", 0)).Snapshot().Scans[0]
	if scan.THORVersion != "10.7.20" {
		t.Fatalf("THOR version = %q, want 10.7.20", scan.THORVersion)
	}
	// A v2 record names no list of modules; its modules still start and end.
	if len(scan.ActiveModules) != 0 {
		t.Fatalf("active modules = %v, want none", scan.ActiveModules)
	}
}
