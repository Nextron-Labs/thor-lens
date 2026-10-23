package types

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// TypeHandler defines the interface for object-type-specific extraction
type TypeHandler interface {
	// ExtractTimestamps extracts timestamp candidates from the object and timestamps map
	ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate

	// ExtractTitle returns a short summary for the list view
	ExtractTitle(obj json.RawMessage) string

	// ExtractEntity returns the primary entity (path, name, PID, etc.)
	ExtractEntity(obj json.RawMessage) string
}

// ReferenceAwareTypeHandler can use audit-trail origin references when a
// timestamp syntax is only meaningful for a particular source file. This is
// optional so existing handlers and callers keep the compact TypeHandler API.
type ReferenceAwareTypeHandler interface {
	ExtractTimestampsWithReferences(obj json.RawMessage, timestamps map[string]string, references json.RawMessage) []timeline.TimestampCandidate
}

// ReasonAwareTypeHandler can derive a display entity from detection reasons in
// addition to the reportable object. This is optional because most object types
// have a stable primary entity in the object itself.
type ReasonAwareTypeHandler interface {
	ExtractEntityWithReasons(obj json.RawMessage, reasons json.RawMessage) string
}

// Registry holds type handlers indexed by object.type
type Registry struct {
	handlers map[string]TypeHandler
	fallback TypeHandler
}

// NewRegistry creates a registry with all known type handlers. Log timestamps
// without an explicit offset are interpreted in the importing system's local
// timezone unless the source format has a known timezone.
func NewRegistry() *Registry {
	return NewRegistryWithLogLocation(time.Local)
}

// NewRegistryWithLogLocation creates a registry with an explicit fallback
// timezone for log-line timestamps that contain no zone or UTC offset.
func NewRegistryWithLogLocation(logLocation *time.Location) *Registry {
	if logLocation == nil {
		logLocation = time.Local
	}
	r := &Registry{
		handlers: make(map[string]TypeHandler),
		fallback: &DefaultHandler{},
	}

	// Register handlers for known types
	r.Register("file", &FileHandler{})
	r.Register("process", &ProcessHandler{})
	r.Register("process handle", &ProcessHandleHandler{})
	r.Register("process connection", &ProcessConnectionHandler{})
	r.Register("process start", &ProcessStartHandler{})
	r.Register("Windows service", &ServiceHandler{})
	r.Register("scheduled task", &ScheduledTaskHandler{})
	r.Register("registry key", &RegistryHandler{})
	r.Register("registry value", &RegistryHandler{})
	r.Register("eventlog entry", &EventlogHandler{})
	r.Register("log line", &LogLineHandler{defaultLocation: logLocation})
	r.Register("autorun entry", &AutorunHandler{})
	r.Register("named pipe", &NamedPipeHandler{})
	r.Register("network share", &NetworkShareHandler{})
	r.Register("firewall rule", &FirewallHandler{})
	r.Register("environment variable", &EnvVarHandler{})
	r.Register("Windows user", &UserHandler{})
	r.Register("user profile", &UserProfileHandler{})
	r.Register("logged in user", &UserHandler{})
	r.Register("LSA session", &LSASessionHandler{})
	r.Register("web page visit", &WebHistoryHandler{})
	r.Register("web download", &WebHistoryHandler{})
	r.Register("jump list entry", &JumpListHandler{})
	r.Register("shellbag entry", &ShellbagHandler{})
	r.Register("AmCache entry", &AmCacheHandler{})
	r.Register("shim cache entry", &ShimCacheHandler{})
	r.Register("shim cache", &ShimCacheSummaryHandler{})
	r.Register("shim database entry", &ShimDatabaseHandler{})
	r.Register("SRUM Resource Usage Entry", &SRUMHandler{})
	r.Register("PowerShell module analysis cache module entry", &PSModuleCacheHandler{})
	r.Register("WMI startup command", &WMIHandler{})
	r.Register("WMI element", &WMIHandler{})
	r.Register("antivirus exclusion", &AntivirusHandler{})
	r.Register("hotfix summary", &HotfixHandler{})

	return r
}

// Register adds a handler for a specific object type
func (r *Registry) Register(objectType string, handler TypeHandler) {
	r.handlers[objectType] = handler
}

// Get returns the handler for an object type, or the fallback handler
func (r *Registry) Get(objectType string) TypeHandler {
	if h, ok := r.handlers[objectType]; ok {
		return h
	}
	return r.fallback
}

// Helper functions for timestamp extraction

// parseTimestamp parses an ISO 8601 timestamp string
func parseTimestamp(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}

	// Try various ISO 8601 formats
	formats := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999Z07:00",
		"2006-01-02T15:04:05Z",
		"2006-01-02T15:04:05",
	}

	for _, format := range formats {
		if t, err := time.Parse(format, s); err == nil {
			return t, true
		}
	}

	return time.Time{}, false
}

// extractTimestampsFromMap extracts all timestamps from a map
func extractTimestampsFromMap(timestamps map[string]string, source string) []timeline.TimestampCandidate {
	var candidates []timeline.TimestampCandidate
	for kind, value := range timestamps {
		if t, ok := parseTimestamp(value); ok {
			candidates = append(candidates, timeline.TimestampCandidate{
				TimeKind: kind,
				Value:    t,
				Source:   source,
			})
		}
	}
	return candidates
}

// ExtractObjectTimestamps extracts timestamp-looking fields from an object when
// the audit-trail envelope did not provide normalized root timestamps.
func ExtractObjectTimestamps(obj json.RawMessage) []timeline.TimestampCandidate {
	var value interface{}
	if err := json.Unmarshal(obj, &value); err != nil {
		return nil
	}

	seen := make(map[string]struct{})
	var candidates []timeline.TimestampCandidate
	walkObjectTimestamps(value, nil, &candidates, seen)

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Value.Equal(candidates[j].Value) {
			return candidates[i].TimeKind < candidates[j].TimeKind
		}
		return candidates[i].Value.Before(candidates[j].Value)
	})

	return candidates
}

func walkObjectTimestamps(value interface{}, path []string, candidates *[]timeline.TimestampCandidate, seen map[string]struct{}) {
	switch v := value.(type) {
	case map[string]interface{}:
		for key, child := range v {
			walkObjectTimestamps(child, append(path, key), candidates, seen)
		}
	case []interface{}:
		for _, child := range v {
			walkObjectTimestamps(child, path, candidates, seen)
		}
	case string:
		addObjectTimestamp(v, path, candidates, seen)
	case float64:
		if v == float64(int64(v)) {
			addObjectTimestamp(strconv.FormatInt(int64(v), 10), path, candidates, seen)
		}
	}
}

func addObjectTimestamp(raw string, path []string, candidates *[]timeline.TimestampCandidate, seen map[string]struct{}) {
	if !isTimestampPath(path) {
		return
	}

	var ts time.Time
	var ok bool
	if ts, ok = parseTimestamp(raw); !ok {
		ts, ok = parseWindowsFiletime(raw)
	}
	if !ok {
		return
	}

	timeKind := pathToTimeKind(path)
	source := "object." + strings.Join(path, ".")
	key := timeKind + "|" + ts.Format(time.RFC3339Nano)
	if _, exists := seen[key]; exists {
		return
	}
	seen[key] = struct{}{}

	*candidates = append(*candidates, timeline.TimestampCandidate{
		TimeKind: timeKind,
		Value:    ts,
		Source:   source,
	})
}

func isTimestampPath(path []string) bool {
	if len(path) == 0 {
		return false
	}

	last := strings.ToLower(path[len(path)-1])
	return strings.Contains(last, "time") ||
		strings.Contains(last, "date") ||
		strings.Contains(last, "created") ||
		strings.Contains(last, "modified") ||
		strings.Contains(last, "accessed") ||
		strings.Contains(last, "written") ||
		strings.Contains(last, "started") ||
		strings.Contains(last, "ended")
}

func pathToTimeKind(path []string) string {
	if len(path) == 0 {
		return "OBJECT_TIMESTAMP"
	}

	parts := make([]string, 0, len(path))
	for _, part := range path {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		parts = append(parts, strings.ToUpper(strings.ReplaceAll(part, "-", "_")))
	}
	if len(parts) == 0 {
		return "OBJECT_TIMESTAMP"
	}
	return strings.Join(parts, "_")
}

func parseWindowsFiletime(raw string) (time.Time, bool) {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return time.Time{}, false
	}

	const windowsEpochOffset = int64(116444736000000000)
	// Unix nanoseconds in an int64 end in April 2262. A larger FILETIME, such
	// as Windows' "never" value 0x7FFFFFFFFFFFFFFF, would overflow the
	// conversion below and wrap to an unrelated date.
	const lastRepresentable = windowsEpochOffset + (1<<63-1)/100
	if value <= windowsEpochOffset || value > lastRepresentable {
		return time.Time{}, false
	}

	nanos := (value - windowsEpochOffset) * 100
	return time.Unix(0, nanos).UTC(), true
}

// getStringField extracts a string field from JSON
func getStringField(obj json.RawMessage, field string) string {
	var m map[string]interface{}
	if err := json.Unmarshal(obj, &m); err != nil {
		return ""
	}

	// Handle nested fields with dot notation
	parts := strings.Split(field, ".")
	current := interface{}(m)

	for _, part := range parts {
		if cm, ok := current.(map[string]interface{}); ok {
			current = cm[part]
		} else {
			return ""
		}
	}

	if s, ok := current.(string); ok {
		return s
	}
	return ""
}

// getScalarField extracts a string, number, or boolean field from JSON.
func getScalarField(obj json.RawMessage, field string) string {
	var m map[string]interface{}
	if err := json.Unmarshal(obj, &m); err != nil {
		return ""
	}

	parts := strings.Split(field, ".")
	current := interface{}(m)
	for _, part := range parts {
		cm, ok := current.(map[string]interface{})
		if !ok {
			return ""
		}
		current = cm[part]
	}

	return scalarValue(current)
}

func scalarValue(value interface{}) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}

func firstScalarField(obj json.RawMessage, fields ...string) string {
	for _, field := range fields {
		if value := getScalarField(obj, field); value != "" {
			return value
		}
	}
	return ""
}

func getMapField(obj json.RawMessage, field string) map[string]interface{} {
	var m map[string]interface{}
	if err := json.Unmarshal(obj, &m); err != nil {
		return nil
	}

	current := interface{}(m)
	for _, part := range strings.Split(field, ".") {
		cm, ok := current.(map[string]interface{})
		if !ok {
			return nil
		}
		current = cm[part]
	}

	result, _ := current.(map[string]interface{})
	return result
}

func firstMapScalarBySuffix(values map[string]interface{}, suffixes ...string) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, suffix := range suffixes {
		suffix = strings.ToUpper(suffix)
		for _, key := range keys {
			if strings.HasSuffix(strings.ToUpper(key), suffix) {
				if value := scalarValue(values[key]); value != "" && value != "*" {
					return value
				}
			}
		}
	}
	return ""
}

func firstMapScalar(values map[string]interface{}) (string, string) {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		if value := scalarValue(values[key]); value != "" {
			return key, value
		}
	}
	return "", ""
}

func summarizeMultiline(value string, maxParts, maxLength int) string {
	var parts []string
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts = append(parts, line)
		if len(parts) == maxParts {
			break
		}
	}

	summary := strings.Join(parts, "; ")
	if maxLength > 3 {
		return truncateEntityText(summary, maxLength)
	}
	return summary
}

func formatEndpoint(host, port string) string {
	if host == "" {
		return port
	}
	if port == "" {
		return host
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return host + ":" + port
}

// DefaultHandler is the fallback handler for unknown types
type DefaultHandler struct{}

func (h *DefaultHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *DefaultHandler) ExtractTitle(obj json.RawMessage) string {
	return getStringField(obj, "type")
}

func (h *DefaultHandler) ExtractEntity(obj json.RawMessage) string {
	// Try common entity fields at root level first
	for _, field := range []string{"path", "name", "pipe", "key", "value", "command", "url"} {
		if v := getStringField(obj, field); v != "" {
			return v
		}
	}
	// Try common nested fields
	for _, field := range []string{"file.path", "image.path", "target.path", "process.name"} {
		if v := getStringField(obj, field); v != "" {
			return v
		}
	}
	// Kinds without a dedicated handler name their subject in kind-specific
	// fields: USN entries (filename), Windows mutexes and events, DNS cache and
	// hosts file entries (host, ip) and prefetch info (executable.path). They
	// come last so the fields above keep their precedence. There is no generic
	// first-value fallback: this handler also reads complete JSON log v1/v2
	// lines and THOR messages, whose first value is envelope metadata.
	for _, field := range []string{"filename", "mutex", "event"} {
		if v := getStringField(obj, field); v != "" {
			return v
		}
	}
	if host := getStringField(obj, "host"); host != "" {
		if ip := getStringField(obj, "ip"); ip != "" {
			return host + " → " + ip
		}
		return host
	}
	return getStringField(obj, "executable.path")
}

// FileHandler handles "file" objects
type FileHandler struct{}

func (h *FileHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	// THOR already extracts all relevant timestamps to the root "timestamps" field
	// with normalized keys like MODIFIED, CREATED, ACCESSED
	// No need to extract from nested file_times (which would create duplicates)
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *FileHandler) ExtractTitle(obj json.RawMessage) string {
	path := getStringField(obj, "path")
	if path != "" {
		return basename(path)
	}
	return "file"
}

// basename returns the last component of a path, handling both / and \ separators
func basename(path string) string {
	// Handle both Windows and Unix paths
	if idx := strings.LastIndexAny(path, "/\\"); idx >= 0 {
		return path[idx+1:]
	}
	return path
}

func (h *FileHandler) ExtractEntity(obj json.RawMessage) string {
	return getStringField(obj, "path")
}

// ProcessHandler handles "process" objects
type ProcessHandler struct{}

func (h *ProcessHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	// THOR already extracts all relevant timestamps to root "timestamps" field:
	// CREATED (process creation time) and IMAGE_* (image file times)
	// No need to extract from nested object.created or object.image.file_times
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ProcessHandler) ExtractTitle(obj json.RawMessage) string {
	name := getStringField(obj, "name")
	if name != "" {
		return name
	}
	return "process"
}

func (h *ProcessHandler) ExtractEntity(obj json.RawMessage) string {
	cmd := getStringField(obj, "command")
	if cmd != "" {
		return cmd
	}
	return getStringField(obj, "name")
}

// ProcessHandleHandler handles "process handle" objects
type ProcessHandleHandler struct{}

func (h *ProcessHandleHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ProcessHandleHandler) ExtractTitle(obj json.RawMessage) string {
	handleType := getStringField(obj, "handle_type")
	if handleType != "" {
		return "handle: " + handleType
	}
	return "process handle"
}

func (h *ProcessHandleHandler) ExtractEntity(obj json.RawMessage) string {
	return firstScalarField(obj, "name", "handle_name", "handle")
}

// ProcessStartHandler handles process execution history records.
type ProcessStartHandler struct{}

func (h *ProcessStartHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ProcessStartHandler) ExtractTitle(obj json.RawMessage) string {
	if process := getStringField(obj, "process"); process != "" {
		return basename(process)
	}
	return "process start"
}

func (h *ProcessStartHandler) ExtractEntity(obj json.RawMessage) string {
	return firstScalarField(obj, "process", "command", "name")
}

// ProcessConnectionHandler handles "process connection" objects
type ProcessConnectionHandler struct{}

func (h *ProcessConnectionHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ProcessConnectionHandler) ExtractTitle(obj json.RawMessage) string {
	return "connection"
}

func (h *ProcessConnectionHandler) ExtractEntity(obj json.RawMessage) string {
	remoteIP := getScalarField(obj, "remote_ip")
	remotePort := getScalarField(obj, "remote_port")
	if remotePort != "" {
		return formatEndpoint(remoteIP, remotePort)
	}

	return formatEndpoint(
		firstScalarField(obj, "ip", "local_ip", "remote_ip"),
		firstScalarField(obj, "port", "local_port"),
	)
}

// ServiceHandler handles "Windows service" objects
type ServiceHandler struct{}

func (h *ServiceHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ServiceHandler) ExtractTitle(obj json.RawMessage) string {
	name := firstScalarField(obj, "key_name", "service_name", "name")
	if name != "" {
		return "svc: " + name
	}
	return "service"
}

func (h *ServiceHandler) ExtractEntity(obj json.RawMessage) string {
	// Try image.path first (the actual binary path), then service_name
	if path := getStringField(obj, "image.path"); path != "" {
		return path
	}
	if name := getStringField(obj, "service_name"); name != "" {
		return name
	}
	return getStringField(obj, "path")
}

// ScheduledTaskHandler handles "scheduled task" objects
type ScheduledTaskHandler struct{}

func (h *ScheduledTaskHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	// Include all timestamps including NEXTRUN for completeness
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ScheduledTaskHandler) ExtractTitle(obj json.RawMessage) string {
	name := getStringField(obj, "name")
	if name != "" {
		return "task: " + name
	}
	return "scheduled task"
}

func (h *ScheduledTaskHandler) ExtractEntity(obj json.RawMessage) string {
	// Try "commands" array first (get first element), then "command", then "path"
	var m map[string]interface{}
	if err := json.Unmarshal(obj, &m); err == nil {
		if commands, ok := m["commands"].([]interface{}); ok && len(commands) > 0 {
			if cmd, ok := commands[0].(string); ok {
				return cmd
			}
		}
	}
	if cmd := getStringField(obj, "command"); cmd != "" {
		return cmd
	}
	return getStringField(obj, "path")
}

// RegistryHandler handles "registry key" and "registry value" objects
type RegistryHandler struct{}

func (h *RegistryHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *RegistryHandler) ExtractTitle(obj json.RawMessage) string {
	key := getStringField(obj, "key")
	if key != "" {
		// Get just the last part of the key
		parts := strings.Split(key, "\\")
		if len(parts) > 0 {
			return "reg: " + parts[len(parts)-1]
		}
	}
	return "registry"
}

func (h *RegistryHandler) ExtractEntity(obj json.RawMessage) string {
	return getStringField(obj, "key")
}

func (h *RegistryHandler) ExtractEntityWithReasons(obj json.RawMessage, reasons json.RawMessage) string {
	if !strings.EqualFold(getStringField(obj, "type"), "registry value") {
		return h.ExtractEntity(obj)
	}

	key := getStringField(obj, "key")
	parsedReasons := parseEntityReasons(reasons)
	matches := collectEntityReasonMatches(parsedReasons, nil)
	if key != "" {
		keyNormalized := strings.ToLower(normalizeEntityText(key))
		filtered := matches[:0]
		for _, match := range matches {
			matchNormalized := strings.ToLower(match)
			if len([]rune(matchNormalized)) >= 4 && strings.Contains(keyNormalized, matchNormalized) {
				continue
			}
			filtered = append(filtered, match)
		}
		matches = filtered
	}
	if len(matches) > 0 {
		prefix := key
		if prefix == "" {
			prefix = "registry value"
		}
		return buildMatchedEntity(prefix, len(parsedReasons), matches, false)
	}

	value := getScalarField(obj, "value")
	if key == "" {
		return truncateEntityText(value, matchedEntityMaxLength)
	}
	if value == "" {
		return key
	}
	return truncateEntityText(
		normalizeEntityText(key)+" = "+normalizeEntityText(value),
		matchedEntityMaxLength,
	)
}

// EventlogHandler handles "eventlog entry" objects
type EventlogHandler struct{}

const (
	matchedEntityMaxLength       = 200
	matchedEntityPrefixMaxLength = 120
	matchedEntityMatchMaxLength  = 60
	matchedEntityMatchLimit      = 5
)

type entityReason struct {
	Summary   string `json:"summary"`
	Signature struct {
		Score float64 `json:"score"`
	} `json:"signature"`
	Matched []entityReasonMatch `json:"matched"`
}

type entityReasonMatch struct {
	Data  interface{} `json:"data"`
	Field string      `json:"field"`
}

func (h *EventlogHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	candidates := extractTimestampsFromMap(timestamps, "timestamps")

	// The provider-native timestamp is the canonical occurrence time for a
	// Windows event. Some audit-trail producers also add a locally-normalized
	// envelope value; emitting both would duplicate the event and place one copy
	// at the wrong instant. The raw record still preserves both values for clock
	// discrepancy analysis.
	if native := firstScalarField(obj, "entry.TimeCreated_SystemTime"); native != "" {
		if parsed, ok := parseTimestamp(native); ok {
			for _, candidate := range candidates {
				if candidate.Value.Equal(parsed) {
					return candidates
				}
			}
			return []timeline.TimestampCandidate{{
				TimeKind: "EVENT_TIME_NATIVE",
				Value:    parsed,
				Source:   "object.entry.TimeCreated_SystemTime",
			}}
		}
	}

	return candidates
}

func (h *EventlogHandler) ExtractTitle(obj json.RawMessage) string {
	provider := firstScalarField(obj, "entry.Provider_Name", "provider")
	eventID := firstScalarField(obj, "entry.EventID", "event_id")
	if provider != "" && eventID != "" {
		return provider + " [" + eventID + "]"
	}
	if provider != "" {
		return provider
	}
	return "eventlog"
}

func (h *EventlogHandler) ExtractEntity(obj json.RawMessage) string {
	if summary := summarizeMultiline(getStringField(obj, "entry.Data_3"), 3, 200); summary != "" {
		return summary
	}
	data := firstScalarField(obj, "entry.Data", "message")
	data2 := getScalarField(obj, "entry.Data_2")
	if data != "" && data2 != "" {
		return data + " / " + data2
	}
	if data != "" {
		return data
	}
	if computer := firstScalarField(obj, "entry.Computer", "computer"); computer != "" {
		return computer
	}
	return firstDescriptiveEventlogField(getMapField(obj, "entry"))
}

// nonDescriptiveEventlogValue matches payload values that do not tell event-log
// entries apart: numbers, hex handles and flags, GUIDs, booleans, "-", and
// unresolved message-table placeholders such as "%%1937".
var nonDescriptiveEventlogValue = regexp.MustCompile(`(?i)^(?:[-+]?\d+(?:\.\d+)?|0x[0-9a-f]+|\{?[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\}?|true|false|-|%%\d+)$`)

// firstDescriptiveEventlogField labels an event-log entry that has neither
// message data nor a computer name, such as an ETW record read from an .etl
// file. It returns "Field=value" for the first payload field, in byte order of
// the field names, whose value is descriptive text. System header fields and
// non-descriptive values are skipped; an entry with nothing else stays empty
// rather than being labelled "ByteLength=512".
func firstDescriptiveEventlogField(entry map[string]interface{}) string {
	keys := make([]string, 0, len(entry))
	for key := range entry {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	for _, key := range keys {
		if isEventlogSystemField(key) {
			continue
		}
		value := normalizeEntityText(scalarValue(entry[key]))
		if value == "" || nonDescriptiveEventlogValue.MatchString(value) {
			continue
		}
		return truncateEntityText(key+"="+value, matchedEntityMaxLength)
	}
	return ""
}

// isEventlogSystemField reports fields of the event's System header, which THOR
// flattens next to the provider payload.
func isEventlogSystemField(field string) bool {
	if isEventlogMetadataMatchField(field) {
		return true
	}
	for _, prefix := range []string{"Correlation_", "Execution_", "Provider_", "Security_", "TimeCreated_"} {
		if strings.HasPrefix(field, prefix) {
			return true
		}
	}
	return false
}

// ExtractEntityWithReasons builds a compact finding summary for event-log
// entries. Event-log payload fields vary by provider and event ID, while THOR's
// reasons consistently describe why the record was selected. The highest-score
// summary leads, followed by up to five relevant, de-duplicated match values.
func (h *EventlogHandler) ExtractEntityWithReasons(obj json.RawMessage, reasons json.RawMessage) string {
	if entity := formatEventlogReasonEntity(reasons); entity != "" {
		return entity
	}
	return h.ExtractEntity(obj)
}

func formatEventlogReasonEntity(raw json.RawMessage) string {
	reasons := parseEntityReasons(raw)
	if len(reasons) == 0 {
		return ""
	}

	primarySummary := ""
	for _, reason := range reasons {
		if summary := normalizeEntityText(reason.Summary); summary != "" {
			primarySummary = summary
			break
		}
	}
	if primarySummary == "" {
		return ""
	}

	matches := collectEntityReasonMatches(reasons, isEventlogMetadataMatchField)
	return buildMatchedEntity(primarySummary, len(reasons), matches, true)
}

func parseEntityReasons(raw json.RawMessage) []entityReason {
	var reasons []entityReason
	if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &reasons) != nil || len(reasons) == 0 {
		return nil
	}

	sort.SliceStable(reasons, func(i, j int) bool {
		return reasons[i].Signature.Score > reasons[j].Signature.Score
	})
	return reasons
}

func collectEntityReasonMatches(reasons []entityReason, ignoreField func(string) bool) []string {
	matches := make([]string, 0)
	for _, reason := range reasons {
		for _, match := range reason.Matched {
			if ignoreField != nil && ignoreField(match.Field) {
				continue
			}
			value := normalizeEntityText(reasonMatchValue(match.Data))
			if value == "" || value == "-" {
				continue
			}
			matches = addEntityMatch(matches, value)
		}
	}
	return matches
}

func reasonMatchValue(value interface{}) string {
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case map[string]interface{}:
		return reasonMatchValue(v["data"])
	default:
		return ""
	}
}

func normalizeEntityText(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func isEventlogMetadataMatchField(field string) bool {
	field = strings.TrimSpace(field)
	if idx := strings.LastIndexAny(field, "/\\."); idx >= 0 {
		field = field[idx+1:]
	}

	switch strings.ToLower(field) {
	case "eventid", "provider_name", "provider_guid", "version", "level", "task", "opcode", "keywords",
		"timecreated_systemtime", "eventrecordid", "correlation_activityid", "channel", "computer":
		return true
	default:
		return false
	}
}

func addEntityMatch(matches []string, candidate string) []string {
	candidateKey := strings.ToLower(candidate)
	insertAt := -1
	result := make([]string, 0, len(matches)+1)

	for _, existing := range matches {
		existingKey := strings.ToLower(existing)
		if existingKey == candidateKey {
			return matches
		}

		// Prefer the more informative value when one match contains another,
		// e.g. "Add-MpPreference -ExclusionPath" over its two fragments.
		if len([]rune(candidateKey)) >= 4 && len([]rune(existingKey)) >= 4 {
			if strings.Contains(existingKey, candidateKey) {
				return matches
			}
			if strings.Contains(candidateKey, existingKey) {
				if insertAt < 0 {
					insertAt = len(result)
				}
				continue
			}
		}

		result = append(result, existing)
	}

	if insertAt < 0 {
		return append(result, candidate)
	}

	result = append(result, "")
	copy(result[insertAt+1:], result[insertAt:])
	result[insertAt] = candidate
	return result
}

func buildMatchedEntity(summary string, reasonCount int, matches []string, includeReasonCount bool) string {
	summary = truncateEntityText(summary, matchedEntityPrefixMaxLength)
	shownCount := len(matches)
	if shownCount > matchedEntityMatchLimit {
		shownCount = matchedEntityMatchLimit
	}
	shown := make([]string, shownCount)
	for i := range shown {
		shown[i] = truncateEntityText(matches[i], matchedEntityMatchMaxLength)
	}
	omittedMatches := len(matches) - shownCount

	render := func() string {
		parts := make([]string, 0, 1+len(shown)+1)
		parts = append(parts, summary)
		parts = append(parts, shown...)
		var omitted []string
		if includeReasonCount && reasonCount > 1 {
			omitted = append(omitted, "+"+strconv.Itoa(reasonCount-1)+" reasons")
		}
		if omittedMatches > 0 {
			omitted = append(omitted, "+"+strconv.Itoa(omittedMatches)+" matches")
		}
		if len(omitted) > 0 {
			parts = append(parts, strings.Join(omitted, ", "))
		}
		return strings.Join(parts, " · ")
	}

	entity := render()
	for len([]rune(entity)) > matchedEntityMaxLength && len(shown) > 0 {
		shown = shown[:len(shown)-1]
		omittedMatches++
		entity = render()
	}
	if len([]rune(entity)) > matchedEntityMaxLength {
		entity = truncateEntityText(entity, matchedEntityMaxLength)
	}
	return entity
}

func truncateEntityText(value string, maxLength int) string {
	runes := []rune(value)
	if len(runes) <= maxLength {
		return value
	}
	if maxLength <= 3 {
		return string(runes[:maxLength])
	}
	return string(runes[:maxLength-3]) + "..."
}

// LogLineHandler handles "log line" objects.
type LogLineHandler struct {
	defaultLocation *time.Location
}

var (
	// Apache's common/combined log timestamp is enclosed in square brackets and
	// followed by a quoted HTTP request. Requiring both parts avoids interpreting
	// arbitrary dates embedded in IOC feeds or application messages as event time.
	apacheAccessLogTimestamp = regexp.MustCompile(`\[(\d{2}/[A-Za-z]{3}/\d{4}:\d{2}:\d{2}:\d{2} [+-]\d{4})\]\s+"[A-Z]{3,16}\s`)
	// AnyDesk trace records use a fixed, level-prefixed timestamp at the start of
	// each line. AnyDesk writes this timestamp in UTC even though it omits a zone.
	anyDeskTraceTimestamp = regexp.MustCompile(`^\s*(?:trace|debug|info|warning|error|fatal)\s+(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3,9})(?:\s|$)`)
	// A large family of application and operating-system logs starts with an
	// unambiguous year-month-day timestamp. The surrounding boundary prevents a
	// date embedded later in an arbitrary message from becoming event time.
	// An offset may follow the seconds directly or after one space, as in
	// `date "+%F %T %z"`. The hour-only ISO 8601 form (`+02`) is read only when
	// attached; after a space, a signed two-digit number stays message text.
	genericYMDLogTimestamp = regexp.MustCompile(`^\s*\[?(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d{1,9})?(?:Z|[+-]\d{2}(?::?\d{2})?| [+-]\d{2}:?\d{2})?)\]?(?:\s|[:,;]|$)`)
	// ymdLogTimestampSpelling joins an offset written after a space to the
	// seconds and turns a comma fraction into a dot. A matched date and time
	// contain neither " +" nor " -", so only the offset separator is removed.
	ymdLogTimestampSpelling = strings.NewReplacer(",", ".", " +", "+", " -", "-")
)

func (h *LogLineHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return h.extractTimestamps(obj, timestamps, nil)
}

// ExtractTimestampsWithReferences gates source-specific timestamp grammars on
// the file that produced the line. A generic application log that happens to
// resemble an AnyDesk or Apache line must remain untimed.
func (h *LogLineHandler) ExtractTimestampsWithReferences(obj json.RawMessage, timestamps map[string]string, references json.RawMessage) []timeline.TimestampCandidate {
	return h.extractTimestamps(obj, timestamps, references)
}

func (h *LogLineHandler) extractTimestamps(obj json.RawMessage, timestamps map[string]string, references json.RawMessage) []timeline.TimestampCandidate {
	candidates := extractTimestampsFromMap(timestamps, "timestamps")
	if len(candidates) > 0 {
		return candidates
	}

	// Also check object.time
	if t := getStringField(obj, "time"); t != "" {
		if parsed, ok := parseTimestamp(t); ok {
			return []timeline.TimestampCandidate{{
				TimeKind: "LOG_TIME",
				Value:    parsed,
				Source:   "object.time",
			}}
		}
	}

	line := getStringField(obj, "line")
	source := identifyLogSource(references)

	// Apache and nginx common/combined access logs carry their own UTC offset.
	// The grammar is sufficiently specific to use without relying on a filename.
	if match := apacheAccessLogTimestamp.FindStringSubmatch(line); len(match) == 2 {
		if parsed, err := time.Parse("02/Jan/2006:15:04:05 -0700", match[1]); err == nil {
			return extractedLogTimestamp(parsed, "object.line.apache_access")
		}
	}

	if source == "anydesk_trace" {
		match := anyDeskTraceTimestamp.FindStringSubmatch(line)
		if len(match) == 2 {
			if parsed, err := parseFractionalTimestampInLocation(match[1], time.UTC); err == nil {
				return extractedLogTimestamp(parsed, "object.line.anydesk_trace_utc")
			}
		}
	}

	if match := genericYMDLogTimestamp.FindStringSubmatch(line); len(match) == 2 {
		location := h.logTimestampLocation(source)
		if parsed, explicitZone, ambiguity, err := parseYMDLogTimestamp(match[1], location); err == nil {
			timezoneSource := "configured_" + location.String()
			if explicitZone {
				timezoneSource = "explicit_offset"
			} else if source == "defender_support" {
				timezoneSource = "defender_utc"
			}
			candidates := extractedLogTimestamp(parsed, "object.line.ymd_prefix."+timezoneSource)
			candidates[0].AmbiguousLocalTime = ambiguity
			return candidates
		}
	}

	return nil
}

func extractedLogTimestamp(value time.Time, source string) []timeline.TimestampCandidate {
	return []timeline.TimestampCandidate{{
		TimeKind: timeline.ExtractedLogTimeKind,
		Value:    value.UTC(),
		Source:   source,
	}}
}

func (h *LogLineHandler) logTimestampLocation(source string) *time.Location {
	if source == "defender_support" || source == "anydesk_trace" {
		return time.UTC
	}
	if h.defaultLocation != nil {
		return h.defaultLocation
	}
	return time.Local
}

// parseYMDLogTimestamp reads a matched year-month-day prefix and reports
// whether it carried its own offset. A zone-less prefix is read in location;
// the third result is set when a UTC offset change there skips or repeats it
// (see resolveLocalTime).
func parseYMDLogTimestamp(value string, location *time.Location) (time.Time, bool, string, error) {
	value = ymdLogTimestampSpelling.Replace(value)
	zonedLayouts := []string{
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04:05Z0700",
		"2006-01-02T15:04:05Z07",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05Z0700",
		"2006-01-02 15:04:05Z07",
	}
	for _, layout := range zonedLayouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), true, "", nil
		}
	}

	if location == nil {
		location = time.Local
	}
	localLayouts := []string{
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
	}
	var lastErr error
	for _, layout := range localLayouts {
		// Without a zone in the layout, Parse returns the wall clock as UTC.
		if wall, err := time.Parse(layout, value); err == nil {
			resolved, ambiguity := resolveLocalTime(wall, location)
			return resolved, false, ambiguity, nil
		} else {
			lastErr = err
		}
	}
	return time.Time{}, false, "", lastErr
}

// resolveLocalTime returns the instant at which location shows wall, a
// zone-less wall-clock time given as UTC. A UTC offset change at T from offset
// p to offset q skips the wall-clock times from T+p to T+q when the clock moves
// forward, and shows the times from T+q to T+p twice when it moves back. Go's
// time.Date picks either reading of such a time, depending on the sign of the
// zone's offset, so they are read with p, the offset in effect before the
// change, as RFC 5545 (section 3.3.5) does: a skipped time moves forward by
// the length of the gap, and a repeated time is its first occurrence, the
// earlier instant. The second result explains that choice and is empty when
// wall occurs exactly once.
func resolveLocalTime(wall time.Time, location *time.Location) (time.Time, string) {
	guess := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(),
		wall.Second(), wall.Nanosecond(), location)
	// Either reading of a skipped or repeated time lies next to the change
	// that causes it, so that change bounds the zone period of the guess.
	start, end := guess.ZoneBounds()
	for _, change := range []time.Time{start, end} {
		if change.IsZero() {
			continue
		}
		_, before := change.Add(-time.Nanosecond).Zone()
		_, after := change.Zone()
		first := change.UTC().Add(time.Duration(min(before, after)) * time.Second)
		last := change.UTC().Add(time.Duration(max(before, after)) * time.Second)
		if wall.Before(first) || !wall.Before(last) {
			continue
		}
		resolved := wall.Add(-time.Duration(before) * time.Second)
		wallText := wall.Format("2006-01-02 15:04:05.999999999")
		changeText := change.UTC().Format(time.RFC3339)
		if after > before {
			return resolved, fmt.Sprintf(
				"local time %s does not exist in %s: the UTC offset change at %s skips it; read with the offset before the change (%s) as %s",
				wallText, location, changeText, formatUTCOffset(before), resolved.Format(time.RFC3339Nano),
			)
		}
		second := wall.Add(-time.Duration(after) * time.Second)
		return resolved, fmt.Sprintf(
			"local time %s occurs twice in %s: the UTC offset change at %s repeats it; read as the first occurrence %s (%s), not the second %s (%s)",
			wallText, location, changeText, resolved.Format(time.RFC3339Nano), formatUTCOffset(before),
			second.Format(time.RFC3339Nano), formatUTCOffset(after),
		)
	}
	return guess.UTC(), ""
}

// formatUTCOffset writes an offset in seconds east of UTC as +hh:mm.
func formatUTCOffset(seconds int) string {
	return time.Unix(0, 0).In(time.FixedZone("", seconds)).Format("-07:00")
}

func identifyLogSource(references json.RawMessage) string {
	if len(references) == 0 || string(references) == "null" {
		return ""
	}
	var values []struct {
		TargetID     string `json:"target_id"`
		RelationName string `json:"relation_name"`
	}
	if err := json.Unmarshal(references, &values); err != nil {
		return ""
	}
	for _, reference := range values {
		if !strings.EqualFold(strings.TrimSpace(reference.RelationName), "origin") {
			continue
		}
		target := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(reference.TargetID), `\`, "/"))
		switch {
		case strings.Contains(target, "/apache/logs/") && (strings.HasSuffix(target, "/access.log") || strings.HasSuffix(target, "/access_log")):
			return "apache_access"
		case strings.Contains(target, "/anydesk/") && (strings.HasSuffix(target, "/ad.trace") || strings.HasSuffix(target, "/ad_svc.trace")):
			return "anydesk_trace"
		case strings.Contains(target, "/microsoft/windows defender/support/") && strings.HasSuffix(target, ".log"):
			return "defender_support"
		}
	}
	return ""
}

func parseFractionalTimestampInLocation(value string, location *time.Location) (time.Time, error) {
	// Go accepts a fractional-second component after seconds even when the layout
	// omits one, which covers the millisecond and higher-resolution AnyDesk forms.
	return time.ParseInLocation("2006-01-02 15:04:05", value, location)
}

func (h *LogLineHandler) ExtractTitle(obj json.RawMessage) string {
	return "log"
}

func (h *LogLineHandler) ExtractEntity(obj json.RawMessage) string {
	return getStringField(obj, "line")
}

// AutorunHandler handles "autorun entry" objects
type AutorunHandler struct{}

func (h *AutorunHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *AutorunHandler) ExtractTitle(obj json.RawMessage) string {
	return "autorun"
}

func (h *AutorunHandler) ExtractEntity(obj json.RawMessage) string {
	// Try launch_string first, then image.path
	if ls := getStringField(obj, "launch_string"); ls != "" {
		return ls
	}
	return getStringField(obj, "image.path")
}

// NamedPipeHandler handles "named pipe" objects
type NamedPipeHandler struct{}

func (h *NamedPipeHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *NamedPipeHandler) ExtractTitle(obj json.RawMessage) string {
	return "pipe"
}

func (h *NamedPipeHandler) ExtractEntity(obj json.RawMessage) string {
	return getStringField(obj, "pipe")
}

// NetworkShareHandler handles "network share" objects
type NetworkShareHandler struct{}

func (h *NetworkShareHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *NetworkShareHandler) ExtractTitle(obj json.RawMessage) string {
	return "share"
}

func (h *NetworkShareHandler) ExtractEntity(obj json.RawMessage) string {
	name := getStringField(obj, "name")
	path := getStringField(obj, "path")
	if name != "" && path != "" {
		return name + " → " + path
	}
	if name != "" {
		return name
	}
	return path
}

// FirewallHandler handles "firewall rule" objects
type FirewallHandler struct{}

func (h *FirewallHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *FirewallHandler) ExtractTitle(obj json.RawMessage) string {
	return "firewall"
}

func (h *FirewallHandler) ExtractEntity(obj json.RawMessage) string {
	var rule struct {
		Name        string        `json:"name"`
		Path        string        `json:"path"`
		Protocol    string        `json:"protocol"`
		Inbound     bool          `json:"inbound"`
		LocalPorts  []interface{} `json:"local_ports"`
		RemotePorts []interface{} `json:"remote_ports"`
	}
	if json.Unmarshal(obj, &rule) != nil {
		return getStringField(obj, "name")
	}

	parts := make([]string, 0, 6)
	if rule.Name != "" {
		parts = append(parts, rule.Name)
	}
	if rule.Inbound {
		parts = append(parts, "IN")
	} else {
		parts = append(parts, "OUT")
	}
	if rule.Protocol != "" {
		parts = append(parts, rule.Protocol)
	}
	if ports := scalarSlice(rule.LocalPorts); len(ports) > 0 {
		parts = append(parts, "local:"+strings.Join(ports, ","))
	}
	if ports := scalarSlice(rule.RemotePorts); len(ports) > 0 {
		parts = append(parts, "remote:"+strings.Join(ports, ","))
	}
	if rule.Path != "" {
		parts = append(parts, rule.Path)
	}
	return truncateEntityText(strings.Join(parts, " · "), matchedEntityMaxLength)
}

func scalarSlice(values []interface{}) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if scalar := scalarValue(value); scalar != "" {
			result = append(result, scalar)
		}
	}
	return result
}

// EnvVarHandler handles "environment variable" objects
type EnvVarHandler struct{}

func (h *EnvVarHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *EnvVarHandler) ExtractTitle(obj json.RawMessage) string {
	return "env"
}

func (h *EnvVarHandler) ExtractEntity(obj json.RawMessage) string {
	variable := firstScalarField(obj, "variable", "name")
	value := getScalarField(obj, "value")
	if variable != "" && value != "" {
		return variable + "=" + value
	}
	if variable != "" {
		return variable
	}
	return value
}

// LSASessionHandler handles interactive and network logon sessions.
type LSASessionHandler struct{}

func (h *LSASessionHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *LSASessionHandler) ExtractTitle(obj json.RawMessage) string {
	if sessionType := getStringField(obj, "session_type"); sessionType != "" {
		return sessionType
	}
	return "LSA session"
}

func (h *LSASessionHandler) ExtractEntity(obj json.RawMessage) string {
	user := getStringField(obj, "user")
	domain := getStringField(obj, "domain")
	if user != "" && domain != "" {
		return domain + "\\" + user
	}
	if user != "" {
		return user
	}
	return firstScalarField(obj, "lsa_session", "server")
}

// UserHandler handles "Windows user" and "logged in user" objects
type UserHandler struct{}

func (h *UserHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *UserHandler) ExtractTitle(obj json.RawMessage) string {
	return "user"
}

func (h *UserHandler) ExtractEntity(obj json.RawMessage) string {
	// Try "user" first (Windows user), then "name" (logged in user)
	if user := getStringField(obj, "user"); user != "" {
		return user
	}
	return getStringField(obj, "name")
}

// UserProfileHandler handles "user profile" objects
type UserProfileHandler struct{}

func (h *UserProfileHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *UserProfileHandler) ExtractTitle(obj json.RawMessage) string {
	return "profile"
}

func (h *UserProfileHandler) ExtractEntity(obj json.RawMessage) string {
	// Try "user" first (more common), then "path"
	if user := getStringField(obj, "user"); user != "" {
		return user
	}
	return getStringField(obj, "path")
}

// WebHistoryHandler handles "web page visit" and "web download" objects
type WebHistoryHandler struct{}

func (h *WebHistoryHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *WebHistoryHandler) ExtractTitle(obj json.RawMessage) string {
	return "web"
}

func (h *WebHistoryHandler) ExtractEntity(obj json.RawMessage) string {
	if strings.EqualFold(getStringField(obj, "type"), "web download") {
		if path := getStringField(obj, "file.path"); path != "" {
			return path
		}
	}
	return getStringField(obj, "url")
}

// JumpListHandler handles "jump list entry" objects
type JumpListHandler struct{}

func (h *JumpListHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *JumpListHandler) ExtractTitle(obj json.RawMessage) string {
	return "jumplist"
}

func (h *JumpListHandler) ExtractEntity(obj json.RawMessage) string {
	return getStringField(obj, "path")
}

// ShellbagHandler handles "shellbag entry" objects
type ShellbagHandler struct{}

func (h *ShellbagHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ShellbagHandler) ExtractTitle(obj json.RawMessage) string {
	return "shellbag"
}

func (h *ShellbagHandler) ExtractEntity(obj json.RawMessage) string {
	return getStringField(obj, "path")
}

// AmCacheHandler handles "AmCache entry" objects
type AmCacheHandler struct{}

func (h *AmCacheHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *AmCacheHandler) ExtractTitle(obj json.RawMessage) string {
	return "amcache"
}

func (h *AmCacheHandler) ExtractEntity(obj json.RawMessage) string {
	// Try path at root level first, then check nested file.path
	if path := getStringField(obj, "path"); path != "" {
		return path
	}
	return getStringField(obj, "file.path")
}

// ShimCacheHandler handles "shim cache entry" and "shim cache" objects
type ShimCacheHandler struct{}

func (h *ShimCacheHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ShimCacheHandler) ExtractTitle(obj json.RawMessage) string {
	return "shimcache"
}

func (h *ShimCacheHandler) ExtractEntity(obj json.RawMessage) string {
	return getStringField(obj, "path")
}

// ShimCacheSummaryHandler handles aggregate shim cache metadata records.
type ShimCacheSummaryHandler struct{}

func (h *ShimCacheSummaryHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ShimCacheSummaryHandler) ExtractTitle(obj json.RawMessage) string {
	return "shim cache summary"
}

func (h *ShimCacheSummaryHandler) ExtractEntity(obj json.RawMessage) string {
	entries := getScalarField(obj, "entries")
	if entries == "1" {
		return "1 entry"
	}
	if entries != "" {
		return entries + " entries"
	}
	return getScalarField(obj, "last_known_entries")
}

// ShimDatabaseHandler handles "shim database entry" objects
type ShimDatabaseHandler struct{}

func (h *ShimDatabaseHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *ShimDatabaseHandler) ExtractTitle(obj json.RawMessage) string {
	return "shimdb"
}

func (h *ShimDatabaseHandler) ExtractEntity(obj json.RawMessage) string {
	entry := getMapField(obj, "entry")
	if len(entry) == 0 {
		if entity := firstScalarField(obj, "name", "path"); entity != "" {
			return entity
		}
		return "shim database metadata"
	}

	application := firstMapScalarBySuffix(entry, "APP_NAME")
	executable := firstMapScalarBySuffix(entry, "EXE_NAME", "WILDCARD_NAME")
	if application != "" && executable != "" && application != executable {
		return application + " | " + executable
	}
	if executable != "" {
		return executable
	}
	if application != "" {
		return application
	}
	if name := firstMapScalarBySuffix(entry, "NAME"); name != "" {
		return name
	}
	if key, value := firstMapScalar(entry); value != "" {
		return key + "=" + value
	}
	return "shim database metadata"
}

// SRUMHandler handles "SRUM Resource Usage Entry" objects
type SRUMHandler struct{}

func (h *SRUMHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *SRUMHandler) ExtractTitle(obj json.RawMessage) string {
	return "srum"
}

func (h *SRUMHandler) ExtractEntity(obj json.RawMessage) string {
	// Try "app_info" first (the app identifier), then "app"
	if app := getStringField(obj, "app_info"); app != "" {
		return app
	}
	return getStringField(obj, "app")
}

// PSModuleCacheHandler handles "PowerShell module analysis cache module entry" objects
type PSModuleCacheHandler struct{}

func (h *PSModuleCacheHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *PSModuleCacheHandler) ExtractTitle(obj json.RawMessage) string {
	return "ps-module"
}

func (h *PSModuleCacheHandler) ExtractEntity(obj json.RawMessage) string {
	return firstScalarField(obj, "command", "path")
}

// WMIHandler handles "WMI startup command" and "WMI element" objects
type WMIHandler struct{}

func (h *WMIHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *WMIHandler) ExtractTitle(obj json.RawMessage) string {
	return "wmi"
}

func (h *WMIHandler) ExtractEntity(obj json.RawMessage) string {
	return firstScalarField(
		obj,
		"command",
		"event_filter_name",
		"event_consumer_name",
		"key",
		"event_filter",
	)
}

// AntivirusHandler handles "antivirus exclusion" objects
type AntivirusHandler struct{}

func (h *AntivirusHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *AntivirusHandler) ExtractTitle(obj json.RawMessage) string {
	return "av-exclusion"
}

func (h *AntivirusHandler) ExtractEntity(obj json.RawMessage) string {
	// Try "exclusion" first (the actual exclusion path), then "path"
	if exclusion := getStringField(obj, "exclusion"); exclusion != "" {
		return exclusion
	}
	return getStringField(obj, "path")
}

// HotfixHandler handles "hotfix summary" objects
type HotfixHandler struct{}

func (h *HotfixHandler) ExtractTimestamps(obj json.RawMessage, timestamps map[string]string) []timeline.TimestampCandidate {
	return extractTimestampsFromMap(timestamps, "timestamps")
}

func (h *HotfixHandler) ExtractTitle(obj json.RawMessage) string {
	return "hotfix"
}

func (h *HotfixHandler) ExtractEntity(obj json.RawMessage) string {
	return firstScalarField(obj, "hotfix_id", "last_hotfix")
}
