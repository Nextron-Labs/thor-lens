package server

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

const (
	aiCommentPrefix = "[AI agent] "

	caseLaneActionable  = "actionable"
	caseLaneNeedsReview = "needs_review"
	caseLaneAICleared   = "ai_cleared"
	caseLaneDismissed   = "dismissed"
	caseLaneOpen        = "open"

	// caseLaneReasonBenignHighScore is why Needs review holds an event whose
	// deciding AI verdict is benign: the event scores in THOR's Warning band
	// or higher, where only an analyst clears it.
	caseLaneReasonBenignHighScore = "benign_high_score"

	aiClearingConfidence = 0.7
)

type caseEventsSelection struct {
	AnnotationTypes []string
	Categories      []string
	Disposition     string
	Lane            string
	SortDirection   string
	// RunID, when set, keeps only the events that agent run assessed or
	// annotated (Agents, View in Case).
	RunID string
	// Search and MinScore narrow the lane's events as the Timeline's search
	// and minimum score do; the lane totals still count the whole lanes.
	Search   string
	MinScore float64
	// SortBy is "time" (the default) or "score".
	SortBy string
}

type caseEventsMembership struct {
	EventIDs         []string
	Dispositions     map[string]*storage.CaseDisposition
	Assessments      map[string][]storage.AIAssessment
	Lanes            map[string]string
	LaneReasons      map[string]string
	LaneCandidateIDs map[string][]string
}

type caseExportAnnotations struct {
	Comments    []storage.Comment
	Tags        []storage.Tag
	Bookmarks   []storage.Bookmark
	Assessments []storage.AIAssessment
}

type caseExportReport struct {
	CaseName    string
	FilterLabel string
	GeneratedAt string
	ItemCount   string
}

type caseExportDay struct {
	Label string
}

type caseExportEvent struct {
	Timestamp   string
	ObservedAt  string
	Clock       string
	Score       string
	ObjectType  string
	Title       string
	Entity      string
	TimeKind    string
	TimeBasis   string
	Hostname    string
	Module      string
	ScanID      string
	RecordKind  string
	SourceFile  string
	SourceLine  string
	EventID     string
	CaseLane    string
	Disposition string
	Comments    []caseExportComment
	Tags        []caseExportTag
	Bookmarks   []caseExportBookmark
	Assessments []caseExportAssessment
}

type caseExportComment struct {
	Category string
	Author   string
	Text     string
}

type caseExportTag struct {
	Category string
	Name     string
}

type caseExportBookmark struct {
	Category string
	Label    string
}

type caseExportAssessment struct {
	Verdict    string
	Confidence string
	Summary    string
	Scenario   string
	Model      string
	Evidence   string
}

func (h *APIHandler) parseCaseEventsSelection(r *http.Request) (caseEventsSelection, error) {
	annotationTypes := splitTrimmed(r.URL.Query().Get("types"), ",")
	if len(annotationTypes) == 0 {
		annotationTypes = []string{"assessment", "comment", "tag", "bookmark"}
	}
	for _, annotationType := range annotationTypes {
		if err := validateEnum(annotationType, "types", "assessment", "comment", "tag", "bookmark"); err != nil {
			return caseEventsSelection{}, err
		}
	}

	categories, err := parseAnnotationCategoriesQuery(r, "categories")
	if err != nil {
		return caseEventsSelection{}, err
	}
	if len(categories) == 0 {
		categories = []string{storage.AnnotationCategoryHuman, storage.AnnotationCategoryAgent}
	}
	dispositionQuery := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("disposition")))
	laneQuery := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("lane")))
	if dispositionQuery != "" && laneQuery != "" {
		return caseEventsSelection{}, fmt.Errorf("lane and disposition cannot be combined")
	}
	disposition := dispositionQuery
	if disposition == "" {
		disposition = storage.CaseDispositionActive
	}
	if err := validateEnum(
		disposition,
		"disposition",
		storage.CaseDispositionActive,
		storage.CaseDispositionDismissed,
	); err != nil {
		return caseEventsSelection{}, err
	}
	lane := laneQuery
	if lane != "" {
		if err := validateEnum(
			lane,
			"lane",
			caseLaneActionable,
			caseLaneNeedsReview,
			caseLaneAICleared,
			caseLaneDismissed,
		); err != nil {
			return caseEventsSelection{}, err
		}
	} else if disposition == storage.CaseDispositionDismissed {
		lane = caseLaneDismissed
	} else {
		// Legacy active requests intentionally keep the pre-lane open behavior:
		// actionable and needs-review items are returned together. The current UI
		// always sends an explicit lane.
		lane = caseLaneOpen
	}
	sortDirection := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sort_direction")))
	if sortDirection == "" {
		sortDirection = "desc"
	}
	if err := validateEnum(sortDirection, "sort_direction", "asc", "desc"); err != nil {
		return caseEventsSelection{}, err
	}
	sortBy := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sort_by")))
	if sortBy == "" {
		sortBy = "time"
	}
	if err := validateEnum(sortBy, "sort_by", "time", "score"); err != nil {
		return caseEventsSelection{}, err
	}
	minScore, err := parseScoreQuery(r, "min_score", 0)
	if err != nil {
		return caseEventsSelection{}, err
	}
	return caseEventsSelection{
		AnnotationTypes: annotationTypes,
		Categories:      categories,
		Disposition:     disposition,
		Lane:            lane,
		SortDirection:   sortDirection,
		RunID:           strings.TrimSpace(r.URL.Query().Get("run_id")),
		Search:          strings.TrimSpace(r.URL.Query().Get("q")),
		MinScore:        minScore,
		SortBy:          sortBy,
	}, nil
}

func (selection caseEventsSelection) selectedLane() string {
	if selection.Lane != "" {
		return selection.Lane
	}
	if selection.Disposition == storage.CaseDispositionDismissed {
		return caseLaneDismissed
	}
	return caseLaneOpen
}

func (selection caseEventsSelection) sortDescending() bool {
	// Keep newest-first as the default for internal callers that construct a
	// selection directly rather than parsing an HTTP request.
	return selection.SortDirection != "asc"
}

func (h *APIHandler) selectCaseEvents(selection caseEventsSelection) (*caseEventsMembership, error) {
	eventIDSet := make(map[string]struct{})
	annotationEventIDs, err := h.caseAnnotationEventIDs(selection.AnnotationTypes, selection.Categories)
	if err != nil {
		return nil, err
	}
	for _, eventID := range annotationEventIDs {
		eventIDSet[eventID] = struct{}{}
	}
	if caseSelectionIncludes(selection.AnnotationTypes, "assessment") &&
		caseSelectionIncludes(selection.Categories, storage.AnnotationCategoryAgent) {
		assessmentEventIDs, err := h.annotations.GetAIAssessedEventIDs()
		if err != nil {
			return nil, fmt.Errorf("load assessed case event IDs: %w", err)
		}
		for _, eventID := range assessmentEventIDs {
			eventIDSet[eventID] = struct{}{}
		}
	}
	// A run filter narrows the candidates before they are classified, so the
	// lane totals count the run's events only. Each event keeps the lane that
	// every run's assessments and the analyst's annotations give it.
	var runEventIDs map[string]struct{}
	if selection.RunID != "" {
		runEvents, err := h.annotations.GetAgentRunEvents(selection.RunID)
		if err != nil {
			return nil, fmt.Errorf("load agent run case event IDs: %w", err)
		}
		runEventIDs = stringSet(runEvents.CaseEventIDs())
		for eventID := range eventIDSet {
			if !hasStringSetValue(runEventIDs, eventID) {
				delete(eventIDSet, eventID)
			}
		}
	}

	humanEventIDs, err := h.caseAnnotationEventIDs(
		[]string{"comment", "tag", "bookmark"},
		[]string{storage.AnnotationCategoryHuman},
	)
	if err != nil {
		return nil, err
	}
	humanEventIDSet := stringSet(humanEventIDs)

	candidateIDs := make([]string, 0, len(eventIDSet))
	for eventID := range eventIDSet {
		candidateIDs = append(candidateIDs, eventID)
	}
	assessments, err := h.annotations.GetEffectiveAIAssessmentsBatch(candidateIDs)
	if err != nil {
		return nil, fmt.Errorf("load effective AI assessments: %w", err)
	}
	// A benign verdict clears only an event scored below THOR's Warning band,
	// so the lanes need the score of every assessed candidate.
	assessedIDs := make([]string, 0, len(assessments))
	for eventID := range assessments {
		assessedIDs = append(assessedIDs, eventID)
	}
	scores, err := h.query.EventScoresContext(context.Background(), assessedIDs)
	if err != nil {
		return nil, fmt.Errorf("load assessed case event scores: %w", err)
	}
	dispositions, err := h.annotations.GetCaseDispositions()
	if err != nil {
		return nil, fmt.Errorf("load case event dispositions: %w", err)
	}
	// A current decision is recorded in a comment that the cards show, so it
	// counts as an analyst comment for the type and origin filters, but not
	// for the lane rules: the decision itself places the event. A withdrawn
	// one only tells the rows which comments record decisions.
	if caseSelectionIncludes(selection.AnnotationTypes, "comment") &&
		caseSelectionIncludes(selection.Categories, storage.AnnotationCategoryHuman) {
		for eventID, disposition := range dispositions {
			if disposition.Status != storage.CaseDispositionActive &&
				(runEventIDs == nil || hasStringSetValue(runEventIDs, eventID)) {
				eventIDSet[eventID] = struct{}{}
			}
		}
	}

	eventIDs := make([]string, 0, len(eventIDSet))
	lanes := make(map[string]string, len(eventIDSet))
	laneReasons := make(map[string]string)
	laneCandidateIDs := map[string][]string{
		caseLaneActionable:  {},
		caseLaneNeedsReview: {},
		caseLaneAICleared:   {},
		caseLaneDismissed:   {},
	}
	selectedLane := selection.selectedLane()
	for eventID := range eventIDSet {
		// An event the timeline no longer has scores 0 here; it is neither
		// listed nor counted.
		lane, reason := classifyCaseLane(
			dispositions[eventID],
			hasStringSetValue(humanEventIDSet, eventID),
			assessments[eventID],
			scores[eventID],
		)
		lanes[eventID] = lane
		if reason != "" {
			laneReasons[eventID] = reason
		}
		laneCandidateIDs[lane] = append(laneCandidateIDs[lane], eventID)
		if lane == selectedLane || (selectedLane == caseLaneOpen &&
			(lane == caseLaneActionable || lane == caseLaneNeedsReview)) {
			eventIDs = append(eventIDs, eventID)
		}
	}
	return &caseEventsMembership{
		EventIDs:         eventIDs,
		Dispositions:     dispositions,
		Assessments:      assessments,
		Lanes:            lanes,
		LaneReasons:      laneReasons,
		LaneCandidateIDs: laneCandidateIDs,
	}, nil
}

func (h *APIHandler) caseAnnotationEventIDs(annotationTypes, categories []string) ([]string, error) {
	eventIDSet := make(map[string]struct{})
	for _, annotationType := range annotationTypes {
		var (
			eventIDs []string
			err      error
		)
		switch annotationType {
		case "comment":
			eventIDs, err = h.annotations.GetNotedEventIDsByCategories(categories)
		case "tag":
			eventIDs, err = h.annotations.GetTaggedEventIDsByCategories(categories)
		case "bookmark":
			eventIDs, err = h.annotations.GetBookmarkedEventIDsByCategories(categories)
		default:
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load %s case event IDs: %w", annotationType, err)
		}
		for _, eventID := range eventIDs {
			eventIDSet[eventID] = struct{}{}
		}
	}
	eventIDs := make([]string, 0, len(eventIDSet))
	for eventID := range eventIDSet {
		eventIDs = append(eventIDs, eventID)
	}
	return eventIDs, nil
}

func stringSet(values []string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}

func hasStringSetValue(values map[string]struct{}, value string) bool {
	_, exists := values[value]
	return exists
}

// classifyCaseLane places an event in a Case lane from the analyst's
// decision and annotations, its effective AI assessments and its THOR score.
// It also returns the reason when the lane holds the event for more than its
// verdicts.
func classifyCaseLane(
	disposition *storage.CaseDisposition,
	hasHumanAnnotation bool,
	assessments []storage.AIAssessment,
	score float64,
) (lane, reason string) {
	if disposition != nil && disposition.Status == storage.CaseDispositionDismissed {
		return caseLaneDismissed, ""
	}
	if disposition != nil && disposition.Status == storage.CaseDispositionConfirmed {
		return caseLaneActionable, ""
	}
	if hasHumanAnnotation {
		return caseLaneActionable, ""
	}
	if len(assessments) == 0 {
		return caseLaneNeedsReview, ""
	}

	// A harmful verdict outweighs every other verdict, however confident:
	// the most confident harmful assessment alone decides.
	hasHarmful := false
	harmfulConfidence := 0.0
	highestConfidence := 0.0
	for _, assessment := range assessments {
		switch assessment.Verdict {
		case storage.AIAssessmentVerdictMalicious, storage.AIAssessmentVerdictSuspicious:
			hasHarmful = true
			harmfulConfidence = max(harmfulConfidence, assessment.Confidence)
		}
		highestConfidence = max(highestConfidence, assessment.Confidence)
	}
	if hasHarmful {
		if harmfulConfidence >= aiClearingConfidence {
			return caseLaneActionable, ""
		}
		return caseLaneNeedsReview, ""
	}

	// Otherwise the most confident conclusion decides, and lower-confidence
	// disagreement does not strand it in Needs review. It clears the event
	// only when it is decisive and every equally confident one is benign.
	if highestConfidence < aiClearingConfidence {
		return caseLaneNeedsReview, ""
	}
	for _, assessment := range assessments {
		if assessment.Confidence == highestConfidence && assessment.Verdict != storage.AIAssessmentVerdictBenign {
			return caseLaneNeedsReview, ""
		}
	}
	// From THOR's Warning band up, a benign verdict is the model's opinion
	// and the event waits for the analyst.
	if score >= timeline.WarningScore {
		return caseLaneNeedsReview, caseLaneReasonBenignHighScore
	}
	return caseLaneAICleared, ""
}

// countExistingCaseLaneTotals counts the candidate events of each lane that
// still exist in the timeline: annotations can outlive their evidence, for
// example after a scan was removed. One query looks up the candidates of all
// lanes together and the totals are tallied here.
func (h *APIHandler) countExistingCaseLaneTotals(
	ctx context.Context,
	membership *caseEventsMembership,
) (map[string]int, error) {
	totals := map[string]int{
		caseLaneActionable:  0,
		caseLaneNeedsReview: 0,
		caseLaneAICleared:   0,
		caseLaneDismissed:   0,
	}
	if membership == nil {
		return totals, nil
	}
	var candidateIDs []string
	laneByEventID := make(map[string]string)
	for _, lane := range []string{
		caseLaneActionable,
		caseLaneNeedsReview,
		caseLaneAICleared,
		caseLaneDismissed,
	} {
		for _, eventID := range membership.LaneCandidateIDs[lane] {
			candidateIDs = append(candidateIDs, eventID)
			laneByEventID[eventID] = lane
		}
	}
	existing, err := h.query.ExistingEventIDsContext(ctx, candidateIDs)
	if err != nil {
		return nil, fmt.Errorf("count existing case events: %w", err)
	}
	for _, eventID := range existing {
		if lane, ok := laneByEventID[eventID]; ok {
			totals[lane]++
		}
	}
	return totals, nil
}

func (h *APIHandler) loadCaseEvents(
	ctx context.Context,
	eventIDs []string,
	dispositionsByEvent map[string]*storage.CaseDisposition,
	selection caseEventsSelection,
	limit int,
	offset int,
) (*storage.EventsResult, error) {
	result, err := h.searchCaseEvents(ctx, eventIDs, selection, limit, offset)
	if err != nil {
		return nil, err
	}
	if err := h.annotateCaseEvents(result.Events, dispositionsByEvent); err != nil {
		return nil, err
	}
	return result, nil
}

// searchCaseEvents returns a page of the events eventIDs names that match the
// selection's search and minimum score, in its order, without their
// annotations.
func (h *APIHandler) searchCaseEvents(
	ctx context.Context,
	eventIDs []string,
	selection caseEventsSelection,
	limit int,
	offset int,
) (*storage.EventsResult, error) {
	if len(eventIDs) == 0 {
		return &storage.EventsResult{
			Events:  []storage.EventRow{},
			Offset:  offset,
			HasMore: false,
		}, nil
	}

	// The search reads the lane's rows only: the event list's search scans the
	// text of the whole timeline.
	if selection.Search != "" {
		matched, err := h.query.SearchEventIDsContext(ctx, eventIDs, selection.Search)
		if err != nil {
			return nil, fmt.Errorf("search case events: %w", err)
		}
		if len(matched) == 0 {
			return &storage.EventsResult{Events: []storage.EventRow{}, Offset: offset}, nil
		}
		eventIDs = matched
	}
	sortBy := "timestamp"
	if selection.SortBy == "score" {
		sortBy = "score"
	}
	result, err := h.query.GetEventsContext(ctx, storage.EventsFilter{
		EventIDs:             eventIDs,
		MinScore:             selection.MinScore,
		SortBy:               sortBy,
		SortDescending:       selection.sortDescending(),
		NonChronologicalLast: true,
		Limit:                limit,
		Offset:               offset,
	})
	if err != nil {
		return nil, fmt.Errorf("search case events: %w", err)
	}
	return result, nil
}

func attachCaseMembershipSnapshot(result *storage.EventsResult, membership *caseEventsMembership) {
	if result == nil || membership == nil {
		return
	}
	for index := range result.Events {
		eventID := result.Events[index].EventID
		result.Events[index].CaseLane = membership.Lanes[eventID]
		result.Events[index].CaseLaneReason = membership.LaneReasons[eventID]
		if assessments := membership.Assessments[eventID]; len(assessments) > 0 {
			result.Events[index].AIAssessments = append([]storage.AIAssessment(nil), assessments...)
		}
	}
}

// annotateCaseEvents adds the tags, bookmarks and comments of events, read in
// one batch, and the case dispositions in dispositionsByEvent.
func (h *APIHandler) annotateCaseEvents(events []storage.EventRow, dispositionsByEvent map[string]*storage.CaseDisposition) error {
	pageEventIDs := make([]string, len(events))
	for i := range events {
		pageEventIDs[i] = events[i].EventID
	}
	annotationsByEvent, err := h.annotations.GetEventAnnotationsFullBatch(pageEventIDs)
	if err != nil {
		return fmt.Errorf("load case event annotations: %w", err)
	}
	for i := range events {
		if disposition := dispositionsByEvent[events[i].EventID]; disposition != nil {
			events[i].CaseDisposition = disposition
		}
		annotations := annotationsByEvent[events[i].EventID]
		if annotations == nil {
			continue
		}
		tagNames := make([]string, len(annotations.Tags))
		for j, tag := range annotations.Tags {
			tagNames[j] = tag.Name
		}
		events[i].Tags = tagNames
		events[i].TagDetails = annotations.Tags
		events[i].Bookmarked = annotations.Bookmarked
		events[i].BookmarkCategories = annotations.BookmarkCategories
		events[i].Bookmarks = annotations.Bookmarks
		events[i].CommentCount = annotations.CommentCount
		events[i].Comments = annotations.Comments
	}
	return nil
}

// caseExportPageSize is how many events the case export annotates, renders and
// sends at a time.
var caseExportPageSize = 500

// HandleCaseEventsExport downloads the complete filtered Case View as CSV or
// as a standalone, printable HTML report.
//
// It is served outside the request-wide query-generation lease
// (newCaseAPIHandler) and streams the export in pages of caseExportPageSize
// events:
//
//   - The lane membership, case dispositions and AI assessments are read once
//     from the annotations.
//   - The lane's events, in Case View order and with the columns the export
//     shows, are read in one query under one lease, which is released before
//     anything is written. The rows, their order and their columns are those
//     of that one generation: a live publication during the download adds no
//     row and changes none, and is in the next export.
//   - Page by page, the events' tags, comments and bookmarks are read and the
//     page is rendered and sent; a written page's rows are dropped. Memory
//     beyond the membership and the rows' columns is bounded by one page,
//     and a slow download holds up no publication.
//   - A failure after the answer has started aborts the connection, so the
//     browser reports a failed download instead of keeping a truncated file.
func (h *APIHandler) HandleCaseEventsExport(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if err := validateEnum(format, "format", "csv", "html"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	selection, err := h.parseCaseEventsSelection(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	expected, err := requestedDataVersion(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	membership, err := h.selectCaseEvents(selection)
	if err != nil {
		writeInternalError(w, r, "Failed to load case events", err)
		return
	}
	snapshot, lease, ok := h.acquireQuerySnapshot(w, r, expected)
	if !ok {
		return
	}
	result, err := h.searchCaseEvents(
		r.Context(),
		membership.EventIDs,
		selection,
		max(1, len(membership.EventIDs)),
		0,
	)
	lease.Release()
	if err != nil {
		if requestCancelled(w, r) {
			return
		}
		writeInternalError(w, r, "Failed to create case export", err)
		return
	}
	events := result.Events

	caseName := "case"
	if snapshot.meta != nil && strings.TrimSpace(snapshot.meta.CaseName) != "" {
		caseName = snapshot.meta.CaseName
	}
	generatedAt := time.Now().UTC()
	baseFilename := fmt.Sprintf(
		"%s-case-%s",
		sanitizeCaseExportFilename(caseName),
		generatedAt.Format("20060102-150405Z"),
	)
	var (
		writer      caseExportWriter
		contentType string
		filename    string
	)
	if format == "csv" {
		writer = newCaseCSVWriter(w, selection)
		contentType = "text/csv; charset=utf-8"
		filename = baseFilename + ".csv"
	} else {
		writer = newCaseHTMLWriter(w, caseName, selection, generatedAt)
		contentType = "text/html; charset=utf-8"
		filename = baseFilename + ".html"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set(dataVersionHeader, strconv.FormatUint(snapshot.generation, 10))
	w.WriteHeader(http.StatusOK)

	abort := func(what string, err error) {
		if r.Context().Err() == nil {
			logInternalError(r, what, err)
		}
		panic(http.ErrAbortHandler)
	}
	if err := writer.begin(len(events)); err != nil {
		abort("Failed to write case export", err)
	}
	for start := 0; start < len(events); start += caseExportPageSize {
		if err := r.Context().Err(); err != nil {
			abort("Case export cancelled", err)
		}
		page := events[start:min(start+caseExportPageSize, len(events))]
		if err := h.annotateCaseEvents(page, membership.Dispositions); err != nil {
			abort("Failed to load the annotations of a case export page", err)
		}
		attachCaseMembershipSnapshot(&storage.EventsResult{Events: page}, membership)
		if err := writer.writeEvents(page); err != nil {
			abort("Failed to write case export", err)
		}
		clear(page)
	}
	if err := writer.end(); err != nil {
		abort("Failed to write case export", err)
	}
}

func caseSelectionIncludes(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func filteredCaseAnnotations(event storage.EventRow, selection caseEventsSelection) caseExportAnnotations {
	annotations := caseExportAnnotations{}
	if caseSelectionIncludes(selection.AnnotationTypes, "comment") {
		for _, comment := range event.Comments {
			if caseSelectionIncludes(selection.Categories, comment.Category) {
				annotations.Comments = append(annotations.Comments, comment)
			}
		}
	}
	if caseSelectionIncludes(selection.AnnotationTypes, "tag") {
		for _, tag := range event.TagDetails {
			if caseSelectionIncludes(selection.Categories, tag.Category) {
				annotations.Tags = append(annotations.Tags, tag)
			}
		}
	}
	if caseSelectionIncludes(selection.AnnotationTypes, "bookmark") {
		for _, bookmark := range event.Bookmarks {
			if caseSelectionIncludes(selection.Categories, bookmark.Category) {
				annotations.Bookmarks = append(annotations.Bookmarks, bookmark)
			}
		}
	}
	if caseSelectionIncludes(selection.AnnotationTypes, "assessment") &&
		caseSelectionIncludes(selection.Categories, storage.AnnotationCategoryAgent) {
		annotations.Assessments = append(annotations.Assessments, event.AIAssessments...)
	}
	return annotations
}

func caseExportCommentText(comment storage.Comment) string {
	text := strings.TrimSpace(strings.TrimPrefix(comment.Comment, aiCommentPrefix))
	provenance := comment.Provenance
	if provenance == nil || provenance.GateVersion != storage.AnnotationGateScoreShadowV1 ||
		provenance.SeedEventID == "" || provenance.ParentEventID == "" ||
		provenance.RelationType == "" || len(provenance.EvidenceEventIDs) == 0 {
		return text
	}

	legacyPrefix := fmt.Sprintf(
		"Correlated with seed %s via %s; parent %s; evidence %s.",
		provenance.SeedEventID,
		provenance.RelationType,
		provenance.ParentEventID,
		strings.Join(provenance.EvidenceEventIDs, ", "),
	)
	text = strings.TrimSpace(strings.TrimPrefix(text, legacyPrefix))

	// Some older model comments repeated structured lineage after the engine's
	// deterministic prefix. Keep that history intact in SQLite, but render the
	// known identifiers as human roles in analyst-facing exports.
	replacements := make([]string, 0, 2*(len(provenance.EvidenceEventIDs)+4))
	if comment.EventID != "" {
		replacements = append(replacements, comment.EventID, "this event")
	}
	replacements = append(replacements, provenance.SeedEventID, "the related event")
	if provenance.ParentEventID != provenance.SeedEventID {
		replacements = append(replacements, provenance.ParentEventID, "the preceding related event")
	}
	for _, eventID := range provenance.EvidenceEventIDs {
		if eventID != comment.EventID && eventID != provenance.SeedEventID && eventID != provenance.ParentEventID {
			replacements = append(replacements, eventID, "a supporting event")
		}
	}
	if provenance.RelationType != "" {
		replacements = append(replacements, provenance.RelationType, strings.ReplaceAll(provenance.RelationType, "_", " "))
	}
	text = strings.NewReplacer(replacements...).Replace(text)
	for _, legacyModelPrefix := range []string{
		"Score-shadow child verified against seed the related event:",
		"Score-shadow child verified against the related event:",
	} {
		if len(text) >= len(legacyModelPrefix) && strings.EqualFold(text[:len(legacyModelPrefix)], legacyModelPrefix) {
			text = strings.TrimSpace(text[len(legacyModelPrefix):])
			if len(text) > 0 && text[0] >= 'a' && text[0] <= 'z' {
				text = strings.ToUpper(text[:1]) + text[1:]
			}
			break
		}
	}
	return text
}

func annotationCategoryLabel(category string) string {
	if category == storage.AnnotationCategoryAgent {
		return "AI Worker"
	}
	return "Analyst"
}

func joinCaseComments(comments []storage.Comment, category string) string {
	values := make([]string, 0, len(comments))
	for _, comment := range comments {
		if comment.Category == category {
			values = append(values, caseExportCommentText(comment))
		}
	}
	return strings.Join(values, " | ")
}

func joinCaseTags(tags []storage.Tag, category string) string {
	values := make([]string, 0, len(tags))
	for _, tag := range tags {
		if tag.Category == category {
			values = append(values, tag.Name)
		}
	}
	return strings.Join(values, " | ")
}

func joinCaseBookmarks(bookmarks []storage.Bookmark, category string) string {
	values := make([]string, 0, len(bookmarks))
	for _, bookmark := range bookmarks {
		if bookmark.Category != category {
			continue
		}
		label := bookmark.Label
		if label == "" {
			label = "Bookmarked"
		}
		values = append(values, label)
	}
	return strings.Join(values, " | ")
}

func joinCaseAssessmentVerdicts(assessments []storage.AIAssessment) string {
	values := make([]string, 0, len(assessments))
	for _, assessment := range assessments {
		values = append(values, assessment.Verdict)
	}
	return strings.Join(values, " | ")
}

func joinCaseAssessmentConfidences(assessments []storage.AIAssessment) string {
	values := make([]string, 0, len(assessments))
	for _, assessment := range assessments {
		values = append(values, strconv.FormatFloat(assessment.Confidence, 'f', 2, 64))
	}
	return strings.Join(values, " | ")
}

func joinCaseAssessmentSummaries(assessments []storage.AIAssessment) string {
	values := make([]string, 0, len(assessments))
	for _, assessment := range assessments {
		values = append(values, assessment.Summary)
	}
	return strings.Join(values, " | ")
}

func joinCaseAssessmentEvidence(assessments []storage.AIAssessment) string {
	values := make([]string, 0, len(assessments))
	for _, assessment := range assessments {
		values = append(values, strings.Join(assessment.EvidenceEventIDs, ", "))
	}
	return strings.Join(values, " | ")
}

func caseEventHasTime(event storage.EventRow) bool {
	return event.TimeKind != "UNTIMED" && event.TsPrecision != "none" && event.Ts.Year() > 1601
}

func caseEventTimestamp(event storage.EventRow) string {
	if !caseEventHasTime(event) {
		return ""
	}
	return event.Ts.UTC().Format(time.RFC3339Nano)
}

func caseEventObservedAt(event storage.EventRow) string {
	if event.ObservedAt == nil || event.ObservedAt.IsZero() {
		return ""
	}
	return event.ObservedAt.UTC().Format(time.RFC3339Nano)
}

func caseEventSourceLine(event storage.EventRow) string {
	if event.SourceLine <= 0 {
		return ""
	}
	return strconv.FormatInt(event.SourceLine, 10)
}

var caseCSVHeader = []string{
	"Timestamp (UTC)", "Time Kind", "Score", "Object Type", "Title", "Entity",
	"Hostname", "Event ID", "Human Comments", "AI Comments", "Human Tags", "AI Tags",
	"Human Bookmarks", "AI Bookmarks", "Observed At (UTC)", "Time Basis", "Record Kind",
	"Module", "Scan ID", "Source File", "Source Line", "Case Lane", "AI Verdict",
	"AI Confidence", "AI Assessment Summary", "AI Evidence References", "Human Disposition",
}

// caseCSVNumberColumns are the columns the export formats from numbers
// itself. They hold only digits, a sign, a decimal point and separators, so
// they are written as they are: a negative score stays a number.
var caseCSVNumberColumns = map[string]bool{"Score": true, "Source Line": true, "AI Confidence": true}

// spreadsheetTextCell returns a text cell that a spreadsheet would read as a
// formula, one that starts with =, +, -, @, a tab or a carriage return, with a
// leading apostrophe, so it opens as the text it is.
func spreadsheetTextCell(value string) string {
	if value != "" && strings.IndexByte("=+-@\t\r", value[0]) >= 0 {
		return "'" + value
	}
	return value
}

// caseExportWriter writes a case export a page of events at a time: begin,
// then writeEvents for each page in order, then end.
type caseExportWriter interface {
	begin(itemCount int) error
	writeEvents(events []storage.EventRow) error
	end() error
}

// writeCaseExport writes events as a whole export, in one page.
func writeCaseExport(writer caseExportWriter, events []storage.EventRow) error {
	if err := writer.begin(len(events)); err != nil {
		return err
	}
	if err := writer.writeEvents(events); err != nil {
		return err
	}
	return writer.end()
}

// caseCSVWriter writes the CSV case export.
type caseCSVWriter struct {
	out       io.Writer
	csv       *csv.Writer
	selection caseEventsSelection
}

func newCaseCSVWriter(out io.Writer, selection caseEventsSelection) *caseCSVWriter {
	return &caseCSVWriter{out: out, csv: csv.NewWriter(out), selection: selection}
}

func buildCaseCSV(events []storage.EventRow, selection caseEventsSelection) ([]byte, error) {
	var buffer bytes.Buffer
	if err := writeCaseExport(newCaseCSVWriter(&buffer, selection), events); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// begin writes the byte order mark and the header row.
func (c *caseCSVWriter) begin(int) error {
	if _, err := io.WriteString(c.out, "\xEF\xBB\xBF"); err != nil {
		return err
	}
	return c.csv.Write(caseCSVHeader)
}

// writeEvents writes the rows of events.
func (c *caseCSVWriter) writeEvents(events []storage.EventRow) error {
	for _, event := range events {
		annotations := filteredCaseAnnotations(event, c.selection)
		record := []string{
			caseEventTimestamp(event),
			event.TimeKind,
			strconv.FormatFloat(event.Score, 'f', -1, 64),
			event.ObjectType,
			event.Title,
			event.Entity,
			event.Hostname,
			event.EventID,
			joinCaseComments(annotations.Comments, storage.AnnotationCategoryHuman),
			joinCaseComments(annotations.Comments, storage.AnnotationCategoryAgent),
			joinCaseTags(annotations.Tags, storage.AnnotationCategoryHuman),
			joinCaseTags(annotations.Tags, storage.AnnotationCategoryAgent),
			joinCaseBookmarks(annotations.Bookmarks, storage.AnnotationCategoryHuman),
			joinCaseBookmarks(annotations.Bookmarks, storage.AnnotationCategoryAgent),
			caseEventObservedAt(event),
			event.TimeBasis,
			event.RecordKind,
			event.Module,
			event.ScanID,
			event.SourceFile,
			caseEventSourceLine(event),
			event.CaseLane,
			joinCaseAssessmentVerdicts(annotations.Assessments),
			joinCaseAssessmentConfidences(annotations.Assessments),
			joinCaseAssessmentSummaries(annotations.Assessments),
			joinCaseAssessmentEvidence(annotations.Assessments),
			event.CaseDisposition.Label(),
		}
		// Evidence, annotations and AI text can start like a formula.
		for i, heading := range caseCSVHeader {
			if !caseCSVNumberColumns[heading] {
				record[i] = spreadsheetTextCell(record[i])
			}
		}
		if err := c.csv.Write(record); err != nil {
			return err
		}
	}
	c.csv.Flush()
	return c.csv.Error()
}

func (c *caseCSVWriter) end() error {
	c.csv.Flush()
	return c.csv.Error()
}

func caseExportFilterLabel(selection caseEventsSelection) string {
	typeLabel := "All annotations"
	if len(selection.AnnotationTypes) == 1 {
		switch selection.AnnotationTypes[0] {
		case "assessment":
			typeLabel = "AI assessments"
		case "comment":
			typeLabel = "Comments"
		case "tag":
			typeLabel = "Tags"
		case "bookmark":
			typeLabel = "Bookmarks"
		}
	}
	categoryLabels := make([]string, 0, len(selection.Categories))
	for _, category := range selection.Categories {
		categoryLabels = append(categoryLabels, annotationCategoryLabel(category))
	}
	laneLabel := strings.ReplaceAll(selection.selectedLane(), "_", " ")
	label := typeLabel + " · " + strings.Join(categoryLabels, " + ") + " · " + laneLabel
	if selection.RunID != "" {
		label += " · agent run " + selection.RunID
	}
	if selection.Search != "" {
		label += fmt.Sprintf(" · search %q", selection.Search)
	}
	if selection.MinScore > 0 {
		label += fmt.Sprintf(" · score %g or higher", selection.MinScore)
	}
	if selection.SortBy == "score" {
		label += " · by score"
	}
	return label
}

// caseHTMLWriter writes the HTML case report. Each part of the report is a
// template of caseExportHTMLTemplate, executed in turn: "head", a "day"
// heading before each new day, an "event" for each event ("empty" when there
// is none) and "foot". Every part starts and ends between elements, so
// html/template escapes each value as it did when the report was one
// template.
type caseHTMLWriter struct {
	out       io.Writer
	report    caseExportReport
	selection caseEventsSelection
	day       string // the day heading written last
	events    int    // the events written so far
}

func newCaseHTMLWriter(out io.Writer, caseName string, selection caseEventsSelection, generatedAt time.Time) *caseHTMLWriter {
	return &caseHTMLWriter{out: out, selection: selection, report: caseExportReport{
		CaseName:    caseName,
		FilterLabel: caseExportFilterLabel(selection),
		GeneratedAt: generatedAt.Format("2006-01-02 15:04:05 UTC"),
	}}
}

func buildCaseHTML(
	caseName string,
	events []storage.EventRow,
	selection caseEventsSelection,
	generatedAt time.Time,
) ([]byte, error) {
	var buffer bytes.Buffer
	if err := writeCaseExport(newCaseHTMLWriter(&buffer, caseName, selection, generatedAt), events); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func (c *caseHTMLWriter) begin(itemCount int) error {
	c.report.ItemCount = strconv.Itoa(itemCount)
	return caseExportHTMLTemplate.ExecuteTemplate(c.out, "head", c.report)
}

// writeEvents writes events, each after the heading of its day when that
// changes.
func (c *caseHTMLWriter) writeEvents(events []storage.EventRow) error {
	for _, event := range events {
		dayLabel := "UNTIMED EVIDENCE"
		clock := "Untimed"
		timestamp := "Untimed"
		if caseEventHasTime(event) {
			dayLabel = strings.ToUpper(event.Ts.UTC().Format("02 Jan 2006"))
			clock = event.Ts.UTC().Format("15:04")
			timestamp = event.Ts.UTC().Format("2006-01-02 15:04:05 UTC")
		}
		if c.events == 0 || c.day != dayLabel {
			if err := caseExportHTMLTemplate.ExecuteTemplate(c.out, "day", caseExportDay{Label: dayLabel}); err != nil {
				return err
			}
			c.day = dayLabel
		}
		annotations := filteredCaseAnnotations(event, c.selection)
		reportEvent := caseExportEvent{
			Timestamp:  timestamp,
			ObservedAt: caseEventObservedAt(event),
			Clock:      clock,
			ObjectType: event.ObjectType,
			Title:      event.Title,
			Entity:     event.Entity,
			TimeKind:   event.TimeKind,
			TimeBasis:  event.TimeBasis,
			Hostname:   event.Hostname,
			Module:     event.Module,
			ScanID:     event.ScanID,
			RecordKind: event.RecordKind,
			SourceFile: event.SourceFile,
			EventID:    event.EventID,
			CaseLane:   event.CaseLane,
		}
		reportEvent.Disposition = event.CaseDisposition.Label()
		if event.SourceLine > 0 {
			reportEvent.SourceLine = strconv.FormatInt(event.SourceLine, 10)
		}
		if event.Score > 0 {
			reportEvent.Score = strconv.FormatFloat(event.Score, 'f', 0, 64)
		}
		for _, comment := range annotations.Comments {
			reportEvent.Comments = append(reportEvent.Comments, caseExportComment{
				Category: comment.Category,
				Author:   annotationCategoryLabel(comment.Category),
				Text:     caseExportCommentText(comment),
			})
		}
		for _, tag := range annotations.Tags {
			reportEvent.Tags = append(reportEvent.Tags, caseExportTag{Category: tag.Category, Name: tag.Name})
		}
		for _, bookmark := range annotations.Bookmarks {
			label := bookmark.Label
			if label == "" {
				label = "Bookmarked by " + annotationCategoryLabel(bookmark.Category)
			}
			reportEvent.Bookmarks = append(reportEvent.Bookmarks, caseExportBookmark{
				Category: bookmark.Category,
				Label:    label,
			})
		}
		for _, assessment := range annotations.Assessments {
			scenarioLabel := assessment.ScenarioID
			if assessment.ScenarioVersion != "" {
				scenarioLabel += " @ " + assessment.ScenarioVersion
			}
			modelLabel := assessment.Model
			if assessment.Provider != "" {
				if modelLabel != "" {
					modelLabel = assessment.Provider + " / " + modelLabel
				} else {
					modelLabel = assessment.Provider
				}
			}
			reportEvent.Assessments = append(reportEvent.Assessments, caseExportAssessment{
				Verdict:    assessment.Verdict,
				Confidence: strconv.FormatFloat(assessment.Confidence, 'f', 2, 64),
				Summary:    assessment.Summary,
				Scenario:   scenarioLabel,
				Model:      modelLabel,
				Evidence:   strings.Join(assessment.EvidenceEventIDs, ", "),
			})
		}
		if err := caseExportHTMLTemplate.ExecuteTemplate(c.out, "event", reportEvent); err != nil {
			return err
		}
		c.events++
	}
	return nil
}

func (c *caseHTMLWriter) end() error {
	if c.events == 0 {
		if err := caseExportHTMLTemplate.ExecuteTemplate(c.out, "empty", nil); err != nil {
			return err
		}
	}
	return caseExportHTMLTemplate.ExecuteTemplate(c.out, "foot", nil)
}

func sanitizeCaseExportFilename(value string) string {
	var builder strings.Builder
	for _, char := range strings.TrimSpace(value) {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9', char == '.', char == '_', char == '-':
			builder.WriteRune(char)
		default:
			if builder.Len() > 0 && !strings.HasSuffix(builder.String(), "-") {
				builder.WriteByte('-')
			}
		}
	}
	result := strings.Trim(builder.String(), "-")
	if result == "" {
		return "case"
	}
	return result
}

var caseExportHTMLTemplate = template.Must(template.New("case-report").Parse(`{{define "head"}}<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.CaseName}} · Case Report</title>
<style>
:root{color-scheme:dark;--bg:#0d1316;--panel:#151d21;--line:#2a3b43;--text:#edf3f5;--muted:#9aa8ae;--human:#77e55b;--agent:#38cff5;--gold:#ffc928}*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:14px/1.5 system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}main{max-width:1040px;margin:0 auto;padding:44px 28px 72px}header{border-bottom:1px solid var(--line);padding-bottom:24px;margin-bottom:34px}.eyebrow{color:var(--agent);font-size:12px;font-weight:750;letter-spacing:.14em;text-transform:uppercase}h1{margin:7px 0 12px;font-size:32px;line-height:1.15}.report-meta{display:flex;flex-wrap:wrap;gap:10px 24px;color:var(--muted)}.day{position:relative;margin:32px 0 14px 156px;font-size:14px;letter-spacing:.08em;text-transform:uppercase}.day:after{content:"";position:absolute;left:0;right:0;bottom:-7px;height:1px;background:var(--line)}.event{display:grid;grid-template-columns:116px 1fr;gap:20px;position:relative;padding-bottom:16px}.event:before{content:"";position:absolute;left:125px;top:0;bottom:0;width:1px;background:#176d84}.event:after{content:"";position:absolute;left:121px;top:25px;width:9px;height:9px;border-radius:50%;background:var(--agent);box-shadow:0 0 10px #38cff580}.event-time{padding-top:16px;color:var(--muted);font:12px ui-monospace,SFMono-Regular,Consolas,monospace;text-align:right}.event-card{margin-left:12px;border:1px solid var(--line);border-left:3px solid var(--agent);border-radius:5px;background:var(--panel);overflow:hidden;break-inside:avoid}.event-header{display:flex;align-items:center;gap:10px;padding:12px 14px;border-bottom:1px solid var(--line)}h3{margin:0;font-size:16px;overflow-wrap:anywhere}.score{min-width:34px;padding:3px 8px;border-radius:999px;color:#111;background:var(--gold);font-weight:800;text-align:center}.object-type{padding:2px 7px;border:1px solid var(--agent);border-radius:999px;color:var(--agent);font-size:10px;font-weight:750;letter-spacing:.04em;text-transform:uppercase}.event-meta{display:flex;flex-wrap:wrap;gap:6px 18px;padding:9px 14px 0;color:var(--muted);font-size:11px}.entity{padding:8px 14px 2px;color:#c6d1d5;font:11px ui-monospace,SFMono-Regular,Consolas,monospace;overflow-wrap:anywhere}.annotations{display:grid;gap:8px;padding:12px 14px 14px}.assessment{padding:10px 12px;border-left:3px solid var(--agent);background:#102c34}.assessment-head{display:flex;gap:12px;color:var(--agent);font-size:11px;font-weight:800;text-transform:uppercase}.assessment-meta{margin-top:4px;color:var(--muted);font-size:10px}.comment{padding:10px 12px;border-left:3px solid;white-space:pre-wrap;overflow-wrap:anywhere}.comment.human{border-color:var(--human);background:#15301c}.comment.agent{border-color:var(--agent);background:#102c34}.annotation-author{margin-bottom:4px;font-size:11px;font-weight:800}.human .annotation-author,.bookmark.human{color:var(--human)}.agent .annotation-author,.bookmark.agent{color:var(--agent)}.tags{display:flex;flex-wrap:wrap;gap:6px}.tag{padding:2px 7px;border-radius:999px;font-size:10px;font-weight:750;text-transform:uppercase}.tag.human{color:var(--human);background:#203d25}.tag.agent{color:var(--agent);background:#153640}.bookmark{font-size:11px;font-weight:700}.empty{margin:60px 0;color:var(--muted);text-align:center}footer{margin:36px 0 0 156px;padding-top:14px;border-top:1px solid var(--line);color:var(--muted);font-size:11px}@media(max-width:700px){main{padding:24px 14px}.day{margin-left:0}.event{grid-template-columns:1fr;gap:4px}.event:before,.event:after{display:none}.event-time{text-align:left}.event-card{margin-left:0}footer{margin-left:0}}@media print{:root{color-scheme:light;--bg:#fff;--panel:#fff;--line:#cdd5d8;--text:#111;--muted:#566268}body{print-color-adjust:exact;-webkit-print-color-adjust:exact}main{max-width:none;padding:20px}}
</style></head>
<body><main><header><div class="eyebrow">THOR Lens · Case Report</div><h1>{{.CaseName}}</h1><div class="report-meta"><span><strong>{{.ItemCount}}</strong> case items</span><span>{{.FilterLabel}}</span><span>Generated {{.GeneratedAt}}</span></div></header>
{{end}}{{define "day"}}<h2 class="day">{{.Label}}</h2>{{end}}{{define "event"}}<article class="event"><div class="event-time">{{.Clock}}</div><div class="event-card"><div class="event-header">{{if .Score}}<span class="score">{{.Score}}</span>{{end}}<span class="object-type">{{.ObjectType}}</span><h3>{{if .Title}}{{.Title}}{{else}}{{.Entity}}{{end}}</h3></div><div class="event-meta"><span><strong>Timestamp:</strong> {{.Timestamp}}</span><span><strong>Lane:</strong> {{.CaseLane}}</span>{{if .Disposition}}<span><strong>Disposition:</strong> {{.Disposition}}</span>{{end}}<span><strong>Time kind:</strong> {{.TimeKind}}</span>{{if .TimeBasis}}<span><strong>Time basis:</strong> {{.TimeBasis}}</span>{{end}}{{if .ObservedAt}}<span><strong>Observed:</strong> {{.ObservedAt}}</span>{{end}}{{if .RecordKind}}<span><strong>Record kind:</strong> {{.RecordKind}}</span>{{end}}{{if .Module}}<span><strong>Module:</strong> {{.Module}}</span>{{end}}{{if .ScanID}}<span><strong>Scan ID:</strong> {{.ScanID}}</span>{{end}}{{if .Hostname}}<span><strong>Host:</strong> {{.Hostname}}</span>{{end}}{{if .SourceFile}}<span><strong>Source:</strong> {{.SourceFile}}{{if .SourceLine}}:{{.SourceLine}}{{end}}</span>{{end}}<span><strong>Event ID:</strong> {{.EventID}}</span></div>{{if .Entity}}<div class="entity">{{.Entity}}</div>{{end}}<div class="annotations">{{range .Assessments}}<div class="assessment"><div class="assessment-head"><span>{{.Verdict}}</span><span>{{.Confidence}}</span></div><div>{{.Summary}}</div><div class="assessment-meta">{{if .Scenario}}Scenario {{.Scenario}}{{end}}{{if .Model}} · Model {{.Model}}{{end}}{{if .Evidence}} · Evidence {{.Evidence}}{{end}}</div></div>{{end}}{{range .Comments}}<div class="comment {{.Category}}"><div class="annotation-author">{{.Author}}</div><div>{{.Text}}</div></div>{{end}}{{if .Tags}}<div class="tags">{{range .Tags}}<span class="tag {{.Category}}">{{.Name}}</span>{{end}}</div>{{end}}{{range .Bookmarks}}<div class="bookmark {{.Category}}">★ {{.Label}}</div>{{end}}</div></div></article>{{end}}{{define "empty"}}<div class="empty">No case items matched the selected filters.</div>{{end}}{{define "foot"}}
<footer>Generated by THOR Lens. Times are shown in UTC.</footer></main></body></html>{{end}}`))
