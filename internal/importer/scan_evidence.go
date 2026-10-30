package importer

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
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
//
// It counts each record into its scan as the record arrives and keeps none,
// so its memory grows with the number of scans, not with the input.
type fileScanEvidenceTracker struct {
	// file is the input whose records are counted, next the position of its
	// record to count next, and pending holds the records of file that arrived
	// before that one, by position. The parse workers finish lines in no fixed
	// order: pending holds what the other workers finish while one is still
	// on an earlier line.
	file    int
	next    int64
	pending map[int64]*fileScanEnvelope
	// auditIdentity is the host and scan the audit messages of file have
	// named so far.
	auditIdentity auditSourceIdentity

	// records counts the records counted so far, unidentified those of them
	// without a host and scan, and trackerDiagnostics the Report totals that
	// cannot be read and the conflicting finish markers.
	records            int64
	unidentified       int64
	trackerDiagnostics int64
	scans              map[string]*accumulatedFileScan
	// localTimeDiagnostics counts ambiguous_local_time diagnostics. They say
	// how a wall-clock time was read, not that evidence is missing or damaged,
	// so they do not lower scan health.
	localTimeDiagnostics int64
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

// Record counts envelope, which Envelope decoded from the line at position of
// input fileOrder; a nil envelope, a line that is no evidence, only takes its
// position. Positions number the lines of an input that are records from 0,
// in the order of the lines, and the inputs follow each other in fileOrder.
// Record counts the records of an input in the order of their positions,
// whatever order it receives them in.
func (t *fileScanEvidenceTracker) Record(fileOrder int, position int64, envelope *fileScanEnvelope) {
	if t == nil {
		return
	}
	if fileOrder != t.file {
		t.countPending()
		t.file, t.next, t.auditIdentity = fileOrder, 0, auditSourceIdentity{}
	}
	if position != t.next {
		if t.pending == nil {
			t.pending = make(map[int64]*fileScanEnvelope)
		}
		t.pending[position] = envelope
		return
	}
	t.count(envelope)
	for t.next++; ; t.next++ {
		envelope, ok := t.pending[t.next]
		if !ok {
			return
		}
		delete(t.pending, t.next)
		t.count(envelope)
	}
}

// countPending counts the records still waiting for an earlier position, in
// the order of their positions. An import records every position of an
// input before the next input, so none are left unless a position was
// skipped.
func (t *fileScanEvidenceTracker) countPending() {
	for _, position := range slices.Sorted(maps.Keys(t.pending)) {
		t.count(t.pending[position])
	}
	clear(t.pending)
}

// RecordDiagnostic notes the diagnostic kind of an imported record, so Build
// can tell diagnostics that leave the evidence intact from the others.
func (t *fileScanEvidenceTracker) RecordDiagnostic(kind string) {
	if t != nil && kind == diagnosticAmbiguousLocalTime {
		t.localTimeDiagnostics++
	}
}

// count counts envelope, the next record of the input, into its scan. A nil
// envelope is no evidence.
func (t *fileScanEvidenceTracker) count(envelope *fileScanEnvelope) {
	if envelope == nil {
		return
	}
	t.records++
	record := *envelope
	auditTrail := isAuditEnvelopeType(record.Type)
	if auditTrail {
		message := auditMessage{
			Type: record.Type, Module: record.Module,
			Message: record.Message,
		}
		// observeMessage reads the fields of Init messages alone.
		if message.Type == auditMessageType && message.Module == "Init" {
			_ = json.Unmarshal(record.Fields, &message.Fields)
		}
		t.auditIdentity.observeMessage(message)
		record.Meta = fileScanMeta{
			Time: record.Time, Level: record.Level, Module: record.Module,
			Hostname: t.auditIdentity.Hostname, ScanID: t.auditIdentity.ScanID,
		}
		if record.Type == auditMessageType {
			record.Type = "THOR message"
		} else {
			record.Type = "THOR assessment"
		}
	}
	hostname := strings.TrimSpace(record.Meta.Hostname)
	scanID := strings.TrimSpace(record.Meta.ScanID)
	if hostname == "" || scanID == "" {
		// Audit identity is introduced during Init; preceding startup
		// messages are expected to be unscoped. They are retained as rows
		// but do not indicate an ingestion failure or incomplete scan.
		if auditTrail && record.Type == "THOR message" &&
			(record.Meta.Module == "Startup" || record.Meta.Module == "Init") {
			return
		}
		t.unidentified++
		return
	}
	key := strings.ToLower(hostname) + "\x00" + scanID
	scan := t.scans[key]
	if scan == nil {
		scan = &accumulatedFileScan{meta: timeline.IngestionScanMeta{ScanEvidence: timeline.ScanEvidence{
			Hostname: hostname, ScanID: scanID,
			Assessments: make(map[string]int64), Messages: make(map[string]int64),
		}}}
		if t.scans == nil {
			t.scans = make(map[string]*accumulatedFileScan)
		}
		t.scans[key] = scan
	}
	scan.auditTrail = scan.auditTrail || auditTrail
	finishObserved, observedAt, endTime := fileScanFinishEvidence(record)
	if scan.meta.FinishObserved && !finishObserved {
		scan.meta.PostFinishRecords++
	}
	scan.meta.Records++
	switch record.Type {
	case "THOR assessment", "THOR finding":
		appendFileScanCount(scan.meta.Assessments, record.Meta.Level)
	case "THOR message":
		if fileScanFooterStart(record) {
			scan.footerStarted = true
		}
		if !scan.footerStarted {
			appendFileScanCount(scan.meta.Messages, record.Meta.Level)
		}
	}

	if record.Type == "THOR message" && record.Meta.Module == "Report" {
		switch record.Message {
		case "Assessments":
			if counts, ok := fileScanReportCounts(record.Fields, "assessments"); ok {
				scan.meta.ReportedAssessments = counts
			} else {
				t.trackerDiagnostics++
			}
		case "Messages":
			if counts, ok := fileScanReportCounts(record.Fields, "messages"); ok {
				scan.meta.ReportedMessages = counts
			} else {
				t.trackerDiagnostics++
			}
		}
	}
	if finishObserved {
		scan.meta.CompletionMarkerCount++
		if scan.meta.FinishObserved && scan.meta.FinishEndTime != nil && !scan.meta.FinishEndTime.Equal(endTime) {
			scan.meta.ConflictingFinish = true
			t.trackerDiagnostics++
		}
		if !scan.meta.FinishObserved {
			scan.meta.FinishObserved = true
			scan.meta.FinishObservedAt = timePointerCopy(observedAt)
			scan.meta.FinishEndTime = timePointerCopy(endTime)
		}
	}
}

func (t *fileScanEvidenceTracker) Build(result *Result, importedAt time.Time) *timeline.IngestionMeta {
	if t == nil {
		return nil
	}
	t.countPending()
	if t.records == 0 {
		return nil
	}
	unidentified, trackerDiagnostics := t.unidentified, t.trackerDiagnostics

	ordered := make([]timeline.IngestionScanMeta, 0, len(t.scans))
	for _, scan := range t.scans {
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
