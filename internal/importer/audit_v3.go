package importer

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

const (
	auditMessageType = "THOR audit message"
	auditRecordType  = "THOR audit record"
)

type auditMessage struct {
	Type    string `json:"type"`
	Time    string `json:"time"`
	Level   string `json:"level"`
	Module  string `json:"module"`
	Message string `json:"message"`
	Fields  struct {
		Object json.RawMessage `json:"object"`
	} `json:"fields"`
}

type auditInitObject struct {
	Type     string `json:"type"`
	Hostname string `json:"hostname"`
	ScanID   string `json:"scan_id"`
}

// Identity is established by structured Init records within one source file.
// It is copied into work items before parallel parsing so worker completion
// order cannot change attribution. Earlier startup rows remain unattributed.
type auditSourceIdentity struct {
	Hostname string
	ScanID   string
}

func (identity *auditSourceIdentity) Observe(line string) {
	// Only audit messages change the identity. The reading loop calls this
	// for every line of an audit trail, which is mostly records, so a line
	// that cannot hold the message type is not decoded.
	if !mayHoldJSONString(line, auditMessageType) {
		return
	}
	var message auditMessage
	if json.Unmarshal([]byte(line), &message) == nil {
		identity.observeMessage(message)
	}
}

func (identity *auditSourceIdentity) observeMessage(message auditMessage) {
	if message.Type != auditMessageType {
		return
	}
	if message.Module == "Startup" && strings.HasPrefix(message.Message, "Thor Version:") {
		*identity = auditSourceIdentity{}
	}
	if message.Module != "Init" {
		return
	}
	var object auditInitObject
	if json.Unmarshal(message.Fields.Object, &object) != nil {
		return
	}
	switch object.Type {
	case "system information":
		*identity = auditSourceIdentity{Hostname: strings.TrimSpace(object.Hostname)}
	case "THOR invocation information":
		identity.ScanID = strings.TrimSpace(object.ScanID)
	}
}

func isAuditEnvelopeType(value string) bool {
	return value == auditMessageType || value == auditRecordType
}

func processAuditMessageLine(caseName, line string) ([]timeline.Event, *lineDiagnostic, error) {
	var message auditMessage
	if err := json.Unmarshal([]byte(line), &message); err != nil {
		return nil, nil, err
	}
	objectID := generateObjectID(line)
	base := timeline.Event{
		ObjectID: objectID, ObjectType: "message", Title: message.Message,
		Entity: message.Message, RawObject: line, RawRecord: line,
		Level: message.Level, Module: message.Module, RecordKind: "message",
		Ts: timeline.UntimedTimestamp(), TsPrecision: timeline.UntimedTsPrecision,
		TimeKind: timeline.UntimedTimeKind, TimeBasis: timeline.TimeBasisNone,
	}
	var diagnostic *lineDiagnostic
	if message.Time != "" {
		if observed, err := parseTimestamp(message.Time); err == nil {
			if !isStandardV3SentinelTimestamp(observed) {
				base.ObservedAt = &observed
				diagnostic = observedAtOutsideStorageDiagnostic("time", message.Time, observed)
			}
		} else {
			diagnostic = &lineDiagnostic{
				kind:    diagnosticInvalidTimestamp,
				message: fmt.Sprintf("invalid observation timestamp %q; record preserved without observed_at", message.Time),
			}
		}
	}
	// The object remains queryable in raw_object, while raw_record preserves
	// every envelope field (including disabled modules and other Init details).
	var object auditInitObject
	if message.Module == "Init" && json.Unmarshal(message.Fields.Object, &object) == nil && object.Type != "" {
		base.ObjectType = object.Type
		base.RawObject = string(message.Fields.Object)
		switch object.Type {
		case "system information":
			base.Hostname = strings.TrimSpace(object.Hostname)
			base.Entity = base.Hostname
		case "THOR invocation information":
			base.ScanID = strings.TrimSpace(object.ScanID)
			base.Entity = base.ScanID
		}
	}
	if base.Title == "" {
		base.Title = base.ObjectType
	}
	base.EventID = timeline.GenerateEventID(caseName, objectID, base.ObjectType, base.TimeKind, base.Ts)
	return []timeline.Event{base}, diagnostic, nil
}

// auditV3SchemaTimestamps reads an explicit v3 audit object with the schema
// mapping of a standard v3 subject. It runs only when the envelope holds no
// usable timestamp (typically just OBSERVED), so compiler headers, certificate
// validity and other payload dates never position the record, just as they
// do not in the standard log. Legacy records keep the generic object search.
func auditV3SchemaTimestamps(objectType string, record timeline.AuditRecord, object *types.Object, handler types.TypeHandler) []timeline.TimestampCandidate {
	extracted, _ := extractStandardV3Timestamps(objectType, object, record.References, handler)
	candidates := make([]timeline.TimestampCandidate, 0, len(extracted))
	for _, candidate := range extracted {
		candidates = append(candidates, candidate.TimestampCandidate)
	}
	return candidates
}

// Reuse schema-defined timestamp meanings where known, without changing
// legacy audit event identities or guessing a basis for unknown time kinds.
func auditTimestampBasis(record timeline.AuditRecord, objectType, timeKind string) string {
	if record.Type != auditRecordType {
		return ""
	}
	if timeKind == timeline.UntimedTimeKind {
		return timeline.TimeBasisNone
	}
	for _, spec := range standardV3TimestampSpecs[objectType] {
		if spec.TimeKind == timeKind {
			return spec.TimeBasis
		}
	}
	if timeKind == timeline.ExtractedLogTimeKind ||
		(objectType == "eventlog entry" && (timeKind == "EVENT_TIME" || timeKind == "EVENT_TIME_NATIVE")) {
		return timeline.TimeBasisOccurrence
	}
	return ""
}
