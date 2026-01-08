# THOR Audit Trail Schema Hints

This document summarizes structural insights from analyzing 200,751 records (309MB) of THOR v11 audit trail logs.

## Envelope Structure

All records share a consistent top-level envelope with exactly **5 fields**:

| Field | Presence | Description |
|-------|----------|-------------|
| `id` | 100% | Unique identifier (UUID or type-prefixed path) |
| `object` | 100% | The reportable object being audited |
| `timestamps` | 100% | Object containing timestamp key-value pairs |
| `reasons` | 100% | Array of detection reasons (may be null) |
| `references` | 100% | Array of object references (may be null) |

### Envelope Stability

The envelope is **highly stable** - all 5 fields appear in every single record. This makes parsing straightforward.

## Routing Strategy

### Recommended Routing Key: `object.type`

| Candidate Key | Coverage | Cardinality | Recommendation |
|--------------|----------|-------------|----------------|
| `object.type` | **100%** | 34 | **Use this** |
| `type` | 0% | 0 | Not present at root |
| `module` | 0% | 0 | Not present |
| `kind` | 0% | 0 | Not present |
| `event` | 0% | 0 | Not present |
| `category` | 0% | 0 | Not present |

**Rationale**: `object.type` exists on 100% of records with meaningful cardinality (34 distinct values), making it the ideal routing/dispatch key.

### Object Types by Frequency

Top 10 kinds (see `kinds.json` for complete list):

| Kind | Count | % of Total |
|------|-------|------------|
| file | 109,707 | 54.6% |
| SRUM Resource Usage Entry | 26,675 | 13.3% |
| shim database entry | 26,647 | 13.3% |
| PowerShell module analysis cache module entry | 22,485 | 11.2% |
| process handle | 5,557 | 2.8% |
| environment variable | 3,583 | 1.8% |
| shim cache entry | 3,072 | 1.5% |
| log line | 824 | 0.4% |
| Windows service | 587 | 0.3% |
| scheduled task | 326 | 0.2% |

## Dynamic/Unknown Schema Subtrees

These fields contain highly variable nested structures that may need special handling:

### 1. `reasons[]` Array
Each reason has structure:
```json
{
  "type": "reason",
  "summary": "...",
  "signature": { "score", "reference", "origin", "kind", "date", "tags", "rule_name", ... },
  "matched": [ { "data", "field", "offset", "context" } ]
}
```
**Note**: `reasons` can be `null` or an array of 0-N reasons.

### 2. `object.permissions.acl[]` Array
Variable-length array of ACL entries:
```json
{ "group": "...", "access": "R|W|F|..." }
```

### 3. `object.content.elements[]` Array
For files with embedded content (scripts, config):
```json
{ "offset": 0, "data": "..." }
```

### 4. `references[]` Array
Cross-references to other objects:
```json
{
  "target_id": "File:...",
  "relation_name": "file|parent|...",
  "relation_type": "relates to|derives from|..."
}
```

### 5. EventLog-specific: `object.eventdata`
For `eventlog entry` type, the `eventdata` field contains arbitrary XML-derived key-value pairs from Windows Event Log EventData.

## Timestamp Field Inventory

Timestamp fields follow two patterns:

### 1. Top-level `timestamps` Object
Standard keys observed:
- `CREATED`, `MODIFIED`, `ACCESSED`
- `IMAGE_CREATED`, `IMAGE_MODIFIED`, `IMAGE_ACCESSED`
- `FILE_CREATED`, `FILE_MODIFIED`, `FILE_ACCESSED`
- `FIRST_RUN`, `LASTRUN`, `NEXTRUN`
- `LAST_ACCESS`, `LAST_LOGON`, `DATE_ACCESS`
- `EVENT_TIME`, `TIME`, `TIMESTAMP`

### 2. Nested in `object.*`
- `object.file_times.{created,modified,accessed}`
- `object.image.file_times.{created,modified,accessed}`
- `object.pe_info.creation_timestamp`
- `object.created` (process creation time)
- `object.link_info.{created,modified,accessed}`
- `object.start_times` (for SRUM entries)
- `object.time`, `object.timestamp` (generic)

### Timestamp Format
All timestamps use ISO 8601 format with optional fractional seconds:
- `2026-01-08T14:05:07Z`
- `2024-11-14T02:57:15.6139819Z`

## OS Detection

**Detected OS: Windows**

Indicators:
- Windows-specific paths (`C:\`, `\Windows\`, etc.)
- Windows permission model (`BUILTIN\Administrators`, `NT AUTHORITY\SYSTEM`)
- PE file analysis (`pe_info`, `.exe`, `.dll`)
- Windows-specific object types:
  - `registry key`, `registry value`
  - `Windows service`
  - `eventlog entry`
  - `shim cache entry`, `shim database entry`
  - `AmCache entry`
  - `scheduled task`
  - `WMI startup command`

No Linux-specific indicators observed in this sample.

## Cross-Reference with jsonlog-master

The `references/jsonlog-master/` directory contains the official Nextron Systems jsonlog library for THOR.

### Relevant Packages

| Package | Purpose |
|---------|---------|
| `thorlog/v3/` | V3 object type definitions (THOR 11) |
| `thorlog/parser/` | Version-aware event parser |
| `thorlog/common/` | Shared types (Event, Version, LogLevel) |

### Key Files

- **`thorlog/v3/unmarshal.go`**: Object type registry - maps `type` strings to Go structs
- **`thorlog/v3/event.go`**: `Finding` and `Message` event types
- **`thorlog/v3/file.go`**: File object definition
- **`thorlog/v3/process.go`**: Process object definition
- **`thorlog/v3/reason.go`**: Reason structure

### Format Difference: Audit Trail vs Events

The jsonlog-master library is primarily designed for **THOR events** (`THOR finding`, `THOR message`), not audit trails.

| Aspect | Standard Events | Audit Trail (this log) |
|--------|-----------------|------------------------|
| Root `type` | `"THOR finding"` or `"THOR message"` | Not present |
| Structure | Event envelope with `subject` | Direct reportable object |
| Routing | `type` field | `object.type` field |
| Use case | Detections/alerts | Full forensic inventory |

The audit trail format exposes **reportable objects** directly at the root level, rather than wrapping them in a Finding/Message envelope. The object types (file, process, etc.) match those defined in `thorlog/v3/`, but the outer envelope differs.

### Parsing Strategy

For audit trail logs:
1. Parse JSON line
2. Extract `object.type` as routing key
3. Use type-specific Go structs from `thorlog/v3/` for the `object` field
4. Handle `reasons`, `references`, `timestamps` generically (they use consistent schemas)

## Summary for Future Development

When building THOR Lens features:

1. **Routing**: Always dispatch on `object.type`
2. **Envelope**: Trust the 5-field envelope structure
3. **Timestamps**: Check both `timestamps.*` and nested `object.*.file_times.*`
4. **Nullability**: Handle `reasons: null` and `references: null`
5. **Dynamic content**: Treat `reasons[].matched`, `object.permissions.acl`, and eventlog EventData as schema-less
6. **Reuse**: The `thorlog/v3/*.go` structs define object fields - reuse for type-safe parsing

