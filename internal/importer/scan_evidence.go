package importer

import (
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const (
	fileScanHealthHealthy          = "healthy"
	fileScanHealthDegraded         = "degraded"
	fileScanCoverageUnknown        = "unknown"
	fileScanCoverageConsistent     = "count_consistent"
	fileScanCoverageMismatch       = "count_mismatch"
	fileScanCompletenessReported   = "reported_complete"
	fileScanCompletenessIncomplete = "partial_unknown"
)

// fileScanEvidenceTracker derives conservative scan-population metadata from
// finite THOR v3 inputs. A closed file is not automatically a
// completed scan: eligibility still requires an exact finish marker and
// consistent structured Report counters.
type fileScanEvidenceTracker struct {
	records []fileScanEvidenceRecord
	// localTimeDiagnostics counts ambiguous_local_time diagnostics. They say
	// how a wall-clock time was read, not that evidence is missing or damaged,
	// so they do not lower scan health.
	localTimeDiagnostics int64
}

type fileScanEvidenceRecord struct {
	fileOrder int
	line      int64
	envelope  fileScanEnvelope
}

type fileScanEnvelope struct {
	LogVersion string          `json:"log_version"`
	Type       string          `json:"type"`
	Message    string          `json:"message"`
	Meta       fileScanMeta    `json:"meta"`
	Fields     json.RawMessage `json:"fields"`
	Time       string          `json:"time"`
	Level      string          `json:"level"`
	Module     string          `json:"module"`
}

type fileScanMeta struct {
	Time     string `json:"time"`
	Level    string `json:"level"`
	Module   string `json:"module"`
	ScanID   string `json:"scan_id"`
	Hostname string `json:"hostname"`
}

type accumulatedFileScan struct {
	meta          timeline.IngestionScanMeta
	footerStarted bool
	auditTrail    bool
}

// Envelope decodes the envelope of raw, a line of the given format, if t
// keeps it as evidence: a THOR v3 record. It returns nil for any other line
// and when t is nil. It reads nothing else of t, so the parse workers call it
// in parallel and the collector passes its result to Record.
func (t *fileScanEvidenceTracker) Envelope(format LogFormat, raw string) *fileScanEnvelope {
	// Without a log_version key a line is no v3 record. Legacy audit trails
	// hold nothing else and are not decoded here at all.
	if t == nil || (format != FormatThorLog && format != FormatAuditTrail) || !mayHoldJSONKey(raw, "log_version") {
		return nil
	}
	var envelope fileScanEnvelope
	if json.Unmarshal([]byte(raw), &envelope) != nil || !isFileScanV3(envelope.LogVersion) || !strings.HasPrefix(envelope.Type, "THOR ") {
		return nil
	}
	if format == FormatAuditTrail && !isAuditEnvelopeType(envelope.Type) {
		return nil
	}
	return &envelope
}

// Record keeps envelope, which Envelope decoded from the record on line of
// input fileOrder. A nil envelope is not kept.
func (t *fileScanEvidenceTracker) Record(fileOrder int, line int64, envelope *fileScanEnvelope) {
	if t == nil || envelope == nil {
		return
	}
	t.records = append(t.records, fileScanEvidenceRecord{fileOrder: fileOrder, line: line, envelope: *envelope})
}

// RecordDiagnostic notes the diagnostic kind of an imported record, so Build
// can tell diagnostics that leave the evidence intact from the others.
func (t *fileScanEvidenceTracker) RecordDiagnostic(kind string) {
	if t != nil && kind == diagnosticAmbiguousLocalTime {
		t.localTimeDiagnostics++
	}
}

func (t *fileScanEvidenceTracker) Build(result *Result, importedAt time.Time) *timeline.IngestionMeta {
	if t == nil || len(t.records) == 0 {
		return nil
	}
	sort.SliceStable(t.records, func(i, j int) bool {
		if t.records[i].fileOrder != t.records[j].fileOrder {
			return t.records[i].fileOrder < t.records[j].fileOrder
		}
		return t.records[i].line < t.records[j].line
	})

	scans := make(map[string]*accumulatedFileScan)
	auditIdentities := make(map[int]auditSourceIdentity)
	unidentified := int64(0)
	trackerDiagnostics := int64(0)
	for _, record := range t.records {
		auditTrail := isAuditEnvelopeType(record.envelope.Type)
		if auditTrail {
			identity := auditIdentities[record.fileOrder]
			message := auditMessage{
				Type: record.envelope.Type, Module: record.envelope.Module,
				Message: record.envelope.Message,
			}
			// observeMessage reads the fields of Init messages alone.
			if message.Type == auditMessageType && message.Module == "Init" {
				_ = json.Unmarshal(record.envelope.Fields, &message.Fields)
			}
			identity.observeMessage(message)
			auditIdentities[record.fileOrder] = identity
			record.envelope.Meta = fileScanMeta{
				Time: record.envelope.Time, Level: record.envelope.Level, Module: record.envelope.Module,
				Hostname: identity.Hostname, ScanID: identity.ScanID,
			}
			if record.envelope.Type == auditMessageType {
				record.envelope.Type = "THOR message"
			} else {
				record.envelope.Type = "THOR assessment"
			}
		}
		hostname := strings.TrimSpace(record.envelope.Meta.Hostname)
		scanID := strings.TrimSpace(record.envelope.Meta.ScanID)
		if hostname == "" || scanID == "" {
			// Audit identity is introduced during Init; preceding startup
			// messages are expected to be unscoped. They are retained as rows
			// but do not indicate an ingestion failure or incomplete scan.
			if auditTrail && record.envelope.Type == "THOR message" &&
				(record.envelope.Meta.Module == "Startup" || record.envelope.Meta.Module == "Init") {
				continue
			}
			unidentified++
			continue
		}
		key := strings.ToLower(hostname) + "\x00" + scanID
		scan := scans[key]
		if scan == nil {
			scan = &accumulatedFileScan{meta: timeline.IngestionScanMeta{ScanEvidence: timeline.ScanEvidence{
				Hostname: hostname, ScanID: scanID,
				Assessments: make(map[string]int64), Messages: make(map[string]int64),
			}}}
			scans[key] = scan
		}
		scan.auditTrail = scan.auditTrail || auditTrail
		finishObserved, observedAt, endTime := fileScanFinishEvidence(record.envelope)
		if scan.meta.FinishObserved && !finishObserved {
			scan.meta.PostFinishRecords++
		}
		scan.meta.Records++
		switch record.envelope.Type {
		case "THOR assessment", "THOR finding":
			appendFileScanCount(scan.meta.Assessments, record.envelope.Meta.Level)
		case "THOR message":
			if fileScanFooterStart(record.envelope) {
				scan.footerStarted = true
			}
			if !scan.footerStarted {
				appendFileScanCount(scan.meta.Messages, record.envelope.Meta.Level)
			}
		}

		if record.envelope.Type == "THOR message" && record.envelope.Meta.Module == "Report" {
			switch record.envelope.Message {
			case "Assessments":
				if counts, ok := fileScanReportCounts(record.envelope.Fields, "assessments"); ok {
					scan.meta.ReportedAssessments = counts
				} else {
					trackerDiagnostics++
				}
			case "Messages":
				if counts, ok := fileScanReportCounts(record.envelope.Fields, "messages"); ok {
					scan.meta.ReportedMessages = counts
				} else {
					trackerDiagnostics++
				}
			}
		}
		if finishObserved {
			scan.meta.CompletionMarkerCount++
			if scan.meta.FinishObserved && scan.meta.FinishEndTime != nil && !scan.meta.FinishEndTime.Equal(endTime) {
				scan.meta.ConflictingFinish = true
				trackerDiagnostics++
			}
			if !scan.meta.FinishObserved {
				scan.meta.FinishObserved = true
				scan.meta.FinishObservedAt = timePointerCopy(observedAt)
				scan.meta.FinishEndTime = timePointerCopy(endTime)
			}
		}
	}

	ordered := make([]timeline.IngestionScanMeta, 0, len(scans))
	for _, scan := range scans {
		if scan.auditTrail {
			// Audit trails contain referenced objects as well as assessed
			// elements. Report counters describe standard-log assessments and
			// cannot certify the audit object population as complete.
			scan.meta.Coverage = fileScanCoverageUnknown
		} else {
			scan.meta.Coverage = fileScanCoverage(scan.meta)
		}
		ordered = append(ordered, scan.meta)
	}
	sort.Slice(ordered, func(i, j int) bool {
		left, right := strings.ToLower(ordered[i].Hostname), strings.ToLower(ordered[j].Hostname)
		if left != right {
			return left < right
		}
		return ordered[i].ScanID < ordered[j].ScanID
	})

	health := fileScanHealthHealthy
	// A valid v3 record without the composite hostname/scan identity cannot be
	// assigned to a scan population. Treat it like the receiver does: preserve
	// the positive evidence, but fail closed for negative-evidence denominators.
	if unidentified > 0 || trackerDiagnostics > 0 || (result != nil && result.Diagnostics > t.localTimeDiagnostics) {
		health = fileScanHealthDegraded
	}
	completion := fileScanCompletenessReported
	reportedComplete := 0
	eligible := 0
	aggregateCoverage := fileScanCoverageUnknown
	allConsistent := len(ordered) > 0
	hasMismatch := false
	for index := range ordered {
		scan := &ordered[index]
		if scan.FinishObserved {
			reportedComplete++
		}
		if scan.Coverage != fileScanCoverageConsistent {
			allConsistent = false
		}
		if scan.Coverage == fileScanCoverageMismatch {
			hasMismatch = true
		}
		if !scan.FinishObserved || scan.ConflictingFinish || scan.PostFinishRecords > 0 {
			completion = fileScanCompletenessIncomplete
		}
	}
	if len(ordered) == 0 || unidentified > 0 {
		completion = fileScanCompletenessIncomplete
	}
	if hasMismatch {
		aggregateCoverage = fileScanCoverageMismatch
		health = fileScanHealthDegraded
	} else if allConsistent {
		aggregateCoverage = fileScanCoverageConsistent
	}
	// Eligibility depends on the final health, which a count mismatch lowers.
	for index := range ordered {
		scan := &ordered[index]
		scan.PopulationEligible = ingest.ScanPopulationEligible(
			ingest.HealthState(health), ingest.CoverageState(scan.Coverage),
			scan.FinishObserved, scan.PostFinishRecords, scan.ConflictingFinish,
		)
		if scan.PopulationEligible {
			eligible++
		}
	}

	meta := &timeline.IngestionMeta{
		NetworkReceived:         false,
		Transport:               "file",
		Lifecycle:               "published",
		Health:                  health,
		Completeness:            completion,
		Coverage:                aggregateCoverage,
		IdentifiedScans:         len(ordered),
		ReportedCompleteScans:   reportedComplete,
		PopulationEligibleScans: eligible,
		UnidentifiedRecords:     unidentified,
		Scans:                   ordered,
		Finalization: timeline.IngestionFinalizationMeta{
			Status: "published", FinalizedAt: importedAt,
		},
	}
	if result != nil {
		meta.Records = result.SourceRecords
		meta.Bytes = result.InputBytes
		meta.Diagnostics = result.Diagnostics + trackerDiagnostics
	}
	return meta
}

func isFileScanV3(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return value == "v3" || strings.HasPrefix(value, "v3.")
}

func fileScanFooterStart(envelope fileScanEnvelope) bool {
	return envelope.Type == "THOR message" && envelope.Meta.Module == "Report" && envelope.Message == "Assessments"
}

func fileScanFinishEvidence(envelope fileScanEnvelope) (bool, time.Time, time.Time) {
	if envelope.Type != "THOR message" || envelope.Meta.Module != "Report" || envelope.Meta.Level != "Info" || envelope.Message != "Thor Scan finished" {
		return false, time.Time{}, time.Time{}
	}
	var fields struct {
		EndTime string `json:"end_time"`
	}
	if json.Unmarshal(envelope.Fields, &fields) != nil {
		return false, time.Time{}, time.Time{}
	}
	// The receiver's rule: a time that meta.json cannot store is no evidence.
	observedAt, observedOK := ingest.ParseV3Time(envelope.Meta.Time)
	endTime, endOK := ingest.ParseV3Time(fields.EndTime)
	if !observedOK || !endOK {
		return false, time.Time{}, time.Time{}
	}
	return true, observedAt, endTime
}

func fileScanReportCounts(fields json.RawMessage, field string) (map[string]int64, bool) {
	var object map[string]json.RawMessage
	if json.Unmarshal(fields, &object) != nil {
		return nil, false
	}
	var input map[string]int64
	if json.Unmarshal(object[field], &input) != nil || len(input) == 0 {
		return nil, false
	}
	result := make(map[string]int64, len(input))
	for key, count := range input {
		if count < 0 {
			return nil, false
		}
		normalized := normalizeFileScanLevel(key)
		if count > math.MaxInt64-result[normalized] {
			return nil, false
		}
		result[normalized] += count
	}
	return result, true
}

func appendFileScanCount(target map[string]int64, level string) {
	if target != nil {
		target[normalizeFileScanLevel(level)]++
	}
}

func normalizeFileScanLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "alert", "alerts":
		return "alerts"
	case "warning", "warnings":
		return "warnings"
	case "notice", "notices":
		return "notices"
	case "info", "infos", "information":
		return "infos"
	case "error", "errors":
		return "errors"
	case "":
		return "unknown"
	default:
		return strings.ToLower(strings.TrimSpace(level))
	}
}

func fileScanCoverage(scan timeline.IngestionScanMeta) string {
	if scan.ReportedAssessments == nil || scan.ReportedMessages == nil {
		return fileScanCoverageUnknown
	}
	if fileScanCountMapsEqual(scan.Assessments, scan.ReportedAssessments) && fileScanCountMapsEqual(scan.Messages, scan.ReportedMessages) {
		return fileScanCoverageConsistent
	}
	return fileScanCoverageMismatch
}

func fileScanCountMapsEqual(left, right map[string]int64) bool {
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	for key, value := range right {
		if left[key] != value {
			return false
		}
	}
	return true
}

func timePointerCopy(value time.Time) *time.Time {
	copy := value.UTC()
	return &copy
}
