package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/importer"
	"github.com/NextronSystems/thor-lens/internal/storage"
	mcpgo "github.com/mark3labs/mcp-go/mcp"
)

const contractAuditTrailLine = `{"id":"file:C:\\Temp\\evil.exe","object":{"type":"file","path":"C:\\Temp\\evil.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z"},"reasons":[{"signature":{"score":80}}],"references":null}`

const contractThorLogLine = `{"log_version":"2","time":"2026-01-08T14:06:07Z","hostname":"HOST1","level":"Alert","module":"FileCheck","message":"Suspicious file","scanid":"scan-1","score":42,"file":{"path":"C:\\Temp\\evil.exe"}}`

func TestToEventResponsePreservesAnnotationProvenance(t *testing.T) {
	observedAt := time.Date(2026, 8, 22, 10, 0, 0, 0, time.UTC)
	row := storage.EventRow{
		EventID:            "1234567890abcdef",
		ObservedAt:         &observedAt,
		TimeBasis:          "artifact",
		Module:             "Filescan",
		ScanID:             "scan-1",
		RecordKind:         "assessment",
		SourceFile:         "host-1.jsonl",
		SourceLine:         73,
		Tags:               []string{"suspicious"},
		TagDetails:         []storage.Tag{{Name: "suspicious", Category: storage.AnnotationCategoryAgent}},
		Bookmarked:         true,
		BookmarkCategories: []string{storage.AnnotationCategoryAgent},
	}

	response := toEventResponse(&row)
	if len(response.Tags) != 1 || response.Tags[0].Category != storage.AnnotationCategoryAgent {
		t.Fatalf("tags = %#v, want agent provenance", response.Tags)
	}
	if len(response.BookmarkCategories) != 1 || response.BookmarkCategories[0] != storage.AnnotationCategoryAgent {
		t.Fatalf("bookmark categories = %#v, want agent provenance", response.BookmarkCategories)
	}
	if response.ObservedAt == nil || !response.ObservedAt.Equal(observedAt) || response.TimeBasis != "artifact" ||
		response.Module != "Filescan" || response.ScanID != "scan-1" || response.RecordKind != "assessment" ||
		response.SourceFile != "host-1.jsonl" || response.SourceLine != 73 {
		t.Fatalf("semantic/source provenance = %#v", response)
	}
}

func TestGetEventIncludesAttributedAnnotationsAndHumanDisposition(t *testing.T) {
	handler := newContractHandler(t)
	eventID := eventIDForObject(t, handler, `file:C:\Temp\evil.exe`)

	if err := handler.annotations.AddTag(eventID, "analyst-reviewed", storage.AnnotationCategoryHuman); err != nil {
		t.Fatal(err)
	}
	provenance := storage.AnnotationProvenance{RunID: "run-1", ScenarioID: "scenario-1", Reason: "Prior worker assessment"}
	if err := handler.annotations.AddTagWithProvenance(eventID, "agent-reviewed", provenance); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddComment(eventID, "Analyst says this is expected"); err != nil {
		t.Fatal(err)
	}
	if err := handler.annotations.AddCommentWithProvenance(eventID, "Prior worker note", provenance); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.annotations.DismissCaseEvent(eventID, storage.CaseDispositionReasonFalsePositive, "Validated software component"); err != nil {
		t.Fatal(err)
	}

	result, err := handler.handleGetEvent(context.Background(), callArgs(map[string]any{"event_id": eventID}))
	var event EventDetailResponse
	decodeToolResult(t, mustCall(t, result, err), &event)

	if event.CaseDisposition == nil || event.CaseDisposition.Status != storage.CaseDispositionDismissed || event.CaseDisposition.Reason != storage.CaseDispositionReasonFalsePositive {
		t.Fatalf("case disposition = %#v", event.CaseDisposition)
	}
	foundAgentTag := false
	for _, tag := range event.Tags {
		if tag.Name == "agent-reviewed" {
			foundAgentTag = tag.Category == storage.AnnotationCategoryAgent && tag.Provenance != nil && tag.Provenance.RunID == "run-1"
		}
	}
	if !foundAgentTag {
		t.Fatalf("attributed agent tag missing: %#v", event.Tags)
	}
	foundHumanComment, foundAgentComment := false, false
	for _, comment := range event.Comments {
		switch comment.Comment {
		case "Analyst says this is expected":
			foundHumanComment = comment.Category == storage.AnnotationCategoryHuman && comment.Provenance == nil
		case "Prior worker note":
			foundAgentComment = comment.Category == storage.AnnotationCategoryAgent && comment.Provenance != nil && comment.Provenance.ScenarioID == "scenario-1"
		}
	}
	if !foundHumanComment || !foundAgentComment {
		t.Fatalf("comment attribution missing: %#v", event.Comments)
	}
}

func TestMCPQueryAndAnalysisToolContracts(t *testing.T) {
	handler := newContractHandler(t)

	var schema struct {
		Columns []storage.ColumnInfo `json:"columns"`
		Count   int                  `json:"count"`
	}
	schemaResult, err := handler.handleGetSchema(context.Background(), callArgs(nil))
	decodeToolResult(t, mustCall(t, schemaResult, err), &schema)
	if schema.Count == 0 || !contractHasColumn(schema.Columns, "score") || !contractHasColumn(schema.Columns, "hostname") {
		t.Fatalf("get_schema returned unexpected columns: %#v", schema.Columns)
	}

	var topEntities struct {
		Entities []storage.EntityCount `json:"entities"`
		Count    int                   `json:"count"`
	}
	topEntitiesResult, err := handler.handleGetTopEntities(context.Background(), callArgs(map[string]any{
		"object_type": "file",
		"min_score":   50,
		"limit":       5,
	}))
	decodeToolResult(t, mustCall(t, topEntitiesResult, err), &topEntities)
	if topEntities.Count != 1 {
		t.Fatalf("get_top_entities count = %d, want 1", topEntities.Count)
	}
	if topEntities.Entities[0].Entity != `C:\Temp\evil.exe` {
		t.Fatalf("top entity = %q, want C:\\Temp\\evil.exe", topEntities.Entities[0].Entity)
	}

	var highScore struct {
		Events   []EventResponse `json:"events"`
		Count    int             `json:"count"`
		MinScore float64         `json:"min_score"`
	}
	highScoreResult, err := handler.handleGetHighScoreEvents(context.Background(), callArgs(map[string]any{
		"min_score": 70,
		"limit":     10,
	}))
	decodeToolResult(t, mustCall(t, highScoreResult, err), &highScore)
	if highScore.Count != 1 {
		t.Fatalf("get_high_score_events count = %d, want 1", highScore.Count)
	}
	sourceID := highScore.Events[0].EventID
	if sourceID == "" {
		t.Fatal("get_high_score_events returned empty event_id")
	}

	var around struct {
		Events        []EventResponse `json:"events"`
		Count         int             `json:"count"`
		Total         int64           `json:"total"`
		HasMore       bool            `json:"has_more"`
		Center        string          `json:"center"`
		WindowMinutes int             `json:"window_minutes"`
	}
	aroundResult, err := handler.handleGetEventsAroundTime(context.Background(), callArgs(map[string]any{
		"event_id":       sourceID,
		"window_minutes": 2,
		"limit":          10,
	}))
	decodeToolResult(t, mustCall(t, aroundResult, err), &around)
	if around.Count != 2 {
		t.Fatalf("get_events_around_time count = %d, want 2", around.Count)
	}
	if around.Total != 2 || around.HasMore {
		t.Fatalf("get_events_around_time truncation metadata = total %d, has_more %v; want 2, false", around.Total, around.HasMore)
	}
	if around.Center == "" || around.WindowMinutes != 2 {
		t.Fatalf("get_events_around_time metadata = center %q window %d", around.Center, around.WindowMinutes)
	}

	var fileActivity struct {
		Events      []EventResponse `json:"events"`
		Count       int             `json:"count"`
		ObjectTypes []string        `json:"object_types"`
	}
	fileActivityResult, err := handler.handleGetFileActivity(context.Background(), callArgs(map[string]any{
		"min_score": 70,
		"limit":     10,
	}))
	decodeToolResult(t, mustCall(t, fileActivityResult, err), &fileActivity)
	if fileActivity.Count != 1 {
		t.Fatalf("get_file_activity count = %d, want 1", fileActivity.Count)
	}
	if fileActivity.Events[0].ObjectType != "file" {
		t.Fatalf("get_file_activity object_type = %q, want file", fileActivity.Events[0].ObjectType)
	}
}

func TestMCPToolErrorsSetIsError(t *testing.T) {
	handler := newContractHandler(t)

	result, err := handler.handleGetEvent(context.Background(), callArgs(nil))
	result = mustCall(t, result, err)
	if !result.IsError {
		t.Fatal("get_event validation failure was returned as a successful MCP result")
	}

	var payload struct {
		Error string `json:"error"`
	}
	decodeToolError(t, result, &payload)
	if payload.Error != "event_id is required" {
		t.Fatalf("error = %q, want event_id is required", payload.Error)
	}
}

func TestMCPHighScoreOrderingAndPagination(t *testing.T) {
	auditLines := []string{
		`{"id":"file:C:\\Temp\\low.exe","object":{"type":"file","path":"C:\\Temp\\low.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:05:07Z"},"reasons":[{"signature":{"score":70}}]}`,
		`{"id":"file:C:\\Temp\\high.exe","object":{"type":"file","path":"C:\\Temp\\high.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:06:07Z"},"reasons":[{"signature":{"score":95}}]}`,
		`{"id":"file:C:\\Temp\\medium.exe","object":{"type":"file","path":"C:\\Temp\\medium.exe"},"timestamps":{"MODIFIED":"2026-01-08T14:07:07Z"},"reasons":[{"signature":{"score":80}}]}`,
	}
	handler := newContractHandlerFromContent(t, strings.Join(auditLines, "\n")+"\n", "")

	var highScore struct {
		Events     []EventResponse `json:"events"`
		HasMore    bool            `json:"has_more"`
		NextOffset int             `json:"next_offset"`
	}
	result, err := handler.handleGetHighScoreEvents(context.Background(), callArgs(map[string]any{
		"min_score": 50,
		"limit":     2,
	}))
	decodeToolResult(t, mustCall(t, result, err), &highScore)
	if !highScore.HasMore {
		t.Fatal("get_high_score_events has_more = false, want true")
	}
	if highScore.NextOffset != 2 {
		t.Fatalf("get_high_score_events next_offset = %d, want 2", highScore.NextOffset)
	}
	if len(highScore.Events) != 2 || highScore.Events[0].Score != 95 || highScore.Events[1].Score != 80 {
		t.Fatalf("high-score ordering = %#v, want scores 95, 80", highScore.Events)
	}

	var highScoreSecondPage struct {
		Events  []EventResponse `json:"events"`
		HasMore bool            `json:"has_more"`
		Offset  int             `json:"offset"`
	}
	result, err = handler.handleGetHighScoreEvents(context.Background(), callArgs(map[string]any{
		"min_score": 50,
		"limit":     2,
		"offset":    highScore.NextOffset,
	}))
	decodeToolResult(t, mustCall(t, result, err), &highScoreSecondPage)
	if len(highScoreSecondPage.Events) != 1 || highScoreSecondPage.Events[0].Score != 70 || highScoreSecondPage.HasMore || highScoreSecondPage.Offset != 2 {
		t.Fatalf("high-score second page = %#v, want score 70 at offset 2 with no more pages", highScoreSecondPage)
	}

	var firstPage struct {
		Events     []EventResponse `json:"events"`
		HasMore    bool            `json:"has_more"`
		NextOffset int             `json:"next_offset"`
	}
	result, err = handler.handleSearchEvents(context.Background(), callArgs(map[string]any{"limit": 2}))
	decodeToolResult(t, mustCall(t, result, err), &firstPage)
	if len(firstPage.Events) != 2 || !firstPage.HasMore || firstPage.NextOffset != 2 {
		t.Fatalf("first page = %#v, want 2 events, has_more, next_offset 2", firstPage)
	}

	var secondPage struct {
		Events  []EventResponse `json:"events"`
		HasMore bool            `json:"has_more"`
	}
	result, err = handler.handleSearchEvents(context.Background(), callArgs(map[string]any{
		"limit":  2,
		"offset": 2,
	}))
	decodeToolResult(t, mustCall(t, result, err), &secondPage)
	if len(secondPage.Events) != 1 || secondPage.HasMore {
		t.Fatalf("second page = %#v, want 1 event and no more pages", secondPage)
	}
}

func TestMCPEventsAroundTimeBalancesDenseWindow(t *testing.T) {
	center := time.Date(2026, 1, 8, 14, 5, 7, 0, time.UTC)
	lines := make([]string, 0, 17)
	addEvent := func(name string, ts time.Time, score int) {
		lines = append(lines, fmt.Sprintf(
			`{"id":"file:/tmp/%s.exe","object":{"type":"file","path":"/tmp/%s.exe"},"timestamps":{"MODIFIED":"%s"},"reasons":[{"signature":{"score":%d}}]}`,
			name,
			name,
			ts.Format(time.RFC3339Nano),
			score,
		))
	}
	for secondsAway := 1; secondsAway <= 12; secondsAway++ {
		addEvent(fmt.Sprintf("before-%02d", secondsAway), center.Add(-time.Duration(secondsAway)*time.Second), 10)
	}
	addEvent("pivot", center, 99)
	for secondsAway := 1; secondsAway <= 4; secondsAway++ {
		addEvent(fmt.Sprintf("after-%02d", secondsAway), center.Add(time.Duration(secondsAway)*time.Second), 10)
	}
	handler := newContractHandlerFromContent(t, strings.Join(lines, "\n")+"\n", "")

	var highScore struct {
		Events []EventResponse `json:"events"`
	}
	result, err := handler.handleGetHighScoreEvents(context.Background(), callArgs(map[string]any{
		"min_score": 90,
		"limit":     1,
	}))
	decodeToolResult(t, mustCall(t, result, err), &highScore)
	if len(highScore.Events) != 1 {
		t.Fatalf("get_high_score_events returned %d pivot candidates, want 1", len(highScore.Events))
	}

	var around struct {
		Events  []EventResponse `json:"events"`
		Count   int             `json:"count"`
		Total   int64           `json:"total"`
		HasMore bool            `json:"has_more"`
	}
	result, err = handler.handleGetEventsAroundTime(context.Background(), callArgs(map[string]any{
		"event_id":       highScore.Events[0].EventID,
		"window_minutes": 1,
		"limit":          5,
	}))
	decodeToolResult(t, mustCall(t, result, err), &around)
	if around.Count != 5 || around.Total != 17 || !around.HasMore {
		t.Fatalf("get_events_around_time metadata = count %d, total %d, has_more %v; want 5, 17, true", around.Count, around.Total, around.HasMore)
	}

	wantTitles := []string{"before-02.exe", "before-01.exe", "pivot.exe", "after-01.exe", "after-02.exe"}
	for i, wantTitle := range wantTitles {
		if around.Events[i].Title != wantTitle {
			t.Errorf("event[%d] title = %q, want %q; events = %#v", i, around.Events[i].Title, wantTitle, around.Events)
		}
		if i > 0 && around.Events[i].Ts.Before(around.Events[i-1].Ts) {
			t.Errorf("events are not chronological: %q precedes %q", around.Events[i].Title, around.Events[i-1].Title)
		}
	}
}

func TestMCPEventsAroundTimeRejectsMismatchedTimestampAndEvent(t *testing.T) {
	handler := newContractHandler(t)

	var highScore struct {
		Events []EventResponse `json:"events"`
	}
	result, err := handler.handleGetHighScoreEvents(context.Background(), callArgs(map[string]any{
		"min_score": 70,
		"limit":     1,
	}))
	decodeToolResult(t, mustCall(t, result, err), &highScore)
	if len(highScore.Events) != 1 {
		t.Fatalf("get_high_score_events returned %d events, want 1", len(highScore.Events))
	}

	result, err = handler.handleGetEventsAroundTime(context.Background(), callArgs(map[string]any{
		"event_id":  highScore.Events[0].EventID,
		"timestamp": "2026-01-08T15:05:07Z",
	}))
	result = mustCall(t, result, err)
	if !result.IsError {
		t.Fatal("mismatched timestamp and event_id was accepted")
	}
	var payload struct {
		Error string `json:"error"`
	}
	decodeToolError(t, result, &payload)
	if payload.Error != "timestamp does not match event timestamp" {
		t.Fatalf("error = %q, want timestamp mismatch", payload.Error)
	}
}

func TestMCPEventsAroundTimeNormalizesOffsetTimestamp(t *testing.T) {
	handler := newContractHandler(t)

	var around struct {
		Events []EventResponse `json:"events"`
	}
	result, err := handler.handleGetEventsAroundTime(context.Background(), callArgs(map[string]any{
		"timestamp":      "2026-01-08T16:05:07+02:00",
		"window_minutes": 1,
		"limit":          1,
	}))
	decodeToolResult(t, mustCall(t, result, err), &around)
	if len(around.Events) != 1 || around.Events[0].Title != "evil.exe" {
		t.Fatalf("offset timestamp events = %#v, want exact UTC-equivalent event", around.Events)
	}
}

func newContractHandler(t *testing.T) *Handler {
	t.Helper()
	return newContractHandlerFromContent(t, contractAuditTrailLine+"\n", contractThorLogLine+"\n")
}

func newContractHandlerFromContent(t *testing.T, auditContent, thorContent string) *Handler {
	t.Helper()

	dir := t.TempDir()
	caseDir := filepath.Join(dir, "case")
	eventsDir := filepath.Join(caseDir, "events")
	logPaths := make([]string, 0, 2)
	if auditContent != "" {
		auditPath := filepath.Join(dir, "audit.jsonl")
		if err := os.WriteFile(auditPath, []byte(auditContent), 0644); err != nil {
			t.Fatalf("write audit fixture: %v", err)
		}
		logPaths = append(logPaths, auditPath)
	}
	if thorContent != "" {
		logPath := filepath.Join(dir, "thor.jsonl")
		if err := os.WriteFile(logPath, []byte(thorContent), 0644); err != nil {
			t.Fatalf("write THOR log fixture: %v", err)
		}
		logPaths = append(logPaths, logPath)
	}

	_, err := importer.Run(importer.Config{
		LogPaths:  logPaths,
		CaseName:  "contract",
		CaseDir:   caseDir,
		EventsDir: eventsDir,
		Workers:   1,
	})
	if err != nil {
		t.Fatalf("import fixtures: %v", err)
	}

	query, err := storage.NewDuckDBEngine(caseDir)
	if err != nil {
		t.Fatalf("open DuckDB engine: %v", err)
	}
	t.Cleanup(func() { _ = query.Close() })

	annotations, err := storage.NewAnnotationsStore(caseDir)
	if err != nil {
		t.Fatalf("open annotations store: %v", err)
	}
	t.Cleanup(func() { _ = annotations.Close() })

	handler, err := NewHandler(query, annotations, caseDir)
	if err != nil {
		t.Fatalf("new MCP handler: %v", err)
	}
	return handler
}

func callArgs(args map[string]any) mcpgo.CallToolRequest {
	if args == nil {
		args = map[string]any{}
	}
	return mcpgo.CallToolRequest{
		Params: mcpgo.CallToolParams{
			Arguments: args,
		},
	}
}

func mustCall(t *testing.T, result *mcpgo.CallToolResult, err error) *mcpgo.CallToolResult {
	t.Helper()
	if err != nil {
		t.Fatalf("tool handler returned protocol error: %v", err)
	}
	return result
}

func decodeToolResult(t *testing.T, result *mcpgo.CallToolResult, target any) {
	t.Helper()
	if result == nil {
		t.Fatal("tool result is nil")
	}
	if result.IsError {
		t.Fatalf("tool result is error: %#v", result.Content)
	}
	if len(result.Content) != 1 {
		t.Fatalf("tool result content count = %d, want 1", len(result.Content))
	}
	text, ok := result.Content[0].(mcpgo.TextContent)
	if !ok {
		t.Fatalf("tool result content type = %T, want TextContent", result.Content[0])
	}
	if err := json.Unmarshal([]byte(text.Text), target); err != nil {
		t.Fatalf("decode tool result %q: %v", text.Text, err)
	}
}

func decodeToolError(t *testing.T, result *mcpgo.CallToolResult, target any) {
	t.Helper()
	if result == nil || !result.IsError {
		t.Fatalf("tool result is not an error: %#v", result)
	}
	if len(result.Content) != 1 {
		t.Fatalf("tool result content count = %d, want 1", len(result.Content))
	}
	content, ok := result.Content[0].(mcpgo.TextContent)
	if !ok {
		t.Fatalf("tool result content type = %T, want TextContent", result.Content[0])
	}
	if err := json.Unmarshal([]byte(content.Text), target); err != nil {
		t.Fatalf("decode tool error %q: %v", content.Text, err)
	}
}

func contractHasColumn(columns []storage.ColumnInfo, name string) bool {
	for _, col := range columns {
		if col.Name == name {
			return true
		}
	}
	return false
}
