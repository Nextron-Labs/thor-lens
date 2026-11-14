package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

const (
	defaultContextEvents  = 10
	defaultContextTokens  = 8000
	charsPerTokenEstimate = 4
	maxEvidenceString     = 4096
	maxEvidenceArray      = 100
	maxEvidenceFields     = 200
	maxEvidenceDepth      = 8
	maxAnnotationTags     = 50
	maxAnnotationComments = 20
	maxAnnotationText     = 2000
)

var (
	ipv4Pattern        = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	windowsUserPattern = regexp.MustCompile(`(?i)([A-Z]:[\\/]Users[\\/])[^\\/\s]+`)
	unixUserPattern    = regexp.MustCompile(`(?i)(/(?:home|Users)/)[^/\s]+`)
	windowsPathPattern = regexp.MustCompile(`(?i)[A-Z]:[\\/][^\r\n\t"']+`)
	unixPathPattern    = regexp.MustCompile(`(^|[\s("'=])(/[^\s"'<>]+)`)
)

// buildLLMEvidence bounds the model input to the evidence limits. Sizes are the
// compact JSON encodings the model clients send; the investigation context is
// attached first because it travels with the primary event.
func (e *Engine) buildLLMEvidence(event *mcpclient.Event, contextEvents []mcpclient.Event, investigation *llm.InvestigationContext) (llm.EventData, []llm.EventData) {
	primary := e.prepareEventData(event)
	primary.Investigation = investigation
	maxEvents, maxBytes := e.evidenceLimits()
	if encodedSize(primary) > maxBytes {
		omitEventDetails(&primary)
	}

	prioritized := prioritizeContextEvents(event, contextEvents)
	if policy := e.scoreShadowPolicy(); policy != nil {
		prioritized = stratifyScoreShadowContext(prioritized, maxEvents, float64(policy.ChildMaxScore))
	}
	contextData := admitWithinBudget(primary, len(prioritized), maxEvents, maxBytes, func(index int) (llm.EventData, bool) {
		return e.prepareEventData(&prioritized[index]), false
	})
	return primary, contextData
}

// admitWithinBudget admits up to maxEvents of count context candidates, in
// order, while primary and the admitted events together stay within maxBytes.
// A candidate that does not fit is skipped, so one unusually large event cannot
// hide all later evidence. candidate returns the evidence at index and whether
// it is required; a required one that does not fit gets its details omitted
// first. Once maxEvents are admitted, no further candidate is prepared.
func admitWithinBudget(
	primary llm.EventData,
	count, maxEvents, maxBytes int,
	candidate func(index int) (data llm.EventData, required bool),
) []llm.EventData {
	used := encodedSize(primary)
	admitted := make([]llm.EventData, 0, min(count, maxEvents))
	for index := 0; index < count && len(admitted) < maxEvents; index++ {
		data, required := candidate(index)
		size := encodedSize(data)
		if used+size > maxBytes && required {
			// Preserve the identifying lineage fields when one unusually rich
			// event would otherwise displace the lineage entirely.
			omitEventDetails(&data)
			size = encodedSize(data)
		}
		if used+size > maxBytes {
			continue
		}
		admitted = append(admitted, data)
		used += size
	}
	return admitted
}

// ensureLineageEvidence reserves existing context capacity for the exact root
// seed and immediate parent of a score-shadow child. Their IDs alone are not
// enough for the model to compare concrete commands, paths, users, and other
// pivots, and re-fetching them wastes a follow-up call. Required lineage rows
// are moved to the front without increasing the configured event/token caps.
func (e *Engine) ensureLineageEvidence(primary llm.EventData, context []llm.EventData, todo *TodoItem) []llm.EventData {
	if e.scoreShadowPolicy() == nil || todo == nil {
		return context
	}

	requiredIDs := make([]string, 0, 2)
	seenIDs := map[string]struct{}{primary.EventID: {}}
	for _, eventID := range []string{todo.SeedEventID, todo.ParentEventID} {
		eventID = strings.TrimSpace(eventID)
		if eventID == "" {
			continue
		}
		if _, seen := seenIDs[eventID]; seen {
			continue
		}
		seenIDs[eventID] = struct{}{}
		requiredIDs = append(requiredIDs, eventID)
	}
	if len(requiredIDs) == 0 {
		return context
	}

	existing := make(map[string]llm.EventData, len(context))
	for _, candidate := range context {
		if candidate.EventID != "" {
			existing[candidate.EventID] = candidate
		}
	}
	type evidenceCandidate struct {
		data     llm.EventData
		required bool
	}
	candidates := make([]evidenceCandidate, 0, len(context)+len(requiredIDs))
	added := map[string]struct{}{primary.EventID: {}}
	for _, eventID := range requiredIDs {
		candidate, ok := existing[eventID]
		if !ok {
			cached, cachedOK := e.eventCache[eventID]
			if !cachedOK {
				continue
			}
			candidate = e.prepareEventData(&cached)
		}
		candidates = append(candidates, evidenceCandidate{data: candidate, required: true})
		added[eventID] = struct{}{}
	}
	for _, candidate := range context {
		if _, seen := added[candidate.EventID]; seen {
			continue
		}
		added[candidate.EventID] = struct{}{}
		candidates = append(candidates, evidenceCandidate{data: candidate})
	}

	maxEvents, maxBytes := e.evidenceLimits()
	return admitWithinBudget(primary, len(candidates), maxEvents, maxBytes, func(index int) (llm.EventData, bool) {
		return candidates[index].data, candidates[index].required
	})
}

// omitEventDetails drops the raw fields of an event that does not fit the
// evidence budget on its own, and tells the model so.
func omitEventDetails(data *llm.EventData) {
	var omitted []string
	if data.Details != nil {
		omitted = append(omitted, "details")
	}
	if data.Reasons != nil {
		omitted = append(omitted, "reasons")
	}
	if data.References != nil {
		omitted = append(omitted, "references")
	}
	data.Details, data.Reasons, data.References = nil, nil, nil
	if len(omitted) > 0 {
		note := strings.Join(omitted, ", ") + " omitted: this event alone exceeds the evidence budget"
		data.EvidenceNotes = append(data.EvidenceNotes[:len(data.EvidenceNotes):len(data.EvidenceNotes)], note)
	}
}

// noteOmittedContext tells the model how many collected context events the
// evidence limits left out. The note counts against the same budget: when it
// does not fit, the last (lowest-ranked) admitted event makes room for it.
func (e *Engine) noteOmittedContext(primary *llm.EventData, candidates []mcpclient.Event, context []llm.EventData) []llm.EventData {
	admitted := make(map[string]struct{}, len(context))
	contextSize := 0
	for _, data := range context {
		admitted[data.EventID] = struct{}{}
		contextSize += encodedSize(data)
	}
	omitted := 0
	for _, candidate := range candidates {
		if _, ok := admitted[candidate.EventID]; !ok {
			omitted++
		}
	}
	if omitted == 0 {
		return context
	}

	_, maxBytes := e.evidenceLimits()
	notes := primary.EvidenceNotes[:len(primary.EvidenceNotes):len(primary.EvidenceNotes)]
	for {
		primary.EvidenceNotes = append(notes, fmt.Sprintf(
			"surrounding context shows %d of %d collected events; %d lower-ranked or oversized events were omitted to fit the evidence limits",
			len(context), len(context)+omitted, omitted))
		if len(context) == 0 || encodedSize(*primary)+contextSize <= maxBytes {
			return context
		}
		contextSize -= encodedSize(context[len(context)-1])
		context = context[:len(context)-1]
		omitted++
	}
}

// stratifyScoreShadowContext reserves a bounded portion of the existing event
// budget for score-shadow candidates. It does not increase the raw candidate,
// event, or token limits; it prevents a dense set of higher-score neighbors
// from crowding all low-score evidence out of the model input.
func stratifyScoreShadowContext(ranked []mcpclient.Event, maxEvents int, childMaxScore float64) []mcpclient.Event {
	if len(ranked) == 0 || maxEvents <= 0 {
		return ranked
	}
	low := make([]mcpclient.Event, 0, len(ranked))
	other := make([]mcpclient.Event, 0, len(ranked))
	for _, event := range ranked {
		if event.Score >= 0 && event.Score <= childMaxScore {
			low = append(low, event)
		} else {
			other = append(other, event)
		}
	}
	if len(low) == 0 || len(other) == 0 {
		return ranked
	}

	lowReserve := max(1, maxEvents/2)
	lowReserve = min(lowReserve, len(low))
	result := make([]mcpclient.Event, 0, len(ranked))
	result = append(result, low[:lowReserve]...)
	result = append(result, other...)
	result = append(result, low[lowReserve:]...)
	return result
}

// prioritizeContextEvents de-duplicates and ranks evidence before the LLM cap
// is applied. Strongly linked and high-score events are preferred, temporal
// sides are interleaved, and one representative of each finding group is shown
// before repetitive members of an already represented group.
func prioritizeContextEvents(primary *mcpclient.Event, events []mcpclient.Event) []mcpclient.Event {
	if primary == nil || len(events) == 0 {
		return nil
	}

	deduped := make([]mcpclient.Event, 0, len(events))
	seenIDs := make(map[string]struct{}, len(events))
	for _, event := range events {
		if event.EventID == "" || event.EventID == primary.EventID {
			continue
		}
		if _, exists := seenIDs[event.EventID]; exists {
			continue
		}
		seenIDs[event.EventID] = struct{}{}
		deduped = append(deduped, event)
	}

	ranks := make(map[string]contextEventRank, len(deduped))
	primaryRefs := eventReferenceSet(primary)
	for i := range deduped {
		ranks[deduped[i].EventID] = buildContextEventRank(primary, &deduped[i], primaryRefs)
	}
	less := func(left, right *mcpclient.Event) bool {
		return contextRankLess(ranks[left.EventID], ranks[right.EventID])
	}
	sort.SliceStable(deduped, func(i, j int) bool { return less(&deduped[i], &deduped[j]) })

	groups := make(map[string]bool, len(deduped))
	representatives := make([]mcpclient.Event, 0, len(deduped))
	duplicates := make([]mcpclient.Event, 0)
	for _, event := range deduped {
		key := eventGroupKey(event)
		if groups[key] {
			duplicates = append(duplicates, event)
			continue
		}
		groups[key] = true
		representatives = append(representatives, event)
	}

	result := interleaveTemporalSides(primary, representatives, less)
	result = append(result, interleaveTemporalSides(primary, duplicates, less)...)
	return result
}

type contextEventRank struct {
	linkStrength int
	highSignal   bool
	distance     time.Duration
	score        float64
	eventID      string
}

func buildContextEventRank(primary, candidate *mcpclient.Event, primaryRefs map[string]struct{}) contextEventRank {
	return contextEventRank{
		linkStrength: contextLinkStrengthWithRefs(primary, candidate, primaryRefs, eventReferenceSet(candidate)),
		highSignal:   candidate.Score >= 70,
		distance:     contextTimeDistance(primary, candidate),
		score:        candidate.Score,
		eventID:      candidate.EventID,
	}
}

func contextRankLess(left, right contextEventRank) bool {
	if left.linkStrength != right.linkStrength {
		return left.linkStrength > right.linkStrength
	}
	if left.highSignal != right.highSignal {
		return left.highSignal
	}
	if left.distance != right.distance {
		return left.distance < right.distance
	}
	if left.score != right.score {
		return left.score > right.score
	}
	return left.eventID < right.eventID
}

// interleaveTemporalSides reorders ranked evidence around the primary's time.
// While events remain both before and after it, the side that has given fewer
// events goes next; otherwise the best-ranked next event of the before, after
// and neutral (same-time or untimed) sides goes, in that order on ties.
func interleaveTemporalSides(primary *mcpclient.Event, ranked []mcpclient.Event, less func(*mcpclient.Event, *mcpclient.Event) bool) []mcpclient.Event {
	if len(ranked) < 2 || primary.Timestamp.IsZero() || primary.TimeKind == "UNTIMED" || primary.TsPrecision == "none" {
		return ranked
	}

	const (
		before = iota
		after
		neutral
	)
	// next is both a side's position and the number of events it has given.
	var sides [3]struct {
		events []mcpclient.Event
		next   int
	}
	for _, event := range ranked {
		side := after
		if event.Timestamp.IsZero() || event.TimeKind == "UNTIMED" || event.TsPrecision == "none" || event.Timestamp.Equal(primary.Timestamp) {
			side = neutral
		} else if event.Timestamp.Before(primary.Timestamp) {
			side = before
		}
		sides[side].events = append(sides[side].events, event)
	}
	remains := func(side int) bool { return sides[side].next < len(sides[side].events) }
	head := func(side int) *mcpclient.Event { return &sides[side].events[sides[side].next] }

	result := make([]mcpclient.Event, 0, len(ranked))
	for len(result) < len(ranked) {
		pick := -1
		if remains(before) && remains(after) && sides[before].next != sides[after].next {
			// Keep both temporal sides visible when both are available.
			pick = before
			if sides[before].next > sides[after].next {
				pick = after
			}
		} else {
			// Directly linked evidence can still jump the alternation here.
			for side := range sides {
				if remains(side) && (pick < 0 || less(head(side), head(pick))) {
					pick = side
				}
			}
		}
		if pick < 0 {
			return result
		}
		result = append(result, *head(pick))
		sides[pick].next++
	}
	return result
}

// temporalProximityWindow is how close in time two events must be to count as
// temporally related, or for a shared tool artifact to link evidence types.
const temporalProximityWindow = 10 * time.Minute

func contextTimeDistance(primary, candidate *mcpclient.Event) time.Duration {
	const farAway = time.Duration(1<<63 - 1)
	if primary.Timestamp.IsZero() || candidate.Timestamp.IsZero() ||
		primary.TimeKind == "UNTIMED" || candidate.TimeKind == "UNTIMED" ||
		primary.TsPrecision == "none" || candidate.TsPrecision == "none" {
		return farAway
	}
	distance := candidate.Timestamp.Sub(primary.Timestamp)
	if distance == math.MinInt64 {
		// Time.Sub saturates here for timestamps more than 292 years apart, and
		// negating it would overflow to a negative distance that every window
		// check accepts and every ranking sorts first.
		return farAway
	}
	if distance < 0 {
		return -distance
	}
	return distance
}

func contextLinkStrength(primary, candidate *mcpclient.Event) int {
	if primary == nil || candidate == nil {
		return 0
	}
	return contextLinkStrengthWithRefs(primary, candidate, eventReferenceSet(primary), eventReferenceSet(candidate))
}

func contextLinkStrengthWithRefs(primary, candidate *mcpclient.Event, primaryRefs, candidateRefs map[string]struct{}) int {
	sameScope := sameCompositeEvidenceScope(primary, candidate)
	if isDirectContextLink(candidate, sameScope) {
		return 7
	}
	if len(candidate.MatchTypes) > 0 {
		// A shared evidence-container target (for example Security.evtx) can
		// connect tens of thousands of unrelated records. Keep that metadata
		// visible to the model, but never rank it as a factual relationship by
		// itself or fall through to the generic shared-reference bonus below.
		if !isMatchedReferenceLink(candidate, sameScope) {
			return 0
		}
		return 6
	}
	if referencesEvent(candidateRefs, primary) || referencesEvent(primaryRefs, candidate) {
		return 5
	}
	if sameScope && primary.ObjectID != "" && strings.EqualFold(primary.ObjectID, candidate.ObjectID) {
		return 4
	}
	if entitiesMatchSpecifically(primary, candidate) {
		return 3
	}
	if sameScope {
		for value := range primaryRefs {
			if _, ok := candidateRefs[value]; ok {
				return 2
			}
		}
	}
	if primary.Hostname != "" && strings.EqualFold(primary.Hostname, candidate.Hostname) {
		return 1
	}
	return 0
}

// entitiesMatchSpecifically rejects the EventLog fallback where entity is only
// the computer name. A shared host is useful temporal context, but it is not a
// factual process, user, path, or attack-chain relationship. A ubiquitous system
// binary such as cmd.exe is shared by unrelated activity however far apart, so
// it is not a specific entity either.
func entitiesMatchSpecifically(primary, candidate *mcpclient.Event) bool {
	if primary == nil || candidate == nil {
		return false
	}
	if !sameCompositeEvidenceScope(primary, candidate) {
		return false
	}
	entity := normalizeEvidenceKey(primary.Entity)
	if entity == "" || entity != normalizeEvidenceKey(candidate.Entity) {
		return false
	}
	for _, hostname := range []string{primary.Hostname, candidate.Hostname} {
		if normalizedHost := normalizeEvidenceKey(hostname); normalizedHost != "" && entity == normalizedHost {
			return false
		}
	}
	return !isGenericArtifactBasename(scoreShadowArtifactLeaf(entity))
}

// sameCompositeEvidenceScope keeps inferred forensic relationships inside one
// identified source scan. When either event predates scan provenance (for
// example a legacy Audit Trail case), the historical case-wide behavior is
// preserved. Explicit event/object references are evaluated separately and
// may cross scan boundaries.
func sameCompositeEvidenceScope(left, right *mcpclient.Event) bool {
	leftHost, leftScan, leftScoped := compositeEvidenceScope(left)
	rightHost, rightScan, rightScoped := compositeEvidenceScope(right)
	if !leftScoped || !rightScoped {
		return true
	}
	return leftHost == rightHost && leftScan == rightScan
}

func compositeEvidenceScope(event *mcpclient.Event) (string, string, bool) {
	if event == nil {
		return "", "", false
	}
	hostname := strings.ToLower(strings.TrimSpace(event.Hostname))
	scanID := strings.TrimSpace(event.ScanID)
	if hostname == "" || scanID == "" {
		return "", "", false
	}
	return hostname, scanID, true
}

// isDirectContextLink reports whether the related-events search marked
// candidate as directly linked in a way that relates it to the primary
// event: within one source scan (sameScope), without match details, or
// through an explicit reference.
func isDirectContextLink(candidate *mcpclient.Event, sameScope bool) bool {
	return candidate.Direct && (sameScope || len(candidate.MatchTypes) == 0 || hasExplicitReferenceMatch(candidate.MatchTypes))
}

// isMatchedReferenceLink reports whether the reference matches of candidate
// relate it to the primary event: they are more than a shared evidence
// container, and within one source scan (sameScope) or explicit references.
func isMatchedReferenceLink(candidate *mcpclient.Event, sameScope bool) bool {
	return len(candidate.MatchTypes) > 0 && !hasOnlySharedContainerMatch(candidate.MatchTypes) &&
		(sameScope || hasExplicitReferenceMatch(candidate.MatchTypes))
}

func hasExplicitReferenceMatch(matchTypes []string) bool {
	for _, matchType := range matchTypes {
		switch strings.ToLower(strings.TrimSpace(matchType)) {
		case "source_reference_target", "reverse_reference":
			return true
		}
	}
	return false
}

func hasOnlySharedContainerMatch(matchTypes []string) bool {
	if len(matchTypes) == 0 {
		return false
	}
	for _, matchType := range matchTypes {
		if !strings.EqualFold(strings.TrimSpace(matchType), "shared_reference_target") {
			return false
		}
	}
	return true
}

func referencesEvent(references map[string]struct{}, event *mcpclient.Event) bool {
	for _, value := range []string{event.EventID, event.ObjectID, event.Entity} {
		if normalized := normalizeEvidenceKey(value); normalized != "" {
			if _, ok := references[normalized]; ok {
				return true
			}
		}
	}
	return false
}

func eventReferenceSet(event *mcpclient.Event) map[string]struct{} {
	result := make(map[string]struct{})
	collectReferenceStrings(parseRawJSON(event.RawReferences), result)
	return result
}

func collectReferenceStrings(value interface{}, result map[string]struct{}) {
	collectReferenceValue(value, result, true)
}

// collectReferenceValue mirrors the MCP reference contract: bare strings in
// legacy arrays and explicit target_id values are identifiers. Descriptive
// strings such as relation_name must not make unrelated events look linked.
func collectReferenceValue(value interface{}, result map[string]struct{}, acceptBareString bool) {
	switch typed := value.(type) {
	case string:
		if acceptBareString {
			if normalized := normalizeEvidenceKey(typed); len(normalized) >= 4 {
				result[normalized] = struct{}{}
			}
		}
	case []interface{}:
		for _, item := range typed {
			collectReferenceValue(item, result, acceptBareString)
		}
	case map[string]interface{}:
		for key, item := range typed {
			if strings.EqualFold(key, "target_id") {
				collectReferenceValue(item, result, true)
				continue
			}
			if nested, ok := item.([]interface{}); ok {
				collectReferenceValue(nested, result, false)
			}
		}
	}
}

func normalizeEvidenceKey(value string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(value, "\\", "/")))
}

func eventGroupKey(event mcpclient.Event) string {
	if objectID := normalizeEvidenceKey(event.ObjectID); objectID != "" {
		return "object:" + objectID
	}
	return strings.Join([]string{
		normalizeEvidenceKey(event.ObjectType),
		normalizeEvidenceKey(event.Title),
		normalizeEvidenceKey(event.Entity),
	}, "|")
}

// scopedEventGroupKey is eventGroupKey within one host and source scan. THOR v11
// audit-trail ObjectIDs are host-less paths, so the plain key would merge the
// same path on two hosts into one finding. Rows without host or scan share an
// empty scope, which keeps the case-wide grouping of legacy data. Seed
// clustering uses it; the candidate harvest and deterministic discovery key
// occurrences with the stricter scopedEvidenceKey.
func scopedEventGroupKey(event mcpclient.Event) string {
	return strings.ToLower(strings.TrimSpace(event.Hostname)) + "\x00" +
		strings.TrimSpace(event.ScanID) + "\x00" + eventGroupKey(event)
}

func (e *Engine) evidenceLimits() (int, int) {
	maxEvents := defaultContextEvents
	maxTokens := defaultContextTokens
	if e.config != nil {
		if e.config.DefaultLimits.MaxEventsPerExpansion > 0 {
			maxEvents = e.config.DefaultLimits.MaxEventsPerExpansion
		}
		if e.config.DefaultLimits.MaxContextTokens > 0 {
			maxTokens = e.config.DefaultLimits.MaxContextTokens
		}
	}
	return maxEvents, maxTokens * charsPerTokenEstimate
}

func (e *Engine) prepareEventData(event *mcpclient.Event) llm.EventData {
	timestamp := ""
	if event.TimeKind != "UNTIMED" && event.TsPrecision != "none" && !event.Timestamp.IsZero() {
		timestamp = event.Timestamp.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
	}
	data := llm.EventData{
		EventID:                event.EventID,
		Timestamp:              timestamp,
		TsPrecision:            event.TsPrecision,
		ObjectType:             event.ObjectType,
		TimeKind:               event.TimeKind,
		Title:                  event.Title,
		Entity:                 event.Entity,
		Score:                  event.Score,
		Hostname:               event.Hostname,
		Level:                  event.Level,
		Module:                 event.Module,
		ScanID:                 event.ScanID,
		RecordKind:             event.RecordKind,
		ScanState:              event.ScanState,
		ScanCompletionEvidence: event.ScanCompletionEvidence,
		ScanCoverage:           event.ScanCoverage,
		ScanPopulationEligible: event.ScanPopulationEligible,
		ScanFirstReceivedAt:    formatEvidenceTime(event.ScanFirstReceivedAt),
		ScanLastReceivedAt:     formatEvidenceTime(event.ScanLastReceivedAt),
		Annotations:            e.prepareExistingAnnotations(event),
		Details:                parseRawObject(event.RawObject),
		Reasons:                parseRawJSON(event.RawReasons),
		References:             parseRawJSON(event.RawReferences),
	}
	data.Title = truncateEvidenceText(data.Title)
	data.Entity = truncateEvidenceText(data.Entity)
	data.Hostname = truncateEvidenceText(data.Hostname)
	data.Level = truncateEvidenceText(data.Level)
	data.Details, _ = limitEvidenceValue(data.Details, 0).(map[string]interface{})
	data.Reasons = limitEvidenceValue(data.Reasons, 0)
	data.References = limitEvidenceValue(data.References, 0)
	if e.config != nil {
		redactEventData(&data, e.config.Safety.Redaction)
	}
	return data
}

func formatEvidenceTime(value *time.Time) string {
	if value == nil || value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func (e *Engine) prepareExistingAnnotations(event *mcpclient.Event) *llm.ExistingAnnotations {
	if event == nil || e.annotationContextMode() == scenario.AnnotationContextNone {
		return nil
	}

	annotations := &llm.ExistingAnnotations{}
	for _, tag := range event.Tags {
		if !e.annotationCategoryVisible(tag.Category) || strings.TrimSpace(tag.Name) == "" {
			continue
		}
		if len(annotations.Tags) == maxAnnotationTags {
			annotations.OmittedTagCount++
			continue
		}
		annotations.Tags = append(annotations.Tags, llm.ExistingTag{
			Name:       truncateAnnotationText(tag.Name),
			Category:   normalizedAnnotationCategory(tag.Category),
			Provenance: existingAnnotationProvenance(tag.Provenance),
		})
	}

	comments := e.visibleComments(event.Comments)
	selected := selectAnnotationComments(comments, maxAnnotationComments)
	annotations.OmittedCommentCount = len(comments) - len(selected)
	for _, comment := range selected {
		createdAt := ""
		if !comment.CreatedAt.IsZero() {
			createdAt = comment.CreatedAt.UTC().Format(time.RFC3339Nano)
		}
		annotations.Comments = append(annotations.Comments, llm.ExistingComment{
			Text:       truncateAnnotationText(comment.Comment),
			Category:   normalizedAnnotationCategory(comment.Category),
			CreatedAt:  createdAt,
			Provenance: existingAnnotationProvenance(comment.Provenance),
		})
	}

	if disposition := event.CaseDisposition; disposition != nil {
		updatedAt := ""
		if !disposition.UpdatedAt.IsZero() {
			updatedAt = disposition.UpdatedAt.UTC().Format(time.RFC3339Nano)
		}
		annotations.CaseDisposition = &llm.HumanCaseDisposition{
			Disposition: disposition.Disposition,
			Reason:      disposition.Reason,
			Note:        truncateAnnotationText(disposition.Note),
			UpdatedAt:   updatedAt,
		}
	}

	if len(annotations.Tags) == 0 && len(annotations.Comments) == 0 && annotations.CaseDisposition == nil {
		return nil
	}
	return annotations
}

func (e *Engine) annotationContextMode() string {
	if e == nil || e.scenario == nil {
		return scenario.AnnotationContextAll
	}
	return e.scenario.EffectiveAnnotationContext()
}

func (e *Engine) annotationCategoryVisible(category string) bool {
	if e.annotationContextMode() == scenario.AnnotationContextAll {
		return true
	}
	return normalizedAnnotationCategory(category) == "human"
}

func normalizedAnnotationCategory(category string) string {
	category = strings.ToLower(strings.TrimSpace(category))
	if category == "" {
		return "human"
	}
	return category
}

func (e *Engine) visibleComments(comments []mcpclient.Comment) []mcpclient.Comment {
	result := make([]mcpclient.Comment, 0, len(comments))
	for _, comment := range comments {
		if e.annotationCategoryVisible(comment.Category) {
			result = append(result, comment)
		}
	}
	return result
}

// selectAnnotationComments retains the newest human observations first, then
// the newest agent observations, while rendering the chosen set chronologically.
func selectAnnotationComments(comments []mcpclient.Comment, limit int) []mcpclient.Comment {
	if limit <= 0 || len(comments) <= limit {
		return comments
	}
	selected := make(map[int]struct{}, limit)
	for _, category := range []string{"human", "agent"} {
		for index := len(comments) - 1; index >= 0 && len(selected) < limit; index-- {
			if normalizedAnnotationCategory(comments[index].Category) == category {
				selected[index] = struct{}{}
			}
		}
	}
	for index := len(comments) - 1; index >= 0 && len(selected) < limit; index-- {
		selected[index] = struct{}{}
	}
	result := make([]mcpclient.Comment, 0, limit)
	for index, comment := range comments {
		if _, ok := selected[index]; ok {
			result = append(result, comment)
		}
	}
	return result
}

func existingAnnotationProvenance(provenance *mcpclient.AnnotationProvenance) *llm.ExistingAnnotationProvenance {
	if provenance == nil {
		return nil
	}
	return &llm.ExistingAnnotationProvenance{
		RunID:            provenance.RunID,
		ScenarioID:       provenance.ScenarioID,
		SeedEventID:      provenance.SeedEventID,
		ParentEventID:    provenance.ParentEventID,
		Relationship:     truncateAnnotationText(provenance.Relationship),
		RelationType:     provenance.RelationType,
		EvidenceEventIDs: append([]string(nil), provenance.EvidenceEventIDs...),
		CandidateFamily:  provenance.CandidateFamily,
		Severity:         provenance.Severity,
		Disposition:      provenance.Disposition,
		Reason:           truncateAnnotationText(provenance.Reason),
	}
}

func truncateAnnotationText(value string) string {
	return truncateText(value, maxAnnotationText)
}

// truncateText cuts value to at most limit bytes plus a [TRUNCATED] marker.
// The cut moves back to a rune boundary so a multibyte character is never
// split into invalid UTF-8.
func truncateText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	cut := limit
	for back := 0; back < utf8.UTFMax-1 && cut > 0 && !utf8.RuneStart(value[cut]); back++ {
		cut--
	}
	return value[:cut] + "[TRUNCATED]"
}

func (e *Engine) annotationRevision(event *mcpclient.Event) string {
	if event == nil {
		return ""
	}
	type revision struct {
		Tags            []mcpclient.Tag            `json:"tags,omitempty"`
		Comments        []mcpclient.Comment        `json:"comments,omitempty"`
		CaseDisposition *mcpclient.CaseDisposition `json:"case_disposition,omitempty"`
	}
	snapshot := revision{CaseDisposition: event.CaseDisposition}
	if e.annotationContextMode() != scenario.AnnotationContextNone {
		for _, tag := range event.Tags {
			if e.annotationCategoryVisible(tag.Category) {
				snapshot.Tags = append(snapshot.Tags, tag)
			}
		}
		snapshot.Comments = e.visibleComments(event.Comments)
	}
	encoded, _ := json.Marshal(snapshot)
	return string(encoded)
}

func humanDispositionBlocksAgent(event *mcpclient.Event) bool {
	return event != nil && event.CaseDisposition != nil &&
		strings.EqualFold(event.CaseDisposition.Disposition, "dismissed")
}

func truncateEvidenceText(value string) string {
	return truncateText(value, maxEvidenceString)
}

func parseRawJSON(raw string) interface{} {
	if raw == "" || raw == "null" {
		return nil
	}
	var result interface{}
	if err := decodeRawEvidence(raw, &result); err != nil {
		return raw
	}
	return result
}

// decodeRawEvidence decodes raw evidence JSON with numbers kept as
// json.Number, so 64-bit values such as checksums reach the model exactly
// instead of rounded through float64. Like json.Unmarshal, it rejects data
// after the first value.
func decodeRawEvidence(raw string, target interface{}) error {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("unexpected data after the JSON value")
	}
	return nil
}

func limitEvidenceValue(value interface{}, depth int) interface{} {
	if depth >= maxEvidenceDepth {
		return "[TRUNCATED_DEPTH]"
	}
	switch typed := value.(type) {
	case string:
		return truncateEvidenceText(typed)
	case []interface{}:
		limit := min(len(typed), maxEvidenceArray)
		result := make([]interface{}, 0, limit+1)
		for i := 0; i < limit; i++ {
			result = append(result, limitEvidenceValue(typed[i], depth+1))
		}
		if len(typed) > limit {
			result = append(result, "[TRUNCATED_ARRAY]")
		}
		return result
	case map[string]interface{}:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if len(keys) > maxEvidenceFields {
			keys = keys[:maxEvidenceFields]
		}
		result := make(map[string]interface{}, len(keys)+1)
		for _, key := range keys {
			result[key] = limitEvidenceValue(typed[key], depth+1)
		}
		if len(typed) > len(keys) {
			result["_truncated_fields"] = len(typed) - len(keys)
		}
		return result
	default:
		return value
	}
}

func redactEventData(data *llm.EventData, cfg agentconfig.RedactionConfig) {
	redactEventDataWith(data, newHostnameRedactor(cfg, data.Hostname))
}

func redactEventDataWith(data *llm.EventData, redactor *hostnameRedactor) {
	if redactor.cfg.StripHostnames {
		data.Hostname = "[REDACTED_HOSTNAME]"
	}
	data.Title = redactor.redactString(data.Title)
	data.Entity = redactor.redactEntity(data.Entity)
	data.Details, _ = redactEvidenceValue(data.Details, "", redactor).(map[string]interface{})
	data.Reasons = redactEvidenceValue(data.Reasons, "", redactor)
	data.References = redactEvidenceValue(data.References, "", redactor)
	if data.Investigation != nil {
		data.Investigation.Mission = redactor.redactString(data.Investigation.Mission)
		data.Investigation.Relationship = redactor.redactString(data.Investigation.Relationship)
		data.Investigation.ModelHypothesis = redactor.redactString(data.Investigation.ModelHypothesis)
		for index := range data.Investigation.Goals {
			goal := &data.Investigation.Goals[index]
			goal.Description = redactor.redactString(goal.Description)
			goal.SuccessCriteria = redactor.redactString(goal.SuccessCriteria)
		}
		for index, gap := range data.Investigation.EvidenceGaps {
			data.Investigation.EvidenceGaps[index] = redactor.redactString(gap)
		}
	}
	if data.Annotations != nil {
		for index := range data.Annotations.Tags {
			data.Annotations.Tags[index].Name = redactor.redactString(data.Annotations.Tags[index].Name)
			redactExistingProvenance(data.Annotations.Tags[index].Provenance, redactor)
		}
		for index := range data.Annotations.Comments {
			data.Annotations.Comments[index].Text = redactor.redactString(data.Annotations.Comments[index].Text)
			redactExistingProvenance(data.Annotations.Comments[index].Provenance, redactor)
		}
		if data.Annotations.CaseDisposition != nil {
			data.Annotations.CaseDisposition.Note = redactor.redactString(data.Annotations.CaseDisposition.Note)
		}
	}
}

// redactLLMRequest is the final boundary after lineage and discovery admission
// have been attached. Raw events, todos, and admission proofs stay local and
// unchanged. IDs remain intact so model claims can still be checked against
// the exact engine-owned evidence set.
func (e *Engine) redactLLMRequest(primary *llm.EventData, context []llm.EventData) {
	if e.config == nil || e.config.Safety.Redaction == (agentconfig.RedactionConfig{}) {
		return
	}
	redactor := newHostnameRedactor(e.config.Safety.Redaction, e.redactionHostnames()...)
	redactEventDataWith(primary, redactor)
	for index := range context {
		redactEventDataWith(&context[index], redactor)
	}
}

func (e *Engine) redactLLMText(value string) string {
	if e.config == nil || e.config.Safety.Redaction == (agentconfig.RedactionConfig{}) {
		return value
	}
	return newHostnameRedactor(e.config.Safety.Redaction, e.redactionHostnames()...).redactString(value)
}

func (e *Engine) redactionHostnames() []string {
	if e.config == nil || !e.config.Safety.Redaction.StripHostnames {
		return nil
	}
	seen := make(map[string]struct{})
	for _, event := range e.eventCache {
		if hostname := strings.ToLower(strings.TrimSpace(event.Hostname)); hostname != "" {
			seen[hostname] = struct{}{}
		}
	}
	hostnames := make([]string, 0, len(seen))
	for hostname := range seen {
		hostnames = append(hostnames, hostname)
	}
	// Replace longer names first so a short hostname cannot leave a suffix of
	// an observed FQDN behind.
	sort.Slice(hostnames, func(i, j int) bool {
		if len(hostnames[i]) != len(hostnames[j]) {
			return len(hostnames[i]) > len(hostnames[j])
		}
		return hostnames[i] < hostnames[j]
	})
	return hostnames
}

func redactExistingProvenance(provenance *llm.ExistingAnnotationProvenance, redactor *hostnameRedactor) {
	if provenance == nil {
		return
	}
	provenance.Relationship = redactor.redactString(provenance.Relationship)
	provenance.Reason = redactor.redactString(provenance.Reason)
}

func redactEvidenceValue(value interface{}, key string, redactor *hostnameRedactor) interface{} {
	cfg := redactor.cfg
	normalizedKey := strings.ToLower(key)
	if cfg.StripHostnames && (strings.Contains(normalizedKey, "hostname") || normalizedKey == "host" || normalizedKey == "computername") {
		return "[REDACTED_HOSTNAME]"
	}
	if cfg.StripUsernames && (strings.Contains(normalizedKey, "username") || normalizedKey == "user") {
		return "[REDACTED_USER]"
	}
	if cfg.StripPaths && (strings.Contains(normalizedKey, "path") || strings.Contains(normalizedKey, "directory")) {
		return "[REDACTED_PATH]"
	}
	switch typed := value.(type) {
	case string:
		return redactor.redactString(typed)
	case []interface{}:
		result := make([]interface{}, len(typed))
		for i := range typed {
			result[i] = redactEvidenceValue(typed[i], key, redactor)
		}
		return result
	case map[string]interface{}:
		result := make(map[string]interface{}, len(typed))
		for nestedKey, nestedValue := range typed {
			result[nestedKey] = redactEvidenceValue(nestedValue, nestedKey, redactor)
		}
		return result
	default:
		return value
	}
}

// redactionPass replaces the hostname pattern, if any, and then applies the
// configured user, path and IP replacements.
func redactionPass(value string, hostname *regexp.Regexp, cfg agentconfig.RedactionConfig) string {
	if hostname != nil {
		value = hostname.ReplaceAllString(value, "[REDACTED_HOSTNAME]")
	}
	if cfg.StripUsernames {
		value = windowsUserPattern.ReplaceAllString(value, `${1}[REDACTED_USER]`)
		value = unixUserPattern.ReplaceAllString(value, `${1}[REDACTED_USER]`)
	}
	if cfg.StripPaths {
		value = windowsPathPattern.ReplaceAllString(value, "[REDACTED_PATH]")
		value = unixPathPattern.ReplaceAllString(value, `${1}[REDACTED_PATH]`)
	}
	if cfg.StripIPs {
		value = ipv4Pattern.ReplaceAllString(value, "[REDACTED_IP]")
	}
	return value
}

// foldedRedactionPlaceholders lists all text a redaction pass inserts.
var foldedRedactionPlaceholders = []string{
	foldCase("[REDACTED_HOSTNAME]"), foldCase("[REDACTED_USER]"), foldCase("[REDACTED_PATH]"), foldCase("[REDACTED_IP]"),
}

// hostnameRedactor redacts strings for an ordered list of hostnames. Its
// result is that of one redactionPass per hostname, in order (one pass
// without a hostname when the list is empty). Each pass replaces its hostname
// case-insensitively before the user, path and IP replacements, so a later,
// shorter hostname also sees the placeholders that earlier passes inserted.
//
// Running every pass on every string costs one regexp pass per hostname and
// string, about 170,000 per model request at 500 observed hostnames. The
// redactor compiles a hostname pattern at most once and runs, after the first
// pass, only the passes whose hostname can occur in the string. The result is
// the same:
//   - the user, path and IP replacements are idempotent, so once a pass has
//     run, a pass whose hostname does not occur changes nothing;
//   - a pass keeps the text it does not replace and inserts only the fixed
//     placeholders, so a hostname can occur in a later string only if it
//     occurs in the original string, inside a placeholder, or across a
//     placeholder boundary, which needs a bracket in the hostname.
//
// One combined pattern for all hostnames would not be equivalent: it replaces
// the leftmost of two overlapping hostnames rather than the longer one, and it
// replaces an IP-shaped hostname that an earlier pass redacts as an IP. With
// many distinct hostnames it is also slower to match than the substring checks.
type hostnameRedactor struct {
	cfg       agentconfig.RedactionConfig
	hostnames []string
	folded    []string
	// inserted marks hostnames that can match text a pass inserted.
	inserted []bool
	patterns []*regexp.Regexp
}

func newHostnameRedactor(cfg agentconfig.RedactionConfig, hostnames ...string) *hostnameRedactor {
	redactor := &hostnameRedactor{cfg: cfg}
	if !cfg.StripHostnames {
		return redactor
	}
	for _, hostname := range hostnames {
		if hostname == "" {
			continue
		}
		folded := foldCase(hostname)
		inserted := strings.ContainsAny(hostname, "[]")
		for _, placeholder := range foldedRedactionPlaceholders {
			inserted = inserted || strings.Contains(placeholder, folded)
		}
		redactor.hostnames = append(redactor.hostnames, hostname)
		redactor.folded = append(redactor.folded, folded)
		redactor.inserted = append(redactor.inserted, inserted)
	}
	redactor.patterns = make([]*regexp.Regexp, len(redactor.hostnames))
	return redactor
}

func (r *hostnameRedactor) redactString(value string) string {
	return r.redact(value, false)
}

// redactEntity also replaces a value that looks like a path after a pass.
func (r *hostnameRedactor) redactEntity(value string) string {
	return r.redact(value, true)
}

func (r *hostnameRedactor) redact(value string, entity bool) string {
	pass := func(value string, hostname *regexp.Regexp) string {
		value = redactionPass(value, hostname, r.cfg)
		if entity && r.cfg.StripPaths && looksLikePath(value) {
			return "[REDACTED_PATH]"
		}
		return value
	}
	if len(r.hostnames) == 0 {
		return pass(value, nil)
	}
	folded := foldCase(value)
	for index := range r.hostnames {
		switch {
		case r.inserted[index] || strings.Contains(folded, r.folded[index]):
			value = pass(value, r.pattern(index))
		case index == 0:
			value = pass(value, nil)
		}
	}
	return value
}

func (r *hostnameRedactor) pattern(index int) *regexp.Regexp {
	if r.patterns[index] == nil {
		r.patterns[index] = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(r.hostnames[index]))
	}
	return r.patterns[index]
}

// foldCase maps every rune to the smallest rune it matches under Unicode
// simple case folding, the comparison regexp uses for (?i) literals. A (?i)
// hostname pattern therefore matches a text exactly when the folded hostname
// is a substring of the folded text. Invalid UTF-8 bytes become U+FFFD, as
// regexp decodes them.
func foldCase(value string) string {
	var builder strings.Builder
	builder.Grow(len(value))
	for _, r := range value {
		if r < utf8.RuneSelf {
			if 'a' <= r && r <= 'z' {
				r -= 'a' - 'A'
			}
			builder.WriteByte(byte(r))
			continue
		}
		least := r
		for folded := unicode.SimpleFold(r); folded != r; folded = unicode.SimpleFold(folded) {
			least = min(least, folded)
		}
		builder.WriteRune(least)
	}
	return builder.String()
}

func looksLikePath(value string) bool {
	return strings.Contains(value, "\\") || strings.HasPrefix(value, "/")
}

func encodedSize(value interface{}) int {
	data, _ := json.Marshal(value)
	return len(data)
}
