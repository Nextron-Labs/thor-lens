package server

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

const aiCommentPrefix = "[AI agent] "

type caseEventsSelection struct {
	AnnotationTypes []string
	Categories      []string
	Disposition     string
	SortDirection   string
}

type caseEventsMembership struct {
	EventIDs              []string
	DismissedCandidateIDs []string
	Dispositions          map[string]*storage.CaseDisposition
}

type caseExportAnnotations struct {
	Comments  []storage.Comment
	Tags      []storage.Tag
	Bookmarks []storage.Bookmark
}

type caseExportReport struct {
	CaseName    string
	FilterLabel string
	GeneratedAt string
	ItemCount   string
	Days        []caseExportDay
}

type caseExportDay struct {
	Label  string
	Events []caseExportEvent
}

type caseExportEvent struct {
	Timestamp  string
	Clock      string
	Score      string
	ObjectType string
	Title      string
	Entity     string
	TimeKind   string
	Hostname   string
	EventID    string
	Comments   []caseExportComment
	Tags       []caseExportTag
	Bookmarks  []caseExportBookmark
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

func (h *APIHandler) parseCaseEventsSelection(r *http.Request) (caseEventsSelection, error) {
	annotationTypes := splitTrimmed(r.URL.Query().Get("types"), ",")
	if len(annotationTypes) == 0 {
		annotationTypes = []string{"comment", "tag", "bookmark"}
	}
	for _, annotationType := range annotationTypes {
		if err := validateEnum(annotationType, "types", "comment", "tag", "bookmark"); err != nil {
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
	disposition := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("disposition")))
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
	sortDirection := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sort_direction")))
	if sortDirection == "" {
		sortDirection = "desc"
	}
	if err := validateEnum(sortDirection, "sort_direction", "asc", "desc"); err != nil {
		return caseEventsSelection{}, err
	}
	return caseEventsSelection{
		AnnotationTypes: annotationTypes,
		Categories:      categories,
		Disposition:     disposition,
		SortDirection:   sortDirection,
	}, nil
}

func (selection caseEventsSelection) sortDescending() bool {
	// Keep newest-first as the default for internal callers that construct a
	// selection directly rather than parsing an HTTP request.
	return selection.SortDirection != "asc"
}

func (h *APIHandler) selectCaseEvents(selection caseEventsSelection) (*caseEventsMembership, error) {
	eventIDSet := make(map[string]struct{})
	for _, annotationType := range selection.AnnotationTypes {
		var (
			eventIDs []string
			err      error
		)
		switch annotationType {
		case "comment":
			eventIDs, err = h.annotations.GetCommentedEventIDsByCategories(selection.Categories)
		case "tag":
			eventIDs, err = h.annotations.GetTaggedEventIDsByCategories(selection.Categories)
		case "bookmark":
			eventIDs, err = h.annotations.GetBookmarkedEventIDsByCategories(selection.Categories)
		}
		if err != nil {
			return nil, fmt.Errorf("load %s case event IDs: %w", annotationType, err)
		}
		for _, eventID := range eventIDs {
			eventIDSet[eventID] = struct{}{}
		}
	}

	dispositions, err := h.annotations.GetDismissedCaseDispositions()
	if err != nil {
		return nil, fmt.Errorf("load dismissed case event dispositions: %w", err)
	}

	eventIDs := make([]string, 0, len(eventIDSet))
	dismissedCandidateIDs := make([]string, 0, len(dispositions))
	for eventID := range eventIDSet {
		_, isDismissed := dispositions[eventID]
		if isDismissed {
			dismissedCandidateIDs = append(dismissedCandidateIDs, eventID)
		}
		if selection.Disposition == storage.CaseDispositionDismissed {
			if isDismissed {
				eventIDs = append(eventIDs, eventID)
			}
			continue
		}
		if !isDismissed {
			eventIDs = append(eventIDs, eventID)
		}
	}
	return &caseEventsMembership{
		EventIDs:              eventIDs,
		DismissedCandidateIDs: dismissedCandidateIDs,
		Dispositions:          dispositions,
	}, nil
}

func (h *APIHandler) countExistingCaseEvents(ctx context.Context, eventIDs []string) (int, error) {
	if len(eventIDs) == 0 {
		return 0, nil
	}
	result, err := h.query.GetEventsContext(ctx, storage.EventsFilter{
		EventIDs: eventIDs,
		Limit:    1,
	})
	if err != nil {
		return 0, fmt.Errorf("count existing dismissed case events: %w", err)
	}
	return int(result.Total), nil
}

func (h *APIHandler) loadCaseEvents(
	ctx context.Context,
	eventIDs []string,
	dispositionsByEvent map[string]*storage.CaseDisposition,
	sortDescending bool,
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

	result, err := h.query.GetEventsContext(ctx, storage.EventsFilter{
		EventIDs:             eventIDs,
		SortBy:               "timestamp",
		SortDescending:       sortDescending,
		NonChronologicalLast: true,
		Limit:                limit,
		Offset:               offset,
	})
	if err != nil {
		return nil, fmt.Errorf("search case events: %w", err)
	}

	pageEventIDs := make([]string, len(result.Events))
	for i := range result.Events {
		pageEventIDs[i] = result.Events[i].EventID
	}
	annotationsByEvent, err := h.annotations.GetEventAnnotationsFullBatch(pageEventIDs)
	if err != nil {
		return nil, fmt.Errorf("load case event annotations: %w", err)
	}
	for i := range result.Events {
		disposition := dispositionsByEvent[result.Events[i].EventID]
		if disposition != nil && disposition.Status == storage.CaseDispositionDismissed {
			result.Events[i].CaseDisposition = disposition
		}
		annotations := annotationsByEvent[result.Events[i].EventID]
		if annotations == nil {
			continue
		}
		tagNames := make([]string, len(annotations.Tags))
		for j, tag := range annotations.Tags {
			tagNames[j] = tag.Name
		}
		result.Events[i].Tags = tagNames
		result.Events[i].TagDetails = annotations.Tags
		result.Events[i].Bookmarked = annotations.Bookmarked
		result.Events[i].BookmarkCategories = annotations.BookmarkCategories
		result.Events[i].Bookmarks = annotations.Bookmarks
		result.Events[i].CommentCount = annotations.CommentCount
		result.Events[i].Comments = annotations.Comments
	}
	return result, nil
}

// HandleCaseEventsExport downloads the complete filtered Case View as CSV or
// as a standalone, printable HTML report.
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
	membership, err := h.selectCaseEvents(selection)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to load case events")
		return
	}
	result, err := h.loadCaseEvents(
		r.Context(),
		membership.EventIDs,
		membership.Dispositions,
		selection.sortDescending(),
		max(1, len(membership.EventIDs)),
		0,
	)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		writeError(w, http.StatusInternalServerError, "Failed to create case export")
		return
	}

	caseName := "case"
	if h.meta != nil && strings.TrimSpace(h.meta.CaseName) != "" {
		caseName = h.meta.CaseName
	}
	generatedAt := time.Now().UTC()
	baseFilename := fmt.Sprintf(
		"%s-case-%s",
		sanitizeCaseExportFilename(caseName),
		generatedAt.Format("20060102-150405Z"),
	)

	var (
		content     []byte
		contentType string
		filename    string
	)
	if format == "csv" {
		content, err = buildCaseCSV(result.Events, selection)
		contentType = "text/csv; charset=utf-8"
		filename = baseFilename + ".csv"
	} else {
		content, err = buildCaseHTML(caseName, result.Events, selection, generatedAt)
		contentType = "text/html; charset=utf-8"
		filename = baseFilename + ".html"
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Failed to render case export")
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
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

func caseEventHasTime(event storage.EventRow) bool {
	return event.TimeKind != "UNTIMED" && event.TsPrecision != "none" && event.Ts.Year() > 1601
}

func caseEventTimestamp(event storage.EventRow) string {
	if !caseEventHasTime(event) {
		return ""
	}
	return event.Ts.UTC().Format(time.RFC3339Nano)
}

func buildCaseCSV(events []storage.EventRow, selection caseEventsSelection) ([]byte, error) {
	var buffer bytes.Buffer
	buffer.WriteString("\xEF\xBB\xBF")
	writer := csv.NewWriter(&buffer)
	if err := writer.Write([]string{
		"Timestamp (UTC)", "Time Kind", "Score", "Object Type", "Title", "Entity",
		"Hostname", "Event ID", "Human Comments", "AI Comments", "Human Tags", "AI Tags",
		"Human Bookmarks", "AI Bookmarks",
	}); err != nil {
		return nil, err
	}
	for _, event := range events {
		annotations := filteredCaseAnnotations(event, selection)
		if err := writer.Write([]string{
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
		}); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func caseExportFilterLabel(selection caseEventsSelection) string {
	typeLabel := "All annotations"
	if len(selection.AnnotationTypes) == 1 {
		switch selection.AnnotationTypes[0] {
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
	return typeLabel + " · " + strings.Join(categoryLabels, " + ")
}

func buildCaseHTML(
	caseName string,
	events []storage.EventRow,
	selection caseEventsSelection,
	generatedAt time.Time,
) ([]byte, error) {
	report := caseExportReport{
		CaseName:    caseName,
		FilterLabel: caseExportFilterLabel(selection),
		GeneratedAt: generatedAt.Format("2006-01-02 15:04:05 UTC"),
		ItemCount:   strconv.Itoa(len(events)),
	}

	for _, event := range events {
		dayLabel := "UNTIMED EVIDENCE"
		clock := "Untimed"
		timestamp := "Untimed"
		if caseEventHasTime(event) {
			dayLabel = strings.ToUpper(event.Ts.UTC().Format("02 Jan 2006"))
			clock = event.Ts.UTC().Format("15:04")
			timestamp = event.Ts.UTC().Format("2006-01-02 15:04:05 UTC")
		}
		if len(report.Days) == 0 || report.Days[len(report.Days)-1].Label != dayLabel {
			report.Days = append(report.Days, caseExportDay{Label: dayLabel})
		}
		annotations := filteredCaseAnnotations(event, selection)
		reportEvent := caseExportEvent{
			Timestamp:  timestamp,
			Clock:      clock,
			ObjectType: event.ObjectType,
			Title:      event.Title,
			Entity:     event.Entity,
			TimeKind:   event.TimeKind,
			Hostname:   event.Hostname,
			EventID:    event.EventID,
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
		day := &report.Days[len(report.Days)-1]
		day.Events = append(day.Events, reportEvent)
	}

	var buffer bytes.Buffer
	if err := caseExportHTMLTemplate.Execute(&buffer, report); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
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

var caseExportHTMLTemplate = template.Must(template.New("case-report").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.CaseName}} · Case Report</title>
<style>
:root{color-scheme:dark;--bg:#0d1316;--panel:#151d21;--line:#2a3b43;--text:#edf3f5;--muted:#9aa8ae;--human:#77e55b;--agent:#38cff5;--gold:#ffc928}*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--text);font:14px/1.5 system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}main{max-width:1040px;margin:0 auto;padding:44px 28px 72px}header{border-bottom:1px solid var(--line);padding-bottom:24px;margin-bottom:34px}.eyebrow{color:var(--agent);font-size:12px;font-weight:750;letter-spacing:.14em;text-transform:uppercase}h1{margin:7px 0 12px;font-size:32px;line-height:1.15}.report-meta{display:flex;flex-wrap:wrap;gap:10px 24px;color:var(--muted)}.day{position:relative;margin:32px 0 14px 156px;font-size:14px;letter-spacing:.08em;text-transform:uppercase}.day:after{content:"";position:absolute;left:0;right:0;bottom:-7px;height:1px;background:var(--line)}.event{display:grid;grid-template-columns:116px 1fr;gap:20px;position:relative;padding-bottom:16px}.event:before{content:"";position:absolute;left:125px;top:0;bottom:0;width:1px;background:#176d84}.event:after{content:"";position:absolute;left:121px;top:25px;width:9px;height:9px;border-radius:50%;background:var(--agent);box-shadow:0 0 10px #38cff580}.event-time{padding-top:16px;color:var(--muted);font:12px ui-monospace,SFMono-Regular,Consolas,monospace;text-align:right}.event-card{margin-left:12px;border:1px solid var(--line);border-left:3px solid var(--agent);border-radius:5px;background:var(--panel);overflow:hidden;break-inside:avoid}.event-header{display:flex;align-items:center;gap:10px;padding:12px 14px;border-bottom:1px solid var(--line)}h3{margin:0;font-size:16px;overflow-wrap:anywhere}.score{min-width:34px;padding:3px 8px;border-radius:999px;color:#111;background:var(--gold);font-weight:800;text-align:center}.object-type{padding:2px 7px;border:1px solid var(--agent);border-radius:999px;color:var(--agent);font-size:10px;font-weight:750;letter-spacing:.04em;text-transform:uppercase}.event-meta{display:flex;flex-wrap:wrap;gap:6px 18px;padding:9px 14px 0;color:var(--muted);font-size:11px}.entity{padding:8px 14px 2px;color:#c6d1d5;font:11px ui-monospace,SFMono-Regular,Consolas,monospace;overflow-wrap:anywhere}.annotations{display:grid;gap:8px;padding:12px 14px 14px}.comment{padding:10px 12px;border-left:3px solid;white-space:pre-wrap;overflow-wrap:anywhere}.comment.human{border-color:var(--human);background:#15301c}.comment.agent{border-color:var(--agent);background:#102c34}.annotation-author{margin-bottom:4px;font-size:11px;font-weight:800}.human .annotation-author,.bookmark.human{color:var(--human)}.agent .annotation-author,.bookmark.agent{color:var(--agent)}.tags{display:flex;flex-wrap:wrap;gap:6px}.tag{padding:2px 7px;border-radius:999px;font-size:10px;font-weight:750;text-transform:uppercase}.tag.human{color:var(--human);background:#203d25}.tag.agent{color:var(--agent);background:#153640}.bookmark{font-size:11px;font-weight:700}.empty{margin:60px 0;color:var(--muted);text-align:center}footer{margin:36px 0 0 156px;padding-top:14px;border-top:1px solid var(--line);color:var(--muted);font-size:11px}@media(max-width:700px){main{padding:24px 14px}.day{margin-left:0}.event{grid-template-columns:1fr;gap:4px}.event:before,.event:after{display:none}.event-time{text-align:left}.event-card{margin-left:0}footer{margin-left:0}}@media print{:root{color-scheme:light;--bg:#fff;--panel:#fff;--line:#cdd5d8;--text:#111;--muted:#566268}body{print-color-adjust:exact;-webkit-print-color-adjust:exact}main{max-width:none;padding:20px}}
</style></head>
<body><main><header><div class="eyebrow">THOR Lens · Case Report</div><h1>{{.CaseName}}</h1><div class="report-meta"><span><strong>{{.ItemCount}}</strong> case items</span><span>{{.FilterLabel}}</span><span>Generated {{.GeneratedAt}}</span></div></header>
{{if .Days}}{{range .Days}}<h2 class="day">{{.Label}}</h2>{{range .Events}}<article class="event"><div class="event-time">{{.Clock}}</div><div class="event-card"><div class="event-header">{{if .Score}}<span class="score">{{.Score}}</span>{{end}}<span class="object-type">{{.ObjectType}}</span><h3>{{if .Title}}{{.Title}}{{else}}{{.Entity}}{{end}}</h3></div><div class="event-meta"><span><strong>Timestamp:</strong> {{.Timestamp}}</span><span><strong>Time kind:</strong> {{.TimeKind}}</span>{{if .Hostname}}<span><strong>Host:</strong> {{.Hostname}}</span>{{end}}<span><strong>Event ID:</strong> {{.EventID}}</span></div>{{if .Entity}}<div class="entity">{{.Entity}}</div>{{end}}<div class="annotations">{{range .Comments}}<div class="comment {{.Category}}"><div class="annotation-author">{{.Author}}</div><div>{{.Text}}</div></div>{{end}}{{if .Tags}}<div class="tags">{{range .Tags}}<span class="tag {{.Category}}">{{.Name}}</span>{{end}}</div>{{end}}{{range .Bookmarks}}<div class="bookmark {{.Category}}">★ {{.Label}}</div>{{end}}</div></div></article>{{end}}{{end}}{{else}}<div class="empty">No case items matched the selected filters.</div>{{end}}
<footer>Generated by THOR Lens. Times are shown in UTC.</footer></main></body></html>`))
