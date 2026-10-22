package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

var (
	// ErrLogLinePivotNotLogLine is returned when a neighborhood pivot is not a
	// log-line event.
	ErrLogLinePivotNotLogLine = errors.New("pivot is not a log-line event")
	// ErrLogLinePivotNotUntimed is retained as a source-compatible alias for
	// callers compiled against the original untimed-only implementation.
	// Deprecated: use ErrLogLinePivotNotLogLine.
	ErrLogLinePivotNotUntimed = ErrLogLinePivotNotLogLine
	// ErrLogLinePivotMissingLineIndex is returned when object.line_index is not
	// present or cannot be represented as a non-negative integer.
	ErrLogLinePivotMissingLineIndex = errors.New("pivot log line has no valid line_index")
	// ErrLogLinePivotMissingOrigin is returned when the pivot has no usable
	// reference whose relation_name is origin.
	ErrLogLinePivotMissingOrigin = errors.New("pivot log line has no origin reference")
)

// LogLineNeighbor is a timed or untimed log-line event that shares an origin
// reference and source scope with a pivot. LineOffset is signed (candidate minus
// pivot), while LineDistance is its absolute value.
type LogLineNeighbor struct {
	Event           EventRow
	LineIndex       int64
	Line            string
	LineOffset      int64
	LineDistance    int64
	SharedOriginIDs []string
}

// LogLineNeighborhood is a bounded, line-index-ordered result. Total is the
// number of matching rows inside Radius before applying Limit.
type LogLineNeighborhood struct {
	Pivot          EventRow
	PivotLineIndex int64
	PivotLine      string
	OriginIDs      []string
	Radius         int
	Neighbors      []LogLineNeighbor
	Total          int64
	HasMore        bool
	IncludesPivot  bool
}

type logLineObject struct {
	LineIndex *int64 `json:"line_index"`
	Line      string `json:"line"`
}

type logLineReference struct {
	TargetID      string   `json:"target_id"`
	RelationName  string   `json:"relation_name"`
	RelationNames []string `json:"relation_names"`
}

// GetLogLineNeighborhoodContext returns timed and untimed log-line rows with
// the same origin reference, source scope and a nearby object.line_index. Host
// and scan identify a source scope when both are available; imported source
// provenance supplies the fallback for audit trails and incomplete identities.
// Event IDs are read directly from storage and are never regenerated or
// changed. The queries stop when the request context is cancelled.
func (e *DuckDBEngine) GetLogLineNeighborhoodContext(ctx context.Context, eventID string, radius, limit int, includePivot bool) (*LogLineNeighborhood, error) {
	if radius < 0 {
		return nil, fmt.Errorf("radius must be zero or greater")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("limit must be greater than zero")
	}

	pivot, err := e.GetEventDetailContext(ctx, eventID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(strings.TrimSpace(pivot.ObjectType), "log line") {
		return nil, ErrLogLinePivotNotLogLine
	}

	pivotObject, err := parseLogLineObject(pivot.RawObject)
	if err != nil || pivotObject.LineIndex == nil || *pivotObject.LineIndex < 0 {
		return nil, ErrLogLinePivotMissingLineIndex
	}
	originIDs := parseOriginReferenceIDs(pivot.RawReferences)
	if len(originIDs) == 0 {
		return nil, ErrLogLinePivotMissingOrigin
	}

	args := make([]interface{}, 0, len(originIDs)+7)
	targetConditions := make([]string, 0, len(originIDs))
	validReferences := `CASE
		WHEN json_valid(COALESCE(raw_references, '')) THEN raw_references
		ELSE '[]'
	END`
	for i, originID := range originIDs {
		targetConditions = append(targetConditions, fmt.Sprintf(`(
			LOWER(TRIM(COALESCE(json_extract_string(%s, '$.target_id'), ''))) = $%d
			OR list_contains(
				list_transform(
					COALESCE(json_extract_string(%s, '$[*].target_id'), []),
					target -> LOWER(TRIM(target))
				),
				$%d
			)
		)`, validReferences, i+1, validReferences, i+1))
		args = append(args, originID)
	}
	nextArg := len(args) + 1
	pivotIndexArg := nextArg
	args = append(args, *pivotObject.LineIndex)
	nextArg++
	radiusArg := nextArg
	args = append(args, int64(radius))
	nextArg++
	pivotIDArg := nextArg
	args = append(args, eventID)
	nextArg++
	includePivotArg := nextArg
	args = append(args, includePivot)
	nextArg++
	hostnameArg := nextArg
	args = append(args, strings.ToLower(strings.TrimSpace(pivot.Hostname)))
	nextArg++
	scanIDArg := nextArg
	args = append(args, strings.TrimSpace(pivot.ScanID))
	nextArg++
	sourceFileArg := nextArg
	args = append(args, pivot.SourceFile)
	// Shared path-based origin IDs alone do not identify one host or scan. A
	// complete matching identity can span imported files; incomplete identities
	// require matching provenance without contradicting any known identity.
	// Legacy rows with no provenance retain only their exact partial identity.
	sourceScope := fmt.Sprintf(`
		  AND (source_hostname = '' OR $%[1]d = '' OR source_hostname = $%[1]d)
		  AND (source_scan_id = '' OR $%[2]d = '' OR source_scan_id = $%[2]d)
		  AND (
		      ($%[1]d <> '' AND $%[2]d <> '' AND source_hostname = $%[1]d AND source_scan_id = $%[2]d)
		      OR ($%[3]d <> '' AND source_provenance = $%[3]d)
		      OR ($%[3]d = '' AND source_provenance = '' AND source_hostname = $%[1]d AND source_scan_id = $%[2]d)
		  )`, hostnameArg, scanIDArg, sourceFileArg)
	query := `
		WITH candidate_log_lines AS (
			SELECT event_id, object_id, ts, ts_precision, time_kind, object_type,
			       title, entity, score, hostname, level, observed_at, time_basis,
			       module, scan_id, record_kind, source_file, source_line,
			       COALESCE(raw_object, '') AS raw_object,
			       COALESCE(raw_reasons, '') AS raw_reasons,
			       COALESCE(raw_references, '') AS raw_references,
			       LOWER(TRIM(COALESCE(hostname, ''))) AS source_hostname,
			       TRIM(COALESCE(scan_id, '')) AS source_scan_id,
			       COALESCE(source_file, '') AS source_provenance,
			       TRY_CAST(json_extract_string(raw_object, '$.line_index') AS BIGINT) AS line_index,
			       COALESCE(json_extract_string(raw_object, '$.line'), '') AS line
			FROM events
			WHERE LOWER(TRIM(object_type)) = 'log line'
		)
		SELECT event_id, object_id, ts, ts_precision, time_kind, object_type,
		       title, entity, score, hostname, level, observed_at, time_basis,
		       module, scan_id, record_kind, source_file, source_line,
		       raw_object, raw_reasons, raw_references,
		       line_index, line
		FROM candidate_log_lines
		WHERE line_index IS NOT NULL
		  AND ABS(line_index - $` + fmt.Sprintf("%d", pivotIndexArg) + `) <= $` + fmt.Sprintf("%d", radiusArg) + `
		  AND ($` + fmt.Sprintf("%d", includePivotArg) + ` OR event_id <> $` + fmt.Sprintf("%d", pivotIDArg) + `)
		  AND (` + strings.Join(targetConditions, " OR ") + `)` + sourceScope + `
		ORDER BY ABS(line_index - $` + fmt.Sprintf("%d", pivotIndexArg) + `),
		         line_index, event_id`
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	neighbors := make([]LogLineNeighbor, 0, limit)
	var total int64
	for rows.Next() {
		var event EventRow
		var observedAt sql.NullTime
		var rawObject, rawReasons, rawReferences, line string
		var lineIndex int64
		if err := rows.Scan(
			&event.EventID,
			&event.ObjectID,
			&event.Ts,
			&event.TsPrecision,
			&event.TimeKind,
			&event.ObjectType,
			&event.Title,
			&event.Entity,
			&event.Score,
			&event.Hostname,
			&event.Level,
			&observedAt,
			&event.TimeBasis,
			&event.Module,
			&event.ScanID,
			&event.RecordKind,
			&event.SourceFile,
			&event.SourceLine,
			&rawObject,
			&rawReasons,
			&rawReferences,
			&lineIndex,
			&line,
		); err != nil {
			return nil, err
		}
		event.RawObject = rawObject
		setObservedAt(&event, observedAt)
		event.RawReasons = rawReasons
		event.RawReferences = rawReferences
		event.Entity = canonicalEntity(event.Entity, event.ObjectType, rawObject, rawReasons)
		offset := lineIndex - *pivotObject.LineIndex
		distance := offset
		if distance < 0 {
			distance = -distance
		}
		sharedOriginIDs := intersectNormalizedStrings(originIDs, parseOriginReferenceIDs(rawReferences))
		// The SQL predicate is a fast target-ID prefilter. Verify that the
		// matching target is specifically an origin relation in Go so references
		// such as parent cannot create false neighborhoods on older DuckDB builds
		// that do not expose json_each.
		if len(sharedOriginIDs) == 0 {
			continue
		}
		total++
		if len(neighbors) >= limit {
			continue
		}
		neighbors = append(neighbors, LogLineNeighbor{
			Event:           event,
			LineIndex:       lineIndex,
			Line:            line,
			LineOffset:      offset,
			LineDistance:    distance,
			SharedOriginIDs: sharedOriginIDs,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &LogLineNeighborhood{
		Pivot:          *pivot,
		PivotLineIndex: *pivotObject.LineIndex,
		PivotLine:      pivotObject.Line,
		OriginIDs:      originIDs,
		Radius:         radius,
		Neighbors:      neighbors,
		Total:          total,
		HasMore:        total > int64(len(neighbors)),
		IncludesPivot:  includePivot,
	}, nil
}

// GetUntimedLogLineNeighborhood is retained for source compatibility. The
// implementation now accepts either a timed or untimed log-line pivot and may
// return both timed and untimed neighbors.
// Deprecated: use GetLogLineNeighborhood.
func (e *DuckDBEngine) GetUntimedLogLineNeighborhood(eventID string, radius, limit int, includePivot bool) (*LogLineNeighborhood, error) {
	return e.GetLogLineNeighborhood(eventID, radius, limit, includePivot)
}

func parseLogLineObject(raw string) (logLineObject, error) {
	var object logLineObject
	if err := json.Unmarshal([]byte(raw), &object); err != nil {
		return logLineObject{}, err
	}
	return object, nil
}

func parseOriginReferenceIDs(raw string) []string {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "null" {
		return []string{}
	}
	var references []logLineReference
	if err := json.Unmarshal([]byte(raw), &references); err != nil {
		var reference logLineReference
		if err := json.Unmarshal([]byte(raw), &reference); err != nil {
			return []string{}
		}
		references = []logLineReference{reference}
	}
	seen := make(map[string]struct{})
	for _, reference := range references {
		isOrigin := strings.EqualFold(strings.TrimSpace(reference.RelationName), "origin")
		for _, relationName := range reference.RelationNames {
			isOrigin = isOrigin || strings.EqualFold(strings.TrimSpace(relationName), "origin")
		}
		if !isOrigin {
			continue
		}
		targetID := strings.ToLower(strings.TrimSpace(reference.TargetID))
		if targetID != "" {
			seen[targetID] = struct{}{}
		}
	}
	result := make([]string, 0, len(seen))
	for targetID := range seen {
		result = append(result, targetID)
	}
	sort.Strings(result)
	return result
}

func intersectNormalizedStrings(left, right []string) []string {
	leftSet := make(map[string]struct{}, len(left))
	for _, value := range left {
		leftSet[strings.ToLower(strings.TrimSpace(value))] = struct{}{}
	}
	result := make([]string, 0)
	for _, value := range right {
		value = strings.ToLower(strings.TrimSpace(value))
		if _, ok := leftSet[value]; ok {
			result = append(result, value)
		}
	}
	sort.Strings(result)
	return result
}
