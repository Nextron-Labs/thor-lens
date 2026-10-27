package evaluation

import (
	"fmt"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// ObserveRun reads append-only annotation provenance and resolves each
// annotated timeline event back to its stable source object ID.
func ObserveRun(caseDir, runID string) ([]Observation, error) {
	if runID == "" {
		return nil, fmt.Errorf("run ID is required")
	}
	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		return nil, fmt.Errorf("open annotations: %w", err)
	}
	defer annotations.Close()

	// One read returns at most 10,000 records; a run can have more.
	var records []storage.AnnotationProvenanceRecord
	filter := storage.AnnotationProvenanceFilter{
		RunID:       runID,
		CurrentOnly: true,
		Limit:       10000,
	}
	for {
		page, err := annotations.GetAnnotationProvenance(filter)
		if err != nil {
			return nil, fmt.Errorf("read annotation provenance: %w", err)
		}
		if len(page) == 0 {
			break
		}
		records = append(records, page...)
		filter.AfterID = page[len(page)-1].ID
	}
	if len(records) == 0 {
		return []Observation{}, nil
	}

	eventIDs := make([]string, 0, len(records))
	seenEventIDs := make(map[string]struct{}, len(records))
	for _, record := range records {
		if _, seen := seenEventIDs[record.EventID]; seen {
			continue
		}
		seenEventIDs[record.EventID] = struct{}{}
		eventIDs = append(eventIDs, record.EventID)
		if seedEventID := record.Provenance.SeedEventID; seedEventID != "" {
			if _, seen := seenEventIDs[seedEventID]; !seen {
				seenEventIDs[seedEventID] = struct{}{}
				eventIDs = append(eventIDs, seedEventID)
			}
		}
	}

	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		return nil, fmt.Errorf("open case timeline: %w", err)
	}
	defer query.Close()
	result, err := query.GetEvents(storage.EventsFilter{
		EventIDs:       eventIDs,
		IncludeUntimed: true,
		Limit:          len(eventIDs),
	})
	if err != nil {
		return nil, fmt.Errorf("resolve annotated events: %w", err)
	}
	eventObjects := make(map[string]string, len(result.Events))
	for _, event := range result.Events {
		eventObjects[event.EventID] = event.ObjectID
	}

	byObject := make(map[string]Observation)
	for _, record := range records {
		objectID := eventObjects[record.EventID]
		if objectID == "" {
			continue
		}
		observation := byObject[objectID]
		observation.ObjectID = objectID
		observation.RootSeed = observation.RootSeed || (record.EventID != "" && record.EventID == record.Provenance.SeedEventID)
		switch record.AnnotationType {
		case "tag":
			observation.Tags = append(observation.Tags, record.Value)
		case "comment":
			observation.Comments = append(observation.Comments, record.Value)
			observation.Links = append(observation.Links, LinkEvidence{
				SeedObjectID: eventObjects[record.Provenance.SeedEventID],
				Relationship: record.Provenance.Relationship,
				Reason:       record.Provenance.Reason,
				Comment:      record.Value,
			})
		}
		byObject[objectID] = observation
	}

	observations := make([]Observation, 0, len(byObject))
	for _, observation := range byObject {
		observations = append(observations, observation)
	}
	return observations, nil
}

func EvaluateRun(caseDir, runID, groundTruthPath string) (Report, error) {
	truth, err := LoadGroundTruth(groundTruthPath)
	if err != nil {
		return Report{}, err
	}
	observations, err := ObserveRun(caseDir, runID)
	if err != nil {
		return Report{}, err
	}
	return Evaluate(truth, observations)
}
