package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/storage"
	"github.com/NextronSystems/thor-lens/internal/timeline"
)

// apiContractKeysFile lists, for each TypeScript interface in
// web/src/api/types.ts, every JSON key the server can send for it. This test
// keeps the list equal to the Go encoding; web/src/api/contract.test.ts fails
// when types.ts declares a key that is not on the list.
var apiContractKeysFile = filepath.Join("..", "..", "web", "src", "api", "contractKeys.json")

func TestAPIContractKeysMatchTheGoEncoding(t *testing.T) {
	data, err := os.ReadFile(apiContractKeysFile)
	if err != nil {
		t.Fatal(err)
	}
	var listed map[string][]string
	if err := json.Unmarshal(data, &listed); err != nil {
		t.Fatalf("parse %s: %v", apiContractKeysFile, err)
	}
	encoded := map[string][]string{
		"ServerAppState":        encodedKeys(t, serverAppState{}),
		"CasesElsewhere":        encodedKeys(t, CasesElsewhere{}),
		"CaseSummary":           encodedKeys(t, caseSummary{}),
		"CaseRemovalPreview":    encodedKeys(t, caseRemovalPreview{}),
		"CaseWorkCounts":        encodedKeys(t, storage.CaseWorkCounts{}),
		"ImportJob":             encodedKeys(t, importJobDTO{}),
		"MCPInfo":               encodedKeys(t, mcpSetupDTO{}),
		"NetworkIngestResponse": encodedKeys(t, ingestionServiceDTO{}),
		"NetworkIngestSnapshot": encodedKeys(t, ingestionSnapshotDTO{}),
		"IngestReceiverLimits":  encodedKeys(t, ingest.Limits{}),
		// The receiver snapshot and the case metadata share these interfaces.
		"IngestScanSummary":   encodedKeys(t, ingest.ScanSummary{}, timeline.IngestionScanMeta{}),
		"IngestSourceSummary": encodedKeys(t, ingest.SourceSummary{}, timeline.IngestionSourceMeta{}),
		"CaseIngestionMeta":   encodedKeys(t, timeline.IngestionMeta{}),
		// GET /api/cases/{name}/received-logs.
		"ReceivedLogsResponse": encodedKeys(t, receivedLogsResponse{}),
		"ReceivedLogInfo":      encodedKeys(t, receivedLogDTO{}),
		// GET /api/cases/{name}/received-logs/files/{file}/init.
		"ScanInitResponse": encodedKeys(t, scanInitResponse{}),
		"ScanInitMessage":  encodedKeys(t, scanInitMessageDTO{}),
		"CaseMeta":         metaResponseKeys(t),
		// The rows of /api/events and /api/event/{id}; EventDetail extends
		// EventSummary.
		"EventDetail":  encodedKeys(t, storage.EventRow{}),
		"AIAssessment": encodedKeys(t, storage.AIAssessment{}),
		// GET /api/event/{id}/process-tree.
		"ProcessTreeResponse": encodedKeys(t, processTreeResponse{}),
		"ProcessTreeNode":     encodedKeys(t, storage.ProcessTreeNode{}),
		// GET /api/systems, GET /api/system-tree and
		// GET /api/event/{id}/system-location.
		"SystemsResponse":    encodedKeys(t, systemsResponse{}),
		"SystemScan":         encodedKeys(t, storage.SystemScan{}),
		"SystemTreeResponse": encodedKeys(t, systemTreeResponse{}),
		"SystemTreeNode":     encodedKeys(t, storage.SystemTreeNode{}),
		"SystemLocation":     encodedKeys(t, storage.SystemLocation{}),
		// GET /api/system-sections and GET /api/system-list.
		"SystemSectionsResponse": encodedKeys(t, systemSectionsResponse{}),
		"SystemSection":          encodedKeys(t, storage.SystemSection{}),
		"SystemListResponse":     encodedKeys(t, systemListResponse{}),
		"SystemListColumn":       encodedKeys(t, storage.SystemListColumn{}),
		"SystemListRow":          encodedKeys(t, storage.SystemListRow{}),
		// GET /api/muted-reasons and GET /api/reason-rules.
		"MutedReasonsResponse": encodedKeys(t, mutedReasonsResponse{}),
		"MutedReason":          encodedKeys(t, storage.MutedReason{}),
		"ReasonRulesResponse":  encodedKeys(t, reasonRulesResponse{}),
		"ReasonRule":           encodedKeys(t, reasonRuleDTO{}),
		// GET /api/rules, GET /api/rules/objects and GET /api/rules/detail.
		"RulesResponse":       encodedKeys(t, rulesResponse{}),
		"Rule":                encodedKeys(t, ruleDTO{}),
		"RuleBands":           encodedKeys(t, storage.RuleBands{}),
		"RuleHost":            encodedKeys(t, storage.RuleHost{}),
		"RuleRef":             encodedKeys(t, storage.RuleRef{}),
		"RuleObjectsResponse": encodedKeys(t, storage.RuleObjects{}),
		"RuleObject":          encodedKeys(t, storage.RuleObject{}),
		"RuleDetail":          encodedKeys(t, storage.RuleDetail{}),
		"RuleImpact":          encodedKeys(t, storage.RuleImpact{}),
		"RuleFolder":          encodedKeys(t, storage.RuleFolder{}),
		"RuleCount":           encodedKeys(t, storage.RuleCount{}),
		"RuleTypeCount":       encodedKeys(t, storage.RuleTypeCount{}),
		"RuleAbout":           encodedKeys(t, storage.RuleAbout{}),
		// GET /api/event/{id}/investigation.
		"EventInvestigation":          encodedKeys(t, eventInvestigationResponse{}),
		"EventInvestigationDimension": encodedKeys(t, eventInvestigationDimension{}),
		// GET /api/event/{id}/process.
		"ProcessDetail":        encodedKeys(t, storage.ProcessDetail{}),
		"ProcessConnection":    encodedKeys(t, storage.ProcessConnection{}),
		"ProcessHandle":        encodedKeys(t, storage.ProcessHandle{}),
		"ProcessMemoryFinding": encodedKeys(t, storage.ProcessMemoryFinding{}),
		"ProcessMemorySection": encodedKeys(t, storage.ProcessMemorySection{}),
		"ProcessRelatedGroup":  encodedKeys(t, storage.ProcessRelatedGroup{}),
		// The values of /api/tags?include=origin.
		"TagOriginCounts": encodedKeys(t, storage.TagOriginCounts{}),
		// An entry of the receiver session's health_acknowledgements.
		"IngestHealthAcknowledgement": encodedKeys(t, timeline.IngestionHealthAcknowledgement{}),
	}
	for name, keys := range encoded {
		if added, removed := keyDifference(keys, listed[name]), keyDifference(listed[name], keys); len(added)+len(removed) > 0 {
			t.Errorf("%s: the server also sends %q and no longer sends %q; update %s and web/src/api/types.ts",
				name, added, removed, apiContractKeysFile)
		}
	}
	for name := range listed {
		if _, ok := encoded[name]; !ok {
			t.Errorf("%s lists %s, which this test does not encode", apiContractKeysFile, name)
		}
	}
}

// encodedKeys returns the top-level JSON keys of the values with every field
// set, so that omitempty fields count too.
func encodedKeys(t *testing.T, values ...any) []string {
	t.Helper()
	keys := map[string]bool{}
	for _, value := range values {
		filled := reflect.New(reflect.TypeOf(value)).Elem()
		fillEveryField(filled)
		data, err := json.Marshal(filled.Interface())
		if err != nil {
			t.Fatalf("encode %T: %v", value, err)
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(data, &object); err != nil {
			t.Fatalf("decode %T: %v", value, err)
		}
		for key := range object {
			keys[key] = true
		}
	}
	return slices.Sorted(maps.Keys(keys))
}

// metaResponseKeys returns the keys of an /api/meta response. HandleMeta
// builds a map, so every key is present for every case.
func metaResponseKeys(t *testing.T) []string {
	t.Helper()
	mux := newFleetCaseHost(t, 1)
	response := serveSetupRequest(mux, httptest.NewRequest(http.MethodGet, "/api/meta", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("GET /api/meta status = %d: %s", response.Code, response.Body.String())
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &object); err != nil {
		t.Fatalf("decode /api/meta: %v", err)
	}
	return slices.Sorted(maps.Keys(object))
}

// fillEveryField sets every exported field reachable from value to a
// non-empty value.
func fillEveryField(value reflect.Value) {
	switch value.Kind() {
	case reflect.Pointer:
		value.Set(reflect.New(value.Type().Elem()))
		fillEveryField(value.Elem())
	case reflect.Struct:
		if value.Type() == reflect.TypeFor[time.Time]() {
			value.Set(reflect.ValueOf(time.Unix(1, 0).UTC()))
			return
		}
		for i := range value.NumField() {
			if value.Type().Field(i).IsExported() {
				fillEveryField(value.Field(i))
			}
		}
	case reflect.Slice:
		// Raw JSON must be JSON to be encoded.
		if value.Type() == reflect.TypeFor[json.RawMessage]() {
			value.Set(reflect.ValueOf(json.RawMessage(`{}`)))
			return
		}
		value.Set(reflect.MakeSlice(value.Type(), 1, 1))
		fillEveryField(value.Index(0))
	case reflect.Map:
		value.Set(reflect.MakeMap(value.Type()))
		key := reflect.New(value.Type().Key()).Elem()
		fillEveryField(key)
		element := reflect.New(value.Type().Elem()).Elem()
		fillEveryField(element)
		value.SetMapIndex(key, element)
	case reflect.String:
		value.SetString("x")
	case reflect.Bool:
		value.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		value.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		value.SetUint(1)
	case reflect.Float32, reflect.Float64:
		value.SetFloat(1)
	}
}

// keyDifference returns the keys of left that right does not have.
func keyDifference(left, right []string) []string {
	var missing []string
	for _, key := range left {
		if !slices.Contains(right, key) {
			missing = append(missing, key)
		}
	}
	return missing
}
