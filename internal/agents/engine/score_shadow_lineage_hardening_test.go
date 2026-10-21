package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

func TestScoreShadowLineageHardeningFamilyMarkerIsNotProof(t *testing.T) {
	timestamp := time.Date(2026, 8, 3, 18, 54, 21, 0, time.UTC)
	seed := mcpclient.Event{
		EventID: "seed", ObjectType: "process", Timestamp: timestamp,
		TimeKind: "EVENT_TIME", TsPrecision: "second",
		Title:     "AnyDesk process observed",
		RawObject: `{"description":"anydesk remote access"}`,
	}
	candidate := mcpclient.Event{
		EventID: "candidate", ObjectType: "registry value", Timestamp: timestamp.Add(time.Second),
		TimeKind: "MODIFIED", TsPrecision: "second",
		Title:     "AnyDesk setting observed",
		RawObject: `{"description":"anydesk configuration"}`,
	}
	family := scenario.ScoreShadowCandidateFamily{
		ID: "anydesk", MatchTerms: []string{"anydesk"}, SeedTerms: []string{"anydesk"},
	}

	proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, family)
	if proof.Verified || proof.RelationType == scoreShadowRelationToolArtifact {
		t.Fatalf("family marker plus time produced verified tool-artifact proof: %#v", proof)
	}
	if proof.RelationType != scoreShadowRelationTemporal || !proof.TemporalOnly {
		t.Fatalf("family marker plus time proof = %#v, want temporal-only", proof)
	}
}

func TestScoreShadowInferredProofRequiresSameCompositeScan(t *testing.T) {
	timestamp := time.Date(2026, 8, 23, 8, 30, 0, 0, time.UTC)
	tests := []struct {
		name      string
		seed      mcpclient.Event
		candidate mcpclient.Event
	}{
		{
			name:      "same object",
			seed:      mcpclient.Event{ObjectID: "shared-object"},
			candidate: mcpclient.Event{ObjectID: "shared-object"},
		},
		{
			name:      "same entity",
			seed:      mcpclient.Event{ObjectID: "seed-object", Entity: `C:\\Program Files\\TeamViewer\\TeamViewer.exe`},
			candidate: mcpclient.Event{ObjectID: "candidate-object", Entity: `C:\\Program Files\\TeamViewer\\TeamViewer.exe`},
		},
		{
			name:      "shared artifact path",
			seed:      mcpclient.Event{ObjectID: "seed-object", ObjectType: "process", RawObject: `{"command_line":"type C:\\Users\\Public\\tool.conf"}`},
			candidate: mcpclient.Event{ObjectID: "candidate-object", ObjectType: "file", RawObject: `{"path":"C:\\Users\\Public\\tool.conf"}`},
		},
		{
			name:      "structured tool artifact",
			seed:      mcpclient.Event{ObjectID: "seed-object", ObjectType: "process", Timestamp: timestamp, TimeKind: "STARTED", TsPrecision: "second", RawObject: `{"deployment_id":"f47ac10b-58cc-4372-a567-0e02b2c3d479"}`},
			candidate: mcpclient.Event{ObjectID: "candidate-object", ObjectType: "registry value", Timestamp: timestamp.Add(time.Second), TimeKind: "MODIFIED", TsPrecision: "second", RawObject: `{"deployment_id":"f47ac10b-58cc-4372-a567-0e02b2c3d479"}`},
		},
	}

	for _, test := range tests {
		t.Run(test.name+" across hosts", func(t *testing.T) {
			seed := test.seed
			candidate := test.candidate
			seed.EventID, seed.Hostname, seed.ScanID = "seed", "HOST-A", "scan-a"
			candidate.EventID, candidate.Hostname, candidate.ScanID = "candidate", "HOST-B", "scan-b"
			proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "teamviewer"})
			if proof.Verified || isVerifiedScoreShadowRelation(proof.RelationType) {
				t.Fatalf("cross-host characteristic became verified lineage: %#v", proof)
			}
			if !strings.Contains(strings.ToLower(proof.Relationship), "population commonness") {
				t.Fatalf("cross-host weak relationship = %q", proof.Relationship)
			}
		})

		t.Run(test.name+" across scans on one host", func(t *testing.T) {
			seed := test.seed
			candidate := test.candidate
			seed.EventID, seed.Hostname, seed.ScanID = "seed", "HOST-A", "scan-old"
			candidate.EventID, candidate.Hostname, candidate.ScanID = "candidate", "host-a", "scan-new"
			proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "teamviewer"})
			if proof.Verified || isVerifiedScoreShadowRelation(proof.RelationType) {
				t.Fatalf("cross-scan characteristic became verified lineage: %#v", proof)
			}
		})
	}
}

func TestScoreShadowCompositeScopePreservesSameScanLegacyAndExplicitReferences(t *testing.T) {
	t.Run("same composite scan", func(t *testing.T) {
		seed := mcpclient.Event{EventID: "seed", ObjectID: "seed-object", Entity: `C:\\Tools\\specific.exe`, Hostname: "HOST-A", ScanID: "scan-a"}
		candidate := mcpclient.Event{EventID: "candidate", ObjectID: "candidate-object", Entity: seed.Entity, Hostname: "host-a", ScanID: "scan-a"}
		proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "tool"})
		if !proof.Verified || !isVerifiedScoreShadowRelation(proof.RelationType) {
			t.Fatalf("same-scan entity proof = %#v", proof)
		}
	})

	t.Run("legacy event without composite identity", func(t *testing.T) {
		seed := mcpclient.Event{EventID: "seed", ObjectID: "shared-object"}
		candidate := mcpclient.Event{EventID: "candidate", ObjectID: "shared-object", Hostname: "HOST-B", ScanID: "scan-b"}
		proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "legacy"})
		if !proof.Verified || proof.RelationType != scoreShadowRelationSameObject {
			t.Fatalf("legacy same-object proof = %#v", proof)
		}
	})

	t.Run("explicit reverse reference crosses scans", func(t *testing.T) {
		seed := mcpclient.Event{EventID: "seed", ObjectID: "seed-object", Hostname: "HOST-A", ScanID: "scan-a"}
		candidate := mcpclient.Event{
			EventID: "candidate", ObjectID: "candidate-object", Hostname: "HOST-B", ScanID: "scan-b",
			RawReferences: `[{"target_id":"seed-object"}]`,
		}
		proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "explicit"})
		if !proof.Verified || proof.RelationType != scoreShadowRelationDirectReference {
			t.Fatalf("cross-scan explicit-reference proof = %#v", proof)
		}
	})
}

func TestScoreShadowLineageHardeningStructuredToolArtifact(t *testing.T) {
	timestamp := time.Date(2026, 8, 3, 18, 54, 21, 0, time.UTC)

	t.Run("shared path namespace", func(t *testing.T) {
		seed := mcpclient.Event{
			EventID: "seed", ObjectType: "eventlog entry", Timestamp: timestamp,
			TimeKind: "EVENT_TIME", TsPrecision: "second",
			RawObject: `{"entry":{"NewProcessName":"C:\\tools\\anydesk.exe"}}`,
		}
		candidate := mcpclient.Event{
			EventID: "candidate", ObjectType: "file", Timestamp: timestamp.Add(time.Second),
			TimeKind: "MODIFIED", TsPrecision: "second",
			RawObject: `{"path":"C:\\Users\\wpadmin\\AppData\\Roaming\\AnyDesk\\system.conf"}`,
		}

		proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "anydesk"})
		if !proof.Verified || proof.RelationType != scoreShadowRelationToolArtifact {
			t.Fatalf("structured path namespace proof = %#v, want verified tool artifact", proof)
		}
	})

	t.Run("shared rare identifier", func(t *testing.T) {
		const identifier = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
		seed := mcpclient.Event{
			EventID: "seed", ObjectType: "process", Timestamp: timestamp,
			TimeKind: "EVENT_TIME", TsPrecision: "second",
			RawObject: `{"deployment_id":"` + identifier + `"}`,
		}
		candidate := mcpclient.Event{
			EventID: "candidate", ObjectType: "registry value", Timestamp: timestamp.Add(time.Second),
			TimeKind: "MODIFIED", TsPrecision: "second",
			RawObject: `{"deployment_id":"` + identifier + `"}`,
		}

		proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "deployment"})
		if !proof.Verified || proof.RelationType != scoreShadowRelationToolArtifact {
			t.Fatalf("structured identifier proof = %#v, want verified tool artifact", proof)
		}
	})

	t.Run("same evidence type is insufficient", func(t *testing.T) {
		seed := mcpclient.Event{
			EventID: "seed", ObjectType: "file", Timestamp: timestamp,
			TimeKind: "MODIFIED", TsPrecision: "second",
			RawObject: `{"path":"C:\\tools\\anydesk.exe"}`,
		}
		candidate := mcpclient.Event{
			EventID: "candidate", ObjectType: "file", Timestamp: timestamp.Add(time.Second),
			TimeKind: "MODIFIED", TsPrecision: "second",
			RawObject: `{"path":"C:\\Users\\wpadmin\\AppData\\Roaming\\AnyDesk\\system.conf"}`,
		}

		proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "anydesk"})
		if proof.Verified || proof.RelationType == scoreShadowRelationToolArtifact {
			t.Fatalf("same-type structured artifact produced verified tool proof: %#v", proof)
		}
	})

	t.Run("distant evidence is insufficient", func(t *testing.T) {
		seed := mcpclient.Event{
			EventID: "seed", ObjectType: "process", Timestamp: timestamp,
			TimeKind: "EVENT_TIME", TsPrecision: "second",
			RawObject: `{"path":"C:\\tools\\anydesk.exe"}`,
		}
		candidate := mcpclient.Event{
			EventID: "candidate", ObjectType: "file", Timestamp: timestamp.Add(maxScoreShadowToolArtifactDistance + time.Second),
			TimeKind: "MODIFIED", TsPrecision: "second",
			RawObject: `{"path":"C:\\Users\\wpadmin\\AppData\\Roaming\\AnyDesk\\system.conf"}`,
		}

		proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "anydesk"})
		if proof.Verified || proof.RelationType == scoreShadowRelationToolArtifact {
			t.Fatalf("distant structured artifact produced verified tool proof: %#v", proof)
		}
	})
}

func TestScoreShadowLineageHardeningSameSourceLogDistance(t *testing.T) {
	seed := mcpclient.Event{
		EventID: "seed", ObjectType: "log line", LineIndex: 100,
		RawReferences: `[{"target_id":"File:/access.log","relation_name":"origin"}]`,
	}

	t.Run("near line", func(t *testing.T) {
		const nearDistance int64 = 75
		candidate := mcpclient.Event{
			EventID: "near", ObjectType: "log line", LineIndex: 100 + nearDistance,
			RawReferences: seed.RawReferences,
		}
		origin, distance, ok := sameSourceLogProof(&seed, &candidate)
		if !ok || origin != "file:/access.log" || distance != nearDistance {
			t.Fatalf("sameSourceLogProof() = (%q, %d, %v), want bounded near-line proof", origin, distance, ok)
		}
	})

	t.Run("distant line", func(t *testing.T) {
		candidate := mcpclient.Event{
			EventID: "far", ObjectType: "log line", LineIndex: 600 + maxScoreShadowSourceLogLineDistance,
			RawReferences: seed.RawReferences,
		}
		if origin, distance, ok := sameSourceLogProof(&seed, &candidate); ok {
			t.Fatalf("sameSourceLogProof() = (%q, %d, %v), want distant line rejected", origin, distance, ok)
		}
	})
}

func TestScoreShadowLineageHardeningRejectsGenericPaths(t *testing.T) {
	timestamp := time.Date(2026, 8, 3, 18, 54, 21, 0, time.UTC)
	for _, genericPath := range []string{
		`C:\\Windows\\System32\\cmd.exe`,
		`C:\\Windows\\System32\\WindowsPowerShell\\v1.0\\powershell.exe`,
		`C:\\Windows\\System32\\rundll32.exe`,
		`C:\\Windows\\System32\\notepad.exe`,
		`C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe`,
	} {
		t.Run(genericPath, func(t *testing.T) {
			seed := mcpclient.Event{
				EventID: "seed", ObjectType: "process", ObjectID: "process:seed", Timestamp: timestamp,
				TimeKind: "EVENT_TIME", TsPrecision: "second",
				RawObject: `{"path":"` + genericPath + `"}`,
			}
			candidate := mcpclient.Event{
				EventID: "candidate", ObjectType: "file", ObjectID: "file:candidate", Timestamp: timestamp.Add(time.Second),
				TimeKind: "MODIFIED", TsPrecision: "second",
				RawObject: `{"path":"` + genericPath + `"}`,
			}

			proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "system"})
			if proof.Verified {
				t.Fatalf("generic path %q produced verified proof: %#v", genericPath, proof)
			}
		})
	}
}

func TestScoreShadowLineageHardeningRejectsGenericEntities(t *testing.T) {
	// A ubiquitous binary is the shared entity of unrelated rows on one host,
	// however far apart they are, so it must not verify a relationship.
	timestamp := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name            string
		entity          string
		candidateEntity string // defaults to entity
		wantSpecific    bool
	}{
		{name: "windows system binary", entity: `C:\Windows\System32\cmd.exe`},
		{name: "system binary spelled differently", entity: `C:\Windows\System32\cmd.exe`, candidateEntity: `c:/WINDOWS/system32/CMD.EXE`},
		{name: "bare binary name", entity: "powershell.exe"},
		{name: "unix interpreter", entity: "/usr/bin/python3"},
		{name: "unique dropped file", entity: `C:\Users\Public\evilkit\payload-7f3a.exe`, wantSpecific: true},
		{name: "unique unix path", entity: "/mnt/xampp/htdocs/wp-content/plugins/wp2shell_316380ef/test.exe", wantSpecific: true},
		{name: "service account", entity: "svc-wp2shell-backup", wantSpecific: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			seed := mcpclient.Event{
				EventID: "seed", ObjectID: "evtx:1", ObjectType: "eventlog entry", Entity: test.entity, Hostname: "h", ScanID: "s",
				Score: 80, Timestamp: timestamp, TimeKind: "EVENT_TIME", TsPrecision: "second",
				RawObject: `{"entry":{"CommandLine":"cmd /c whoami /all"}}`,
			}
			candidate := mcpclient.Event{
				EventID: "candidate", ObjectID: "evtx:99999", ObjectType: "eventlog entry", Entity: test.entity, Hostname: "h", ScanID: "s",
				Timestamp: timestamp.Add(9 * time.Hour), TimeKind: "EVENT_TIME", TsPrecision: "second",
				RawObject: `{"entry":{"CommandLine":"cmd /c dir C:\\inetpub"}}`,
			}
			if test.candidateEntity != "" {
				candidate.Entity = test.candidateEntity
			}

			if got := entitiesMatchSpecifically(&seed, &candidate); got != test.wantSpecific {
				t.Errorf("entitiesMatchSpecifically() = %v, want %v", got, test.wantSpecific)
			}
			proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "family"})
			if proof.Verified != test.wantSpecific {
				t.Errorf("proof = {type %s, verified %v, strength %d, relationship %q}, want verified = %v",
					proof.RelationType, proof.Verified, proof.Strength, proof.Relationship, test.wantSpecific)
			}
			if !test.wantSpecific && proof.RelationType != scoreShadowRelationFamilyMatch {
				t.Errorf("proof relation type = %q, want %q", proof.RelationType, scoreShadowRelationFamilyMatch)
			}
			if strength := contextLinkStrength(&seed, &candidate); (strength >= 3) != test.wantSpecific {
				t.Errorf("context link strength = %d, want same-entity strength (3) only for a specific entity", strength)
			}
			if described := describeContextRelationship(&seed, &candidate); strings.Contains(described, "same entity") != test.wantSpecific {
				t.Errorf("relationship description = %q, want a same-entity claim only for a specific entity", described)
			}
		})
	}
}

func TestForensicPathPatternDoesNotReadSchemeLettersAsDriveLetter(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{name: "mounted file object id", text: "file:/mnt/x/y", want: []string{"/mnt/x/y"}},
		{name: "registry object id", text: "registry:/hkey_local_machine/software/run", want: []string{"/hkey_local_machine/software/run"}},
		{name: "windows drive path", text: "c:/windows/system32/cmd.exe", want: []string{"c:/windows/system32/cmd.exe"}},
		{name: "drive path inside a command line", text: "dir c:/users/bob/x.exe now", want: []string{"c:/users/bob/x.exe"}},
		{name: "scheme before a drive path", text: "file:c:/windows/temp/evilkit/payload.exe", want: []string{"c:/windows/temp/evilkit/payload.exe"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := forensicPathPattern.FindAllString(test.text, -1); !slices.Equal(got, test.want) {
				t.Fatalf("forensicPathPattern matches in %q = %q, want %q", test.text, got, test.want)
			}
		})
	}
}

func TestScoreShadowLineageHardeningAllowsSpecificArtifactPath(t *testing.T) {
	const artifactPath = `C:\\Users\\wpadmin\\AppData\\Roaming\\AnyDesk\\system.conf`
	seed := mcpclient.Event{
		EventID: "seed", ObjectType: "process", ObjectID: "process:seed",
		RawObject: `{"command_line":"type ` + artifactPath + `"}`,
	}
	candidate := mcpclient.Event{
		EventID: "candidate", ObjectType: "file", ObjectID: "file:candidate",
		RawObject: `{"path":"` + artifactPath + `"}`,
	}

	proof := buildScoreShadowLineageProof(&seed, &seed, &candidate, scenario.ScoreShadowCandidateFamily{ID: "anydesk"})
	if !proof.Verified || proof.RelationType != scoreShadowRelationSharedArtifact {
		t.Fatalf("specific artifact path proof = %#v, want verified shared artifact", proof)
	}
}
