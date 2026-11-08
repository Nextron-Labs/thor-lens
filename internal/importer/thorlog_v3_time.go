package importer

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
	"github.com/NextronSystems/thor-lens/internal/types"
)

// standardV3TimestampSpec is one schema-defined timestamp field of a THOR JSON
// log v3 reportable object. This table-driven adapter deliberately does not
// search arbitrary timestamp-looking fields. Adding a timestamp therefore
// requires an explicit subject.type, JSON path, time kind, and semantic basis.
type standardV3TimestampSpec struct {
	Path      []string
	TimeKind  string
	TimeBasis string
	Multiple  bool
}

type standardV3TimestampCandidate struct {
	timeline.TimestampCandidate
	TimeBasis string
}

var standardV3TimestampSpecs = func() map[string][]standardV3TimestampSpec {
	specs := make(map[string][]standardV3TimestampSpec)

	specs["file"] = append(
		standardV3FileTimeSpecs(nil, ""),
		standardV3Timestamp("DATE", timeline.TimeBasisOccurrence, "wer_info", "date"),
		standardV3Timestamp("DELETION_TIME", timeline.TimeBasisOccurrence, "recycle_bin_info", "deletion_time"),
	)
	specs["process"] = append(
		[]standardV3TimestampSpec{
			standardV3Timestamp("CREATED", timeline.TimeBasisOccurrence, "created"),
		},
		standardV3FileTimeSpecs([]string{"image"}, "IMAGE_")...,
	)
	specs["process start"] = []standardV3TimestampSpec{
		standardV3TimestampArray("START_TIMES", timeline.TimeBasisOccurrence, "start_times"),
	}
	specs["Windows service"] = append(
		[]standardV3TimestampSpec{
			standardV3Timestamp("MODIFIED", timeline.TimeBasisArtifact, "modified"),
		},
		standardV3FileTimeSpecs([]string{"image"}, "IMAGE_")...,
	)
	specs["init.d service"] = standardV3FileTimeSpecs([]string{"file"}, "FILE_")
	specs["Linux kernel module"] = standardV3FileTimeSpecs([]string{"file"}, "FILE_")
	specs["systemd service"] = append(
		standardV3FileTimeSpecs([]string{"unit"}, "UNIT_"),
		standardV3FileTimeSpecs([]string{"image"}, "IMAGE_")...,
	)
	specs["scheduled task"] = []standardV3TimestampSpec{
		standardV3Timestamp("LASTRUN", timeline.TimeBasisOccurrence, "last_run"),
		standardV3Timestamp("NEXTRUN", timeline.TimeBasisScheduled, "next_run"),
	}
	specs["registry scheduled task"] = []standardV3TimestampSpec{
		standardV3Timestamp("CREATED", timeline.TimeBasisArtifact, "created"),
		standardV3Timestamp("LAST_RUN", timeline.TimeBasisOccurrence, "last_run"),
		standardV3Timestamp("LAST_STOPPED", timeline.TimeBasisOccurrence, "last_stopped"),
	}
	specs["registry key"] = []standardV3TimestampSpec{
		standardV3Timestamp("MODIFIED", timeline.TimeBasisArtifact, "modified"),
	}
	specs["registry value"] = []standardV3TimestampSpec{
		standardV3Timestamp("MODIFIED", timeline.TimeBasisArtifact, "modified"),
	}
	specs["MS Office connection cache entry"] = []standardV3TimestampSpec{
		standardV3Timestamp("MODIFIED", timeline.TimeBasisArtifact, "modified"),
	}
	specs["autorun entry"] = standardV3FileTimeSpecs([]string{"image"}, "IMAGE_")
	specs["Windows user"] = []standardV3TimestampSpec{
		standardV3Timestamp("LAST_LOGON", timeline.TimeBasisOccurrence, "last_logon"),
	}
	specs["LSA session"] = []standardV3TimestampSpec{
		standardV3Timestamp("LOGON_TIME", timeline.TimeBasisOccurrence, "logon_time"),
	}
	specs["user profile"] = []standardV3TimestampSpec{
		standardV3Timestamp("CREATED", timeline.TimeBasisArtifact, "created"),
		standardV3Timestamp("MODIFIED", timeline.TimeBasisArtifact, "modified"),
	}
	specs["web page visit"] = []standardV3TimestampSpec{
		standardV3Timestamp("TIME", timeline.TimeBasisOccurrence, "time"),
	}
	specs["web download"] = append(
		[]standardV3TimestampSpec{
			standardV3Timestamp("TIME", timeline.TimeBasisOccurrence, "time"),
		},
		standardV3FileTimeSpecs([]string{"file"}, "FILE_")...,
	)
	specs["jump list entry"] = []standardV3TimestampSpec{
		standardV3Timestamp("LAST_ACCESS", timeline.TimeBasisOccurrence, "last_access"),
	}
	specs["shellbag entry"] = []standardV3TimestampSpec{
		standardV3Timestamp("DATE_ACCESS", timeline.TimeBasisOccurrence, "date_access"),
	}
	specs["AmCache entry"] = append(
		[]standardV3TimestampSpec{
			standardV3Timestamp("CREATED", timeline.TimeBasisArtifact, "created"),
			standardV3Timestamp("FIRST_RUN", timeline.TimeBasisOccurrence, "first_run"),
		},
		standardV3FileTimeSpecs([]string{"file"}, "FILE_")...,
	)
	specs["shim cache entry"] = []standardV3TimestampSpec{
		standardV3Timestamp("TIMESTAMP", timeline.TimeBasisArtifact, "timestamp"),
	}
	specs["hotfix summary"] = []standardV3TimestampSpec{
		standardV3Timestamp("LAST_HOTFIX", timeline.TimeBasisOccurrence, "last_hotfix"),
	}
	specs["end of life report"] = []standardV3TimestampSpec{
		standardV3Timestamp("END_OF_LIFE", timeline.TimeBasisScheduled, "end_of_life"),
	}
	specs["MFT entry"] = []standardV3TimestampSpec{
		standardV3Timestamp("MODIFIED", timeline.TimeBasisArtifact, "modified"),
		standardV3Timestamp("CREATED", timeline.TimeBasisArtifact, "created"),
		standardV3Timestamp("ACCESSED", timeline.TimeBasisArtifact, "accessed"),
		standardV3Timestamp("CHANGED", timeline.TimeBasisArtifact, "changed"),
	}
	specs["USN entry"] = []standardV3TimestampSpec{
		standardV3Timestamp("EVENT_TIME", timeline.TimeBasisOccurrence, "event_time"),
	}
	specs["SRUM Resource Usage Entry"] = []standardV3TimestampSpec{
		standardV3Timestamp("TIMESTAMP", timeline.TimeBasisOccurrence, "timestamp"),
	}
	specs["prefetch info"] = append(
		[]standardV3TimestampSpec{
			standardV3TimestampArray("EXECUTION_TIMES", timeline.TimeBasisOccurrence, "execution_times"),
		},
		standardV3FileTimeSpecs([]string{"executable"}, "EXECUTABLE_")...,
	)
	specs["eBPF program"] = []standardV3TimestampSpec{
		standardV3Timestamp("LOAD_TIME", timeline.TimeBasisOccurrence, "load_time"),
	}
	for _, objectType := range []string{
		"DetectionAdd MPLog entry",
		"DETECTION_ADD MPLog entry",
		"EstimatedImpact MPLog entry",
		"SDN query MPLog entry",
		"EMS detection MPLog entry",
		"journal log entry",
	} {
		specs[objectType] = []standardV3TimestampSpec{
			standardV3Timestamp("TIME", timeline.TimeBasisOccurrence, "time"),
		}
	}
	specs["quarantine event"] = []standardV3TimestampSpec{
		standardV3Timestamp("TIMESTAMP", timeline.TimeBasisOccurrence, "timestamp"),
	}
	specs["KnowledgeDB entry"] = []standardV3TimestampSpec{
		standardV3Timestamp("CREATED", timeline.TimeBasisOccurrence, "created"),
		standardV3Timestamp("STARTED", timeline.TimeBasisOccurrence, "started"),
	}
	specs["User Access Log Entry"] = []standardV3TimestampSpec{
		standardV3Timestamp("INSERT_DATE", timeline.TimeBasisOccurrence, "insert_date"),
		standardV3Timestamp("LAST_ACCESS", timeline.TimeBasisOccurrence, "last_access"),
	}
	specs["system information"] = []standardV3TimestampSpec{
		standardV3Timestamp("INSTALLED_ON", timeline.TimeBasisArtifact, "platform", "installed_on"),
		standardV3Timestamp("OS_BUILD_TIME", timeline.TimeBasisArtifact, "platform", "os_build_time"),
	}

	return specs
}()

func standardV3Timestamp(timeKind, timeBasis string, path ...string) standardV3TimestampSpec {
	return standardV3TimestampSpec{Path: path, TimeKind: timeKind, TimeBasis: timeBasis}
}

func standardV3TimestampArray(timeKind, timeBasis string, path ...string) standardV3TimestampSpec {
	return standardV3TimestampSpec{Path: path, TimeKind: timeKind, TimeBasis: timeBasis, Multiple: true}
}

func standardV3FileTimeSpecs(prefix []string, timeKindPrefix string) []standardV3TimestampSpec {
	type fileTimeField struct {
		jsonName string
		timeKind string
	}
	// These are the fields defined by the v3 Filetimes structure. PE compiler
	// timestamps and link-target timestamps are intentionally not included.
	fields := []fileTimeField{
		{jsonName: "modified", timeKind: "MODIFIED"},
		{jsonName: "accessed", timeKind: "ACCESSED"},
		{jsonName: "changed", timeKind: "CHANGED"},
		{jsonName: "created", timeKind: "CREATED"},
		{jsonName: "usn_change_time", timeKind: "USN_CHANGE_TIME"},
		{jsonName: "mft_file_name_modified", timeKind: "MFT_FILE_NAME_MODIFIED"},
		{jsonName: "mft_file_name_accessed", timeKind: "MFT_FILE_NAME_ACCESSED"},
		{jsonName: "mft_file_name_changed", timeKind: "MFT_FILE_NAME_CHANGED"},
		{jsonName: "mft_file_name_created", timeKind: "MFT_FILE_NAME_CREATED"},
	}

	result := make([]standardV3TimestampSpec, 0, len(fields))
	for _, field := range fields {
		path := append(append([]string{}, prefix...), "file_times", field.jsonName)
		result = append(result, standardV3Timestamp(timeKindPrefix+field.timeKind, timeline.TimeBasisArtifact, path...))
	}
	return result
}

// extractStandardV3Timestamps applies only the schema mapping above, plus the
// two handlers whose timestamp semantics require more than a direct field map:
// eventlog entries prefer the provider-native time, and log lines use the
// existing strict, origin-aware grammars shared with audit-trail imports.
func extractStandardV3Timestamps(
	objectType string,
	subject *types.Object,
	references json.RawMessage,
	handler types.TypeHandler,
) ([]standardV3TimestampCandidate, []string) {
	if raw := subject.Raw(); len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}

	switch objectType {
	case "eventlog entry":
		return extractStandardV3EventlogTimestamp(subject)
	case "log line":
		var extracted []timeline.TimestampCandidate
		if referenceAware, ok := handler.(types.ReferenceAwareTypeHandler); ok {
			extracted = referenceAware.ExtractTimestampsWithReferences(subject, nil, references)
		} else {
			extracted = handler.ExtractTimestamps(subject, nil)
		}
		candidates := make([]standardV3TimestampCandidate, 0, len(extracted))
		for _, candidate := range extracted {
			candidates = append(candidates, standardV3TimestampCandidate{
				TimestampCandidate: candidate,
				TimeBasis:          timeline.TimeBasisOccurrence,
			})
		}
		return normalizeStandardV3Candidates(candidates), nil
	}

	objectSpecs := standardV3TimestampSpecs[objectType]
	if len(objectSpecs) == 0 {
		return nil, nil
	}

	// A subject that is not a JSON object has no fields, so no path matches.
	root := interface{}(subject.Fields())

	var candidates []standardV3TimestampCandidate
	var invalidSources []string
	for _, spec := range objectSpecs {
		value, ok := standardV3ValueAtPath(root, spec.Path)
		if !ok || value == nil {
			continue
		}
		values := []interface{}{value}
		if spec.Multiple {
			array, ok := value.([]interface{})
			if !ok {
				invalidSources = append(invalidSources, "subject."+strings.Join(spec.Path, "."))
				continue
			}
			values = array
		}

		source := "subject." + strings.Join(spec.Path, ".")
		for _, rawValue := range values {
			valueText, ok := rawValue.(string)
			if !ok || strings.TrimSpace(valueText) == "" {
				if rawValue != nil {
					invalidSources = append(invalidSources, source)
				}
				continue
			}
			parsed, err := parseStatedTimestamp(valueText)
			if err != nil {
				invalidSources = append(invalidSources, source)
				continue
			}
			if isStandardV3SentinelTimestamp(parsed) {
				continue
			}
			candidates = append(candidates, standardV3TimestampCandidate{
				TimestampCandidate: timeline.TimestampCandidate{
					TimeKind: spec.TimeKind,
					Value:    parsed.UTC(),
					Source:   source,
				},
				TimeBasis: spec.TimeBasis,
			})
		}
	}

	return normalizeStandardV3Candidates(candidates), sortedUniqueStrings(invalidSources)
}

func extractStandardV3EventlogTimestamp(subject *types.Object) ([]standardV3TimestampCandidate, []string) {
	// A subject that is not a JSON object has no fields, so no path matches.
	root := interface{}(subject.Fields())

	paths := []struct {
		path     []string
		timeKind string
	}{
		{path: []string{"entry", "TimeCreated_SystemTime"}, timeKind: "EVENT_TIME_NATIVE"},
		{path: []string{"time"}, timeKind: "EVENT_TIME"},
	}
	var invalidSources []string
	for _, candidatePath := range paths {
		value, ok := standardV3ValueAtPath(root, candidatePath.path)
		if !ok || value == nil {
			continue
		}
		source := "subject." + strings.Join(candidatePath.path, ".")
		valueText, ok := value.(string)
		if !ok || strings.TrimSpace(valueText) == "" {
			invalidSources = append(invalidSources, source)
			continue
		}
		parsed, err := parseTimestamp(valueText)
		if err != nil {
			invalidSources = append(invalidSources, source)
			continue
		}
		if isStandardV3SentinelTimestamp(parsed) {
			continue
		}
		return []standardV3TimestampCandidate{{
			TimestampCandidate: timeline.TimestampCandidate{
				TimeKind: candidatePath.timeKind,
				Value:    parsed.UTC(),
				Source:   source,
			},
			TimeBasis: timeline.TimeBasisOccurrence,
		}}, sortedUniqueStrings(invalidSources)
	}

	return nil, sortedUniqueStrings(invalidSources)
}

func standardV3ValueAtPath(root interface{}, path []string) (interface{}, bool) {
	current := root
	for _, segment := range path {
		object, ok := current.(map[string]interface{})
		if !ok {
			return nil, false
		}
		current, ok = object[segment]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

func normalizeStandardV3Candidates(candidates []standardV3TimestampCandidate) []standardV3TimestampCandidate {
	filtered := candidates[:0]
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		candidate.Value = candidate.Value.UTC()
		if candidate.TimeKind == "" || candidate.Value.IsZero() || isStandardV3SentinelTimestamp(candidate.Value) {
			continue
		}
		key := candidate.TimeKind + "\x00" + candidate.Value.Format(time.RFC3339Nano)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		filtered = append(filtered, candidate)
	}

	sort.Slice(filtered, func(i, j int) bool {
		if !filtered[i].Value.Equal(filtered[j].Value) {
			return filtered[i].Value.Before(filtered[j].Value)
		}
		if filtered[i].TimeKind != filtered[j].TimeKind {
			return filtered[i].TimeKind < filtered[j].TimeKind
		}
		return filtered[i].Source < filtered[j].Source
	})
	return filtered
}

// thorUnsetTimes are the instants THOR writes for an unset (zero) time field.
var thorUnsetTimes = []time.Time{
	// A zero Windows FILETIME, for example the target times of LNK link
	// information: (0 - 116444736000000000) x 100 nanoseconds wraps around
	// int64 and lands on this instant.
	time.Date(2185, time.July, 21, 23, 34, 33, 709551616, time.UTC),
	// A zero OLE Automation date, which Task Scheduler reports as the next
	// run time of a task that has none.
	time.Date(1899, time.December, 30, 0, 0, 0, 0, time.UTC),
	// A zero DOS date and time of an archive member: month 0 and day 0 of
	// 1980 normalize to this instant. 1980-01-01, the earliest DOS date, is
	// a real value that archivers write on purpose.
	time.Date(1979, time.November, 30, 0, 0, 0, 0, time.UTC),
}

// isThorUnsetTime reports one of THOR's unset times. Unlike the other
// sentinels they are never a plausible time, so every log format drops them.
// It holds for the instant and, as THOR decodes some of them in local time
// (the zero DOS date of a CAB member is 1979-11-30T00:00:00+01:00), for the
// wall clock value shows.
func isThorUnsetTime(value time.Time) bool {
	_, offset := value.Zone()
	wallClock := value.Add(time.Duration(offset) * time.Second)
	for _, unset := range thorUnsetTimes {
		if value.Equal(unset) || wallClock.Equal(unset) {
			return true
		}
	}
	return false
}

func isStandardV3SentinelTimestamp(value time.Time) bool {
	if value.IsZero() || isThorUnsetTime(value) {
		return true
	}
	value = value.UTC()
	if value.Hour() != 0 || value.Minute() != 0 || value.Second() != 0 || value.Nanosecond() != 0 {
		return false
	}
	switch {
	case value.Year() == 1 && value.Month() == time.January && value.Day() == 1:
		return true
	case value.Year() == 1601 && value.Month() == time.January && value.Day() == 1:
		return true
	case value.Year() == 1970 && value.Month() == time.January && value.Day() == 1:
		return true
	case value.Year() == 1999 && value.Month() == time.November && value.Day() == 30:
		return true
	default:
		return false
	}
}

func sortedUniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	sort.Strings(values)
	result := values[:0]
	for _, value := range values {
		if len(result) == 0 || result[len(result)-1] != value {
			result = append(result, value)
		}
	}
	return result
}

type standardV3Reference struct {
	TargetID     string `json:"target_id"`
	RelationName string `json:"relation_name"`
	RelationType string `json:"relation_type,omitempty"`
}

// standardV3OriginReferences adapts v3 context objects to the compact audit
// reference shape consumed by the shared log-line handler. Only an explicitly
// declared origin relation is eligible to influence timestamp parsing.
func standardV3OriginReferences(contextJSON json.RawMessage) json.RawMessage {
	if len(contextJSON) == 0 || string(contextJSON) == "null" {
		return nil
	}
	var context []struct {
		Object    json.RawMessage `json:"object"`
		Relations []struct {
			Type string `json:"relation_type"`
			Name string `json:"relation_name"`
		} `json:"relations"`
	}
	if err := json.Unmarshal(contextJSON, &context); err != nil {
		return nil
	}

	var references []standardV3Reference
	seen := make(map[string]struct{})
	for _, contextObject := range context {
		// Decoded at the object's first origin relation: most context
		// objects have none.
		targetID := ""
		for _, relation := range contextObject.Relations {
			if !strings.EqualFold(strings.TrimSpace(relation.Name), "origin") {
				continue
			}
			if targetID == "" {
				if targetID = standardV3ContextTargetID(contextObject.Object); targetID == "" {
					break
				}
			}
			key := targetID + "\x00" + strings.ToLower(relation.Name)
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			references = append(references, standardV3Reference{
				TargetID:     targetID,
				RelationName: "origin",
				RelationType: relation.Type,
			})
		}
	}
	if len(references) == 0 {
		return nil
	}
	sort.Slice(references, func(i, j int) bool {
		return references[i].TargetID < references[j].TargetID
	})
	raw, err := json.Marshal(references)
	if err != nil {
		return nil
	}
	return raw
}

func standardV3ContextTargetID(object json.RawMessage) string {
	var header struct {
		Type    string `json:"type"`
		Path    string `json:"path"`
		Name    string `json:"name"`
		Key     string `json:"key"`
		Pipe    string `json:"pipe"`
		URL     string `json:"url"`
		Process string `json:"process"`
	}
	if err := json.Unmarshal(object, &header); err != nil {
		return ""
	}
	identity := ""
	for _, value := range []string{header.Path, header.Name, header.Key, header.Pipe, header.URL, header.Process} {
		if strings.TrimSpace(value) != "" {
			identity = value
			break
		}
	}
	if identity == "" {
		return ""
	}
	prefix := strings.TrimSpace(header.Type)
	if strings.EqualFold(prefix, "file") {
		prefix = "File"
	}
	if prefix == "" {
		return identity
	}
	return prefix + ":" + identity
}
