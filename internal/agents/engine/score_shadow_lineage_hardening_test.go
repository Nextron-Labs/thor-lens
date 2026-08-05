package engine

import (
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
