# THOR Lens

THOR Lens is a local forensic timeline viewer and investigation workspace for
THOR audit logs. It imports or receives THOR evidence, serves a fast web UI for
timeline and assessment-aware case review, and keeps analyst decisions and AI
work separate from the immutable evidence.

## Two Modes

THOR Lens is one program that runs in two modes. One rule separates them:

- A **workstation** works on THOR logs that an analyst imports from files, and
  only that analyst's system reaches it.
- A **service** is THOR Lens with other systems taking part: they send it
  their THOR scans over the network, or they reach its web interface and MCP,
  or both.

![Workstation or service, THOR Lens at a glance: the two modes compared by typical use, start, evidence, who reaches them, sign-in, AI clients, start page and what only each has, above what both share](images/modes-compared.svg)

| | Workstation | Service |
|---|---|---|
| For | An analyst who examines THOR logs on their own system | A team or AI agents that work on the scans of many systems |
| Start | `./thorlens serve` | The [container image](#container-image), or `./thorlens serve --ingest-listen 0.0.0.0:9443 --bind-address 0.0.0.0` |
| Evidence comes from | Files, imported in the browser or with `thorlens import` | THOR scans that send their log to the [network receiver](#network-ingestion); files as well |
| Web interface and MCP | On `127.0.0.1`, without a login | On the network, with the [access token](#serving-on-a-network); on `127.0.0.1` when only the receiver is on |
| Main interface | The web interface | MCP for AI clients; the web interface shows the receiver and the case |

![The two modes of THOR Lens: a workstation in blue, a service in green, on one shared core](images/modes.svg)

### Which mode do I use?

| You want to | Mode | Start |
|---|---|---|
| Examine the THOR log of one system, or the logs of a few, that you have as files | Workstation | `./thorlens serve`, then **Import logs** |
| Reopen a case you imported earlier and continue | Workstation | `./thorlens serve`, then **Open case** |
| Let a local AI client (Codex, Claude Code) work on a case on your own system | Workstation | `./thorlens serve`, then **Connect AI** |
| Collect the scans of many systems as THOR runs on them | Service | The container image, or `--ingest-listen` |
| Give a team or AI agents on other systems access to a case | Service | The container image, or `--bind-address` |
| Run THOR Lens on a server, in Docker, for longer than one investigation | Service | The container image |

A workstation has no network receiver: its start page offers the importer,
the saved cases and **Connect AI**, and nothing about receiving. Start THOR
Lens as a service to receive scans. A service imports files too, so a case can
hold received scans and imported logs side by side.

The mode is not a setting. It follows from two options of `thorlens serve`:
THOR Lens is a service when the network receiver is on (`--ingest-listen`) or
when the web interface and MCP listen beyond loopback (`--bind-address`), and
a workstation otherwise. Everything else, from the importer to the MCP tools,
is the same code in both. `GET /api/app-state` reports the mode as
`operating_mode`. Its `mode` field is something else: whether a case is open
(`ready`) or not (`setup`).

THOR Lens says which mode it runs in, in the color of the diagram: **blue**
for a workstation, **green** for a service.

- The start output of `thorlens serve` names it in its first line,
  `workstation mode` or `service mode`, with who reaches the web interface.
- The web interface names the mode in its toolbar, with the mode's icon in
  the mode's color, on every view.
- The start page lists its tasks in a sidebar: a service's the network
  receiver and **Connect AI** first, a workstation's the importer. Below the
  tasks the sidebar names the mode, with what reaches the web interface and
  MCP, whether it asks for the access token, and how evidence arrives;
  **About this mode** says what the mode is. The status bar at the bottom of
  the window says where to connect, whichever task is shown: the address THOR
  sends scans to and the MCP endpoint for AI clients, each with its status.
- The address of a service (`http://<host>:8080/`) shows the start page, also
  while a case is open, such as the receiver's: the page names the open case,
  and **Return to active analysis** opens it. A workstation with an open case
  shows the case. A reload or a link inside a case stays in the case in both
  modes, because its address names the case and the view.

A service whose receiver is on while its web interface stays on `127.0.0.1`
(`./thorlens serve --ingest-listen <address>:9443`) asks for no access token:
only its own system reaches the web interface and MCP. Earlier versions called
that a workstation.

## What It Does

- Imports THOR v11 audit trail JSONL and THOR JSON logs v3 and v2; see
  [Supported log formats](#supported-log-formats).
- Supports single files, multiple files, directories, and Gzip (`.gz`) or Zstandard (`.zst`, `.zstd`) compressed logs.
- Receives THOR JSON Log v3 and v2 streams over TCP or TLS and tracks each host/scan
  attempt independently through receiving, complete, partial, or unknown
  states while retaining reported THOR errors separately.
- Starts without an open case so audit trails can be imported and saved cases can be opened directly in the browser.
- Expands one source record into multiple timeline events when several timestamps are present.
- Stores immutable timeline evidence in partitioned Parquet queried through DuckDB.
- Stores mutable analyst work, including tags, comments, bookmarks, selections,
  settings, exclusions, and human case dispositions, in SQLite.
- Persists structured AI assessments with one of four verdicts (`malicious`,
  `suspicious`, `benign`, or `unknown`), confidence, evidence references, and
  complete run/model/schema provenance.
- Persists agent run history, investigation traces, and statistics in a per-case SQLite database.
- Serves a local React UI with case setup, timeline filtering, explicit
  untimed/outlier handling, reference drill-down, four assessment-aware Case
  lanes, keyboard navigation, report exports, scenario editing, and agent run
  monitoring.
- Exposes a local MCP server so compatible AI clients can query and annotate the open case, with copy-ready local and SSH-tunnel setup guidance in the web UI.

## Documentation

- [`docs/README.md`](docs/README.md) indexes the focused documentation.
- [`docs/product-vision.md`](docs/product-vision.md) explains the investigative
  model and evidence-first design.
- [`docs/timeline-ui.md`](docs/timeline-ui.md) explains setup, Timeline, Case,
  System, Agent Management, and keyboard controls.
- [`docs/network-ingestion.md`](docs/network-ingestion.md) covers direct THOR
  reception, completeness, cleanup, and finalization.
- [`docs/MCP.md`](docs/MCP.md) is the complete MCP transport, remote-access, and tool reference.
- [`docs/agents/config.md`](docs/agents/config.md) covers model providers,
  reliability, context limits, and data handling.
- [`scenarios/README.md`](scenarios/README.md) is the canonical scenario-schema
  reference; [`docs/agents/scenarios.md`](docs/agents/scenarios.md) covers
  editing, execution, and evaluation.
- [`docs/test-data.md`](docs/test-data.md) describes the approved shared audit
  trail, demo logs, fixtures, and ground truth.
- [`docs/operations.md`](docs/operations.md) covers the data directory,
  upgrades, backups, sizing, and hardening.

## Screenshots

### Timeline Explorer

![THOR Lens timeline explorer: the histogram of a case above its table of events](images/timeline-explorer.png)

### Assessment-aware Case Review

![THOR Lens Case review: events with an analyst's verdicts, comments and tags](images/case-review.png)

### Service Start Page

![THOR Lens service start page: the mode, the open case, and where THOR and AI clients connect](images/service-start.png)

### Network Receiver

![THOR Lens network receiver: received scans with their module progress, among them a complete scan, running scans and a Thunderstorm service with a collection](images/network-receiver.png)

### System and Scan Details

![THOR Lens scan details: below the row of a received scan, the system it ran on and how THOR was started](images/scan-details.png)

### Live View

![THOR Lens live view: the service in the middle and the hosts that send scans around it, sending, quiet, without data, stopped after an error and complete](images/live-view.png)

The timeline and the Case review show the
[approved shared audit trail](testdata/audit/README.md#the-approved-shared-audit-trail).
The hosts of the four service pictures, their systems and their findings are
invented.

## Prerequisites

| Requirement | Version | Notes |
|-------------|---------|-------|
| Go | 1.26+ | Required by `go.mod`, which pins the `go1.26.11` toolchain; an older Go 1.26 downloads it on first use |
| C compiler | gcc or clang; MinGW-w64 gcc on Windows | DuckDB and SQLite are linked through cgo |
| Node.js | `^20.19.0` or `>=22.12.0` | Required by Vite 8 and the React plugin |
| npm | Version bundled with a compatible Node.js release | Used by the frontend build |
| Make | any recent version | Optional, but all common workflows use `make` |

## Quick Start

```bash
git clone https://github.com/Nextron-Labs/thor-lens.git
cd thor-lens

make build

./thorlens serve
```

Open [http://127.0.0.1:8080](http://127.0.0.1:8080).

Select one or more THOR logs in the browser, review the suggested case name, and
start the import. All selected files form one atomic case, so multi-host reports
can be reviewed together. THOR Lens shows aggregate upload progress and the file
currently being processed, preserves the case below `./cases/`, and opens the
timeline only after every input has imported successfully. Use **Close case…** in the
case-name menu of the timeline header to close the case and return to the selector,
or **Switch case…** to close it and open another saved case in one step;
closing a case does not delete it. From the selector, saved cases can be reopened
or permanently deleted after reviewing a detailed warning. See
[Managing cases](#managing-cases) for the difference between closing and deleting
a case.

In **Open an existing case**, cases with one known host have an expandable
**System & scan details** row. It reads the latest recorded THOR `Init` startup
information to show the operating system, hardware, network addresses, scanner
versions, and scan settings. Details load when expanded and are available for
existing imports without reimporting or opening the case. Cases with several
hosts or an unknown host do not show this single-system summary; older logs
without startup information show an empty-state explanation.

The command-line import workflow remains available for scripts and batch work:

```bash
./thorlens import --log ~/Downloads/thor_audit_2024-01-15.jsonl --case investigation1
./thorlens serve --case ./cases/investigation1
```

`thorlens` prints an error as one `Error: ...` line on stderr and exits with `1`
when a command fails, for example on a missing log file, an existing case, or an
interrupted import. A mistake in the command line exits with `2`: an unknown
command or flag, a missing or invalid flag value, an invalid combination of
flags, or an argument that is not a flag. The command's usage follows the error
for an unknown command or flag, a flag value of the wrong type, a missing
required flag, and an unexpected argument.

`make build` builds the web UI and the main `thorlens` binary. The web UI build
is not committed: `make build` writes it to `internal/server/static/dist/`,
which Git ignores, and embeds it in the binary. A plain `go build ./cmd/thorlens`
or `go install ./cmd/thorlens` in the clone needs no Node.js, but that binary
serves a page at `/` that says it was built without its web interface, and logs
a warning when it starts; the HTTP API and MCP work as usual. Build the
standalone agent CLI separately with:

```bash
make build-agents
```

The Go module path, `github.com/NextronSystems/thor-lens`, is not the address
of the repository, `github.com/Nextron-Labs/thor-lens`. Build from a clone.
`go install github.com/Nextron-Labs/thor-lens/cmd/thorlens@latest` fails
because the module declares the other path, and
`go install github.com/NextronSystems/thor-lens/cmd/thorlens@latest` works only
with read access to the private repository and
`GOPRIVATE=github.com/NextronSystems/thor-lens`, through GitHub's redirect.
It downloads the whole module, the 65 MB test log in `testdata/audit/`
included, and builds the binary without its web interface.

## Supported Log Formats

THOR Lens reads newline-delimited JSON written by THOR, plain or compressed
with Gzip (`.gz`) or Zstandard (`.zst`, `.zstd`), and detects the format from
the content. The table names every THOR output and whether Lens accepts it as
a file import and on the [network receiver](#network-ingestion).

| Format | How THOR produces it | File import | Network receiver |
|---|---|---|---|
| THOR 11 audit trail | THOR 11 with `--audit-trail`; default name `<hostname>_thor_audit_<time>.jsonl.zst` | **Supported**: full timeline from the timestamps of every object | Not supported: THOR writes it to a file only |
| THOR JSON log v3 | THOR 11 default output, `<hostname>_thor_<time>.jsonl`; sent with `--remote-log <host>:<port>:JSON:TCP` | **Supported**: full timeline from the timestamps of the assessed objects | **Supported** (`JSON` and `SYSLOGJSON`, over `TCP` or `TCPTLS`) |
| THOR JSON log v2 | THOR 10 with `--jsonfile --jsonv2`; sent with `--syslog <host>:<port>:JSON:TCP --jsonv2` | **Supported with limits**, see below | **Supported with the same limits** (`JSON` and `SYSLOGJSON`, over `TCP` or `TCPTLS`) |
| THOR JSON log v1 | THOR 10 with `--jsonfile` alone; the default JSON schema of THOR 10 | **Not supported** | Not supported |
| THOR 10 audit trail | THOR 10 with `--audit-trail` (experimental, another schema) | Not supported | Not supported |
| THOR text log | THOR 10 default output (`.txt`); THOR 11 with `--text` | Not supported | Not supported |
| Syslog in `DEFAULT`, `CEF` or `SYSLOGKV` format, or over UDP | `--syslog` (THOR 10) or `--remote-log` (THOR 11) with one of these formats | — | Not supported |
| HTML report, hash list and statistics CSV | written next to the logs by THOR 10 and THOR 11 | Not supported | Not supported |

The network receiver also takes the log of a THOR Thunderstorm service, in
either JSON version. It lists the findings of each host that submitted files
as a Thunderstorm collection, which is not a scan of that host; see
[THOR Thunderstorm](docs/network-ingestion.md#thor-thunderstorm).

JSON log v2 is the format to use with THOR 10. Lens reads its records as scan
output rather than as a forensic timeline:

- every record becomes one event at the time THOR logged it (`LOGGED`); the
  timestamps of the assessed file, process, or registry key do not position it;
- the object type is the THOR module, such as `Filescan` or `ProcessCheck`, so
  the views and MCP tools that select `file`, `process`, or `registry` objects
  do not find these events;
- a file import does not track v2 scans for completion, so population
  analysis has no denominator for them. The network receiver does: it reads
  the `Thor Scan finished` record and compares THOR's totals of alerts,
  warnings, notices and errors with the records it received.

Search, scores, levels, hostnames, and scan IDs work as for v3, and the
reasons are kept with each record.

These statements come from v2 logs that THOR 11 wrote in its legacy formats.
Lens has not been tested with logs of a THOR 10 installation.

JSON log v1 holds a finding's object and its reasons as numbered top-level
fields (`file`, `md5`, `reason_1`, `subscore_1`, …). Lens does not map that
layout. A record without `log_version` and without the v3 `meta` envelope is
read as v1, because v2 and v3 records always name their version. An import
that includes a v1 file fails and names the file; see
[Import rejects a THOR JSON log v1](#import-rejects-a-thor-json-log-v1).

## Importing Logs

The importer auto-detects the [supported formats](#supported-log-formats):

- THOR v11 audit trail JSONL: records with `id`, `object`, timestamps, reasons, and references.
- THOR JSON logs v2 and v3: records with hostname, level, module, and message fields. For v3, `meta.time` is retained as observation time while schema-defined subject timestamps position evidence on the timeline.

For standard JSON log v3, THOR Lens never treats `meta.time` as proof that the
assessed object changed at scan time. It retains that value as `observed_at` and
uses an explicit `subject.type` mapping for occurrence, artifact, and scheduled
timestamps. A source record can therefore expand into several timeline points.
Assessments without a suitable subject timestamp remain searchable as
`UNTIMED`; `THOR message` records are kept separately as observation-only scan
activity. Compiler-header, link-target, arbitrary payload dates, and known
zero/sentinel values are not promoted to timeline time.

Newer THOR v11 audit trails can mix `THOR audit message` startup/report entries
with `THOR audit record` assessments. Their `log_version` field does not change
the input format. Lens preserves the structured `Init` system and invocation
information and uses its hostname and scan ID for subsequent records in that
input file. Messages before that information arrives remain unattributed.
The audit fallback timestamp `timestamps.OBSERVED` is retained as `observed_at`;
it records when THOR assessed the object, not when the underlying activity
occurred. Such assessments display as **Observed only** when no usable timeline
timestamp exists. Legacy records without timestamps remain supported.
When a `THOR audit record` envelope has no other timestamp, Lens reads the
object only through the standard v3 subject mapping above, so compiler-header,
certificate and other payload dates do not position it. Legacy records
without the `type` envelope field still fall back to any timestamp-like
object field.
Epoch and other zero/sentinel values in the new audit envelope are excluded
from timeline placement while the original record is preserved. An epoch date
can be stored deliberately in archive metadata; it does not by itself prove
that a timestamp was missing. THOR's unset times are excluded in every format,
including legacy audit records: the unset Windows time
`2185-07-21T23:34:33.709551616Z`, the unset OLE date `1899-12-30T00:00:00Z`,
which a scheduled task without a next run reports, and the unset DOS date
`1979-11-30T00:00:00Z` of an archive member whose date fields are zero, also
where THOR decoded them in local time (`1979-11-30T00:00:00+01:00` for a CAB
member). The earliest DOS date, `1980-01-01T00:00:00Z`, stays on the timeline:
archivers write it on purpose, and files extracted from such archives keep it as
their modification time.

In some logs of hosts that are not on UTC, the `timestamps` of a legacy audit
record hold the local wall clock of a time marked `Z`, while the object states
the same time with its real offset: `"LASTRUN":"2026-06-02T18:24:07Z"` next to
`"last_run":"2026-06-02T18:24:07-07:00"`. The importer compares each such time
with the object field that holds it. If the envelope has the field's
wall clock, the row sits at the instant the field states
(`2026-06-03T01:24:07Z`), to the second as in the envelope; `raw_record` keeps
both values. If the envelope has the field's instant, nothing changes. A time
without such a field, or whose field shows another time, keeps its value: nothing
proves it wrong. `meta.json` reports `legacy_envelope_times_moved` and, for the
same input files, `legacy_envelope_times_unchecked`; a file with no moved time
adds nothing to either, and a live case does not count them. The offset is never
guessed: one file holds several (daylight saving time) as well as times that are
UTC in the object too, and `--log-timezone` plays no part.
An observation time (`meta.time`, an audit message `time` or
`timestamps.OBSERVED`) outside 1677-09-22 to 2262-04-11 UTC cannot be stored.
Lens leaves it out of `observed_at` and reports an `invalid_timestamp` import
diagnostic, as for an unreadable one; the rest of the record is imported.

Audit records list their reasons but carry no total score, so Lens derives
`score` from the reason scores with THOR's documented formula, the scores
sorted in descending order:
`100 * (1 - (1 - s0/100/2^0) * (1 - s1/100/2^1) * ...)`. For a THOR 11 scan
written both as an audit trail and as a standard log, this reproduces THOR's
own score for every assessment with reasons. Reasons with a zero or negative
score, such as THOR's false-positive filters, are left out because THOR does
not document how it combines them, so such a record can show a higher score
than THOR reports for the same object. Standard JSON logs keep THOR's
`score` as logged.

The existing API fields `untimed_rows` and `fully_untimed_rows` describe missing
**timeline** time; assessments counted there may still have `observed_at`.
Audit Report counts are preserved but cannot establish complete assessment
coverage because the audit includes objects outside the standard finding counts.

Examples:

```bash
# One file
./thorlens import --log ~/Downloads/thor_audit_2024-01-15.jsonl --case investigation1

# Multiple files in one cross-host case
./thorlens import --log ./host1.json --log ./host2.json --case campaign

# All supported files directly in a directory
./thorlens import --log-dir ./scan-outputs --case campaign

# Gzipped input and more workers
./thorlens import --log ./audit.jsonl.gz --case investigation1 --workers 8

# Import a Zstandard-compressed THOR v11 audit trail
./thorlens import --log ./audit.jsonl.zst --case investigation1

# Interpret zone-less log-line timestamps in the evidence host's timezone
./thorlens import --log ./audit.jsonl.gz --case investigation1 --log-timezone Europe/Berlin

# Replace an existing case after a successful staged import; the previous case
# stays next to it as ./cases/.replaced-investigation1-<UTC time>
./thorlens import --log ./audit.jsonl --case investigation1 --replace

# Replace it and delete the previous case, including its tags and comments
./thorlens import --log ./audit.jsonl --case investigation1 --replace --discard-previous
```

For `import`, `--case` is a case name, not a path. The importer creates the case
below `--cases-dir`, which defaults to `./cases/`, so `--case investigation1`
writes to `./cases/investigation1/` unless a different case root is supplied.

The import writes into a hidden staging directory and publishes the case only
after every file has been written and synced to disk. Ctrl-C or `SIGTERM` stops
an import that is still running: it deletes the staging directory, creates no
case, and leaves the case that `--replace` would have replaced as it was. A
second Ctrl-C or `SIGTERM` exits at once and leaves the staging directory
behind (see [Hidden directories in the cases directory use disk
space](#hidden-directories-in-the-cases-directory-use-disk-space)).

Import options:

| Option | Description |
|--------|-------------|
| `--log, -l` | Path to a THOR log file. Repeat `--log` for each file. A comma is part of the path, so `--log a.jsonl,b.jsonl` names one file. |
| `--log-dir` | Import all supported log files from a directory. |
| `--case, -c` | Case name. Required. This is not a filesystem path and cannot contain path separators. A new case name must also be a valid Windows folder name, as for browser imports: no `< > : " \| ? *`, no trailing period, and no device name such as `CON` or `LPT1`. It must not contain `[`, `]` or `=` either, which the query engine reads as a file pattern or as a column. An existing case with such a name can still be replaced. |
| `--cases-dir` | Directory in which to create the case. Default: `./cases`. |
| `--workers, -w` | Number of parallel workers, from `1` to `64`. Default: `4`. |
| `--replace` | Replace an existing case after the staged import succeeds. The previous case directory, with its tags and comments, is kept; see [Replacing a case](#replacing-a-case). |
| `--discard-previous` | With `--replace`, delete the previous case after the new one is published instead of keeping it. Requires `--replace`. |
| `--log-timezone` | Timezone for extracted log-line timestamps without an offset. Accepts an IANA name such as `Europe/Berlin` or `Local`. Default: `Local`. |

Imported cases are written below `<cases-dir>/<name>/`.

`--log-dir` scans the named directory non-recursively. It accepts `.jsonl`,
`.json`, and `.log` files, including `.gz`, `.zst`, and `.zstd` copies. When an
uncompressed file and compressed copies share the same path before the
compression suffix, THOR Lens keeps the uncompressed path. If only compressed
copies are present, it keeps the first selected copy and imports that source once.

The content, not the name, decides whether a file is decompressed: Gzip and
Zstandard data are recognized by their signature, so a Gzip file named `.jsonl`
or a Zstandard file named `.gz` imports normally. A file named `.gz`, `.zst`,
or `.zstd` whose content has no compression signature is rejected with `the
name ends in .gz, but the content is not Gzip data`; rename it if it is plain
text. A Gzip file may hold several members, and zero bytes after the last
member, as tape and block-device copies add, are ignored. Any other data after
the last member, or a truncated file, fails the import with the file and the
line, for example `read audit.jsonl.gz line 1037: gzip data is truncated:
unexpected EOF`.

Input is read as UTF-8. A file that starts with a UTF-16 byte order mark, such as
the output of a Windows PowerShell `>` redirect, is rejected; convert it first.
A UTF-8 byte order mark at the start of a file, as Notepad and `Out-File` write
it, is ignored. Empty and whitespace-only lines are not records: the importer
skips them, reports them as blank lines in the import summary and as
`blank_lines` in `meta.json`, and still counts them in the line numbering, so
`source_line` matches the file. An import in which no input has a non-blank line
fails with `no input records found`, like an import of empty files.
A line that is not a THOR record is kept as an unparsed record, but an import in
which no line is a THOR record fails with `no THOR records found` and the files
it read, and publishes nothing: such input is not a THOR log. Next to an input
with THOR records, a file without any is imported as unparsed records.
Binary input is rejected, alone or next to other files: a file whose first
8 KiB, after Gzip or Zstandard decoding, hold a NUL byte between two other bytes
of a line, such as a ZIP, TAR, 7-Zip, XZ, or Bzip2 archive, an executable, or
UTF-16 or UTF-32 text without a byte order mark, fails the import with `binary
input is not supported` and the file. Zero bytes at the start or the end of a
line, as block padding and torn writes leave them, are not binary data, and a
NUL byte further on only makes its line an unparsed record.
Other bytes that are not valid UTF-8 are stored as the Unicode replacement
character (U+FFFD) in every text column, including `raw_record`, so a stray byte
cannot make a case unreadable. `source_file` and `source_line` still identify the
original record.

A line longer than 64 MiB is not loaded into memory. The importer reads past it
and stores it as one unparsed record that keeps the SHA-256 of the whole line and
its first and last 1 KiB, with an `oversize_line` import diagnostic that gives the
line's length. Format detection skips such a line. The other lines keep their
line numbers and event IDs.

A record yields one timeline row per time it names, and every row carries the
whole raw record. A record that names more than 64 times keeps the rows of its
first 64, in time order, and gets a `row_limit` import diagnostic that says how
many rows it had and how many were dropped; its `raw_record` still holds every
time. Real THOR logs have at most 8 rows per record. Network-received cases
apply the same limit.

The importer writes events to Parquet one month at a time, in row groups of at
most 10,000 rows or about 64 MiB of text, whichever comes first. When the months
it has not written yet hold about 256 MiB together, it writes the largest of
them out, so logs with wide records or dates spread over many months do not
need more memory than that for their events. The scan evidence in `meta.json`
is counted while the lines are read, not kept per record.

Each input must be a regular file or a symbolic link to one. Named pipes,
`/dev/stdin`, process substitution such as `<(...)`, and devices are rejected,
because the importer opens every input twice: once to detect its format and once
to import it.

The browser importer also accepts multiple files in one case. Source filenames
must be unique within that upload; plain, Gzip, and Zstandard copies with the
same logical name are treated as the same source and must not be selected together.

For audit-trail objects of type `log line`, the importer also recognizes a
strict set of common timestamp prefixes and Apache/nginx access-log timestamps.
These rows use the distinct time kind `LOG_TIME_EXTRACTED`; timestamps supplied
by THOR or structured object fields always take precedence. Explicit UTC offsets
are honored, also after one space (`2026-07-20 11:41:18 +0200`), known UTC log
formats are handled as UTC, and other zone-less prefixes use `--log-timezone`
before being normalized to UTC.

When daylight saving time starts, an hour of local time is skipped; when it
ends, an hour is repeated. A zone-less time in such an hour is read with the UTC
offset in effect before the change, as RFC 5545 does. In `Europe/Berlin`, the
skipped `2026-03-29 02:30` becomes `01:30Z` (03:30 CEST), and the repeated
`2026-10-25 02:30` becomes its first occurrence, `00:30Z` (02:30 CEST), not
`01:30Z`. Lines from the second pass through a repeated hour therefore sort an
hour early. Each such record is imported with an `ambiguous_local_time`
diagnostic that states the instant used, and counts as imported with warnings.
Unlike other import diagnostics, it does not lower the health of a THOR v3
scan, so a completed scan stays eligible for population counts. `meta.json`
keeps the configured `log_timezone` and adds `log_timezone_resolved`, the zone
that was used: the IANA name, which for `Local` is the importing machine's zone,
or the UTC offsets (`UTC+01:00/UTC+02:00`) when that zone has no name, as on
Windows.

### Replacing a case

`import` rejects a case name that already exists. With `--replace` it imports
into a private staging directory and swaps the result in only after every event,
diagnostic, and metadata write has succeeded; if the import fails, the existing
case stays exactly as it was.

`--replace` and `--discard-previous` act only on a THOR Lens case: a folder with
a `meta.json` file and an `events` folder, as every import and every
network-received case writes. Anything else at the case path, such as a folder
of evidence or a file that happens to have the case's name, a link, or a folder
that has only one of the two, is refused with or without the flags, before
anything is imported, and stays as it was (see [import says the path is not a
THOR Lens case](#import-says-the-path-is-not-a-thor-lens-case)). A case whose
`meta.json` is damaged can still be replaced.

`--replace` refuses a case that a THOR Lens service or an MCP stdio session
(`thorlens serve --mcp-stdio`) has open, before it imports anything: close the
case in that service, or stop it or the session, and run the import again (see
[import --replace says the case is open](#import---replace-says-the-case-is-open)).
While the import runs it holds the case locks itself, so a service that tries
to open the old case meanwhile reports that the case is open in another THOR
Lens process, and a stdio session that starts meanwhile stops with `case <name>
is being replaced by thorlens import --replace`. On Linux and macOS it holds
them until the new case is in place. Windows cannot rename a folder in which a
file is open, so there the import lets go of the locks right before it renames
the old case away; a process that opens the case in that moment keeps files in
it open, Windows refuses the rename, and the import fails with the case as it
was. Either way, nothing goes on writing to the old case after it was renamed.
MCP stdio sessions of earlier versions take no lock and are not detected.

The previous case is kept, not deleted. It is renamed, not copied, to the hidden
directory `<cases-dir>/.replaced-<name>-<UTC time>`, for example
`./cases/.replaced-investigation1-20261022T101500Z` (a number such as `-2` is
appended if that name is taken), and the import summary prints its path. It still
holds everything the old case had: the Parquet events, `meta.json`, and the
SQLite stores `annotations.sqlite` (tags, comments, bookmarks, dispositions,
exclusion filters, AI assessments) and `agent_status.sqlite` (agent runs). The
start page lists only the new case and can neither open nor delete the hidden
one; run `./thorlens serve --case ./cases/.replaced-investigation1-20261022T101500Z`
to open it like any other case.

Because the old directory is renamed and not copied, it keeps all the disk space
the old case used until you delete it. Delete it with
`rm -r ./cases/.replaced-investigation1-20261022T101500Z` when you no longer
need the old notes. `--discard-previous` deletes the previous case right after
the new one is published instead, for scripts and CI; its notes are then gone
for good.

To carry the old notes over, stop `thorlens serve` and, before you open the new
case, copy the stores from the kept directory. Notes belong to event IDs, which
stay the same when the same log files (same names and content) are imported
under the same case name; for inputs that share a file name, the folders that
tell them apart count as part of the name (see [Architecture](#architecture)). Copy every file that starts with the store name: after
an unclean shutdown the `-wal` file holds recent notes that the main file does
not yet contain.

```bash
cp ./cases/.replaced-investigation1-20261022T101500Z/annotations.sqlite* \
   ./cases/.replaced-investigation1-20261022T101500Z/agent_status.sqlite* \
   ./cases/investigation1/
```

If you already opened the new case, it has stores of its own: delete
`./cases/investigation1/annotations.sqlite*` and `agent_status.sqlite*` first,
which discards anything you added since the replacement. Notes on a record that
a newer version imports differently (a different timestamp, for example) get a
new event ID and no longer match it.

## Starting the Web Interface

Start THOR Lens without a case to import an audit trail or select a saved case:

```bash
./thorlens serve
```

The server listens on the fixed loopback address `127.0.0.1` and HTTP port
`8080` by default, and stores browser imports below `./cases/`. It keeps its
cases, scenarios and agent configuration below its working directory, or below
`--data-dir` when that is given, and names that directory at start (see
[Operations](docs/operations.md#where-the-files-are)). The port and
cases directory can be changed explicitly. The web interface and MCP stay on
loopback unless `--bind-address` names another address; see
[Serving on a network](#serving-on-a-network):

```bash
./thorlens serve --port 9090 --cases-dir ./investigations
```

The loopback binding is intentional: the web API and MCP tools can read case
evidence and change analyst annotations. To use the web interface or MCP client
from another system, keep Lens local and create an SSH tunnel as described in
[Remote access through SSH](#remote-access-through-ssh). Network receiving is a
separate listener and does not expose the web or MCP port.

To bypass the start page and open one case immediately, use the existing form:

```bash
./thorlens serve --case ./cases/investigation1 --port 8080
```

For `serve`, `--case` is the path to an imported case directory. If you imported with `--case investigation1`, serve it with `--case ./cases/investigation1`.

Every serve option can also be set in the environment as `THORLENS_<OPTION>`,
such as `THORLENS_PORT=9090`; see [Container image](#container-image).

### Start output

`serve` prints what to do next, so that THOR Lens can be used without opening
the web interface first: where the web interface is, how a log gets in, and
the commands that connect an AI client. This is a workstation without a case:

```text
==============================================================================
  THOR Lens 0.10 | workstation mode | this system only, no login
==============================================================================

--- Web interface ------------------------------------------------------------

  http://127.0.0.1:8080

--- Load a THOR log ----------------------------------------------------------

  Status         nothing is open yet
  Browser        open the web interface and import the file there
  Shell          curl -H 'Expect:' -H 'X-THOR-Lens-Request: 1' -F case_name=incident-1 -F file=@host1_thor_audit.jsonl.zst http://127.0.0.1:8080/api/imports

--- Connect an AI client (MCP) -----------------------------------------------

  Status         works once a case is open
  Endpoint       http://127.0.0.1:8080/mcp
  Claude Code    claude mcp add --transport http --scope project thor-lens http://127.0.0.1:8080/mcp
  Codex          codex mcp add thor-lens --url http://127.0.0.1:8080/mcp
  Other clients  any client that speaks Streamable HTTP; see docs/MCP.md

--- Data ---------------------------------------------------------------------

  /home/analyst/thor-lens  (cases/, scenarios/, config/)

==============================================================================
```

The parts follow the options. `--case` replaces *Load a THOR log* with the
case, and MCP is ready at once. A network receiver (`--ingest-listen`)
replaces it with *Send THOR scans here*: the THOR call for Linux, Windows and
macOS, the case the scans go to, the command that copies the received logs
out, and a warning while the receiver is unencrypted or open to every source. A service with an access token gets an
*Access token* part, and its commands read the token from
`THORLENS_AUTH_TOKEN` instead of holding it. Every command stands on one line
so that it can be copied, and the output is plain ASCII.

The `Shell` line uploads a log, imports it and opens the case in one request,
while no case is open. Replace the case name and the file; `case_name` must
come before `file`. When the import is done, the log says so, and an MCP
client can connect:

```text
2026-11-20T10:50:36.711Z INF Case is open, MCP clients can connect case=incident-1 case_dir=/home/analyst/thor-lens/cases/incident-1 mcp=http://127.0.0.1:8080/mcp
```

A service that listens on every interface (`0.0.0.0`, as in a container)
cannot know under which name other systems reach it. It then shows
`<THOR_LENS_HOST>` in the addresses and commands, and outside a container the
addresses of its system. `--public-host lens.example.org` names the host, and
every address and command is complete.

`thorlens info` prints this output again at any time, for example when the
start of a container has long scrolled out of its log. It takes the options of
`serve`, from the command line and from `THORLENS_<OPTION>`, and describes the
service that they start; give it the options the service was started with. In
a container they are in the environment already:

```bash
./thorlens info --port 9090 --data-dir /srv/thorlens
docker exec thor-lens thorlens info
```

`info` starts nothing and writes nothing. It asks the service on this system
for its `/healthz` and adds a line to the head: `Running, a case is open.`,
`Running, no case is open.` or `Not running: …`. The status lines follow what
the service answers: whether MCP is ready and whether the receiver listens.
Like `serve`, it shows the access token only on a terminal (`docker exec -t`);
elsewhere it names the file and the command that reads it.

Serve options:

| Option | Description |
|--------|-------------|
| `--case, -c` | Optional path to an imported case directory to open immediately. |
| `--cases-dir` | Directory containing saved cases and receiving browser imports. Default: `<data-dir>/cases`. |
| `--port, -p` | Local HTTP server port. Default: `8080`. |
| `--public-host` | Name or IP address under which other systems reach this one, such as `lens.example.org`, without a scheme or a port. The start output then shows complete addresses and commands, and the web interface complete THOR sender commands, for a service on `0.0.0.0` or `::`, which cannot name its own address. For a receiver on another port than senders use, `--ingest-sender-address` wins. Refused when no other system can reach the service. |
| `--bind-address` | IP address the web interface and MCP listen on. Default: `127.0.0.1`. `0.0.0.0` or `::` listens on every interface, as a container needs it. Any address beyond loopback needs the access token; see [Serving on a network](#serving-on-a-network). |
| `--auth-token-file` | File with the access token every request must carry (at least 16 characters, no blanks). The environment variable `THORLENS_AUTH_TOKEN` sets the token too and wins over the file. Default beyond loopback: `<data-dir>/config/auth-token`, written with a new token when it is missing. A token given this way is required on loopback as well. |
| `--no-auth` | Serve a `--bind-address` beyond loopback without the access token. The service then answers only requests addressed to `127.0.0.1`, `localhost` or `[::1]`, as through `docker run -p 127.0.0.1:8080:8080` or an SSH tunnel. Cannot be combined with a token. |
| `--scenario-dir` | Path to scenarios for the agent UI. Default: `<data-dir>/scenarios`. Missing built-in scenarios are written there at start; existing files are never replaced. |
| `--data-dir` | Directory for the agent configuration (`config/agent_config.yaml`), the scenarios (`scenarios/`) and the cases (`cases/`). Default: the working directory. |
| `--query-memory-mib` | MiB of memory each query engine may hold before it spills to disk. Default: `0`, half of the machine's memory. |
| `--query-temp-dir` | Directory below which query engines spill, each in a directory of its own that is removed when it closes. Default: the operating system's temporary directory. |
| `--max-agent-runs` | Agent runs that may be active at once (pending, running, paused, or stopping). A start beyond it answers `429`. Default: `4`; accepted range: `1`–`64`. |
| `--mcp-stdio` | Run MCP over stdio only; no web server is started. Requires `--case`. |
| `--mcp-port` | MCP HTTP port. Default: same as the web UI; `0` disables MCP, and with it the start of built-in agent runs; a positive different port starts a separate MCP listener on `--bind-address`. Preferred endpoint: `/mcp`. |
| `--mcp-legacy-sse` | Also serve the legacy SSE transport at `/mcp/sse` and `/mcp/message` for clients that cannot use `/mcp`. Off by default; without it those routes answer `404`. Cannot be combined with `--mcp-stdio` or `--mcp-port 0`. |
| `--ingest-listen` | Enable the separate TCP/TLS receiver at this address. Without an explicit `--case`, THOR Lens opens its destination case after the first queryable batch. If no source CIDR is supplied, any source that can reach this listener may connect. The web UI remains bound to loopback. |
| `--ingest-sender-address` | Reachable `host:port` shown in THOR sender instructions when it differs from the bind address, especially for wildcard binds, containers, or NAT. |
| `--ingest-case` | Case name used for the incrementally queryable received scan population. If omitted, Lens resumes one unfinished automatically managed receive case or starts `live-thor-network-YYYY-MM-DD`, adding `-2`, `-3`, and so on when needed. A name that no receive session or case uses yet must also be a valid Windows folder name, as for `import --case`; a session or case that already uses a name keeps it. |
| `--ingest-tls-cert`, `--ingest-tls-key` | TLS certificate and key for the receiver. They must be supplied together. |
| `--ingest-allow-cidr` | Restrict receiver connections to this source network. Repeat for additional networks. If omitted, any source that can reach the listener may connect. |
| `--ingest-log-timezone` | Case-wide timezone for zone-less timestamps extracted from received log-line content. Accepts `Local`, `UTC`, or an IANA name. Receiver default: `UTC`. |
| `--ingest-max-connections` | Maximum concurrent THOR sender connections. Default: `1024`; accepted range: `1`–`65536`. |
| `--ingest-max-connections-per-source` | Maximum concurrent THOR sender connections from one source IP address, so that one host or relay cannot take every connection. Default: half of `--ingest-max-connections` (`512`); accepted range: `1` to `--ingest-max-connections`. |
| `--ingest-max-scans` | Maximum THOR scans one receive session holds. Records of further scans are refused, kept as receiver diagnostics and counted. Default: `10000`; accepted range: `1`–`1000000`. |
| `--ingest-max-scans-per-connection` | Maximum THOR scans one sender connection carries, as a Syslog relay may. The connection of a THOR Thunderstorm service, which carries the collections of all submitting hosts, is exempt and bound by `--ingest-max-scans` alone. Records of further scans are refused like those past `--ingest-max-scans`. Default: `1000`; at most `--ingest-max-scans`. |
| `--ingest-max-diagnostics-mib` | MiB of rejected frames a receive session keeps as diagnostics; later ones are counted but not kept. Default: `64`. |
| `--ingest-max-session-mib` | MiB a receive session may store before receiving pauses until scans are removed. Default: `0`, no limit. |
| `--ingest-min-free-mib` | Free MiB to leave on the disk of the cases directory; below it receiving pauses until there is room again. Default: `1024`; `0` turns the check off. |

Logging options apply to `serve` and `import` alike and go before or after the
command name:

| Option | Description |
|--------|-------------|
| `--log-level` | Lowest level that is logged: `debug`, `info`, `warn` or `error`. Default: `info`. |
| `--log-format` | `console` (default): one readable line per entry, colored only when stderr is a terminal. `json`: one JSON object per line, with the time under `time`, the level under `level` and the text under `message`. |
| `--debug` | The same as `--log-level debug`. It wins over a `--log-level` given with it, so adding `--debug` to a service's command line always logs debug lines. |

The log goes to stderr. Every line starts with the time in UTC to the
millisecond, such as `2026-11-16T09:12:03.418Z`, so the log of a receiver that
runs for days can be ordered and compared with other logs. A log redirected to
a file or a pipe has no color codes. `serve` logs each HTTP request once it is
answered, with its method, its path without the query string, its status and
`duration_ms`: at `info` a request that changes something (an `/api` request
other than `GET`, `HEAD` or `OPTIONS`) and every `4xx` and `5xx` answer, at
`debug` everything else, such as the web UI's polling and the static files.
Query strings and bodies are never logged: they can hold search terms and
evidence. Earlier versions logged times as `3:04PM` in local time, wrote color
codes into redirected logs and logged a request only when it failed with `500`.

### Serving on a network

By default only this system reaches the web interface and MCP, and they ask
for no credentials. `--bind-address` makes them reachable from other systems,
which a container or a shared analysis server needs:

```bash
./thorlens serve --bind-address 0.0.0.0 --ingest-listen 0.0.0.0:9443 \
  --ingest-sender-address lens.example.org:9443
```

The network receiver keeps its own address and port (`--ingest-listen`), so
THOR senders can be admitted from a wider network than analysts and AI clients.

On any address beyond loopback every request needs the **access token**, one
shared secret without user accounts:

- **Where it comes from.** `THORLENS_AUTH_TOKEN` in the environment, or the
  file named by `--auth-token-file`. Without either, `serve` reads
  `<data-dir>/config/auth-token` and, when that file does not exist, writes a
  new random token there (readable by its owner only) and shows it in the
  start output. Later starts read the same file, so configured clients
  keep working; delete the file to get a new token. A token you supply needs
  at least 16 characters and no blanks.
- **Browser.** The service answers with its sign-in page, which has one field
  for the token; there is no user name. The browser then holds a cookie that
  stands for the token until it is closed or until **Sign out** in the header
  of the web interface. The cookie is derived from the token and is not the
  token itself.
- **MCP clients and scripts.** Send `Authorization: Bearer <token>`.
  **Connect AI**, a tab of the start page and a section of **Operations**,
  shows the token on request and the setup command for Codex, Claude Code and
  other clients. They read the token from `THORLENS_AUTH_TOKEN` in their own
  environment, so the setup command does not hold it:

  ```bash
  curl -H "Authorization: Bearer $THORLENS_AUTH_TOKEN" http://lens.example.org:8080/api/app-state
  ```

  A tool that can only send HTTP Basic authentication, such as `curl -u`, may
  send the token as the password, with any user name.

- **Built-in AI workers** get the token from the service. `thorlens-agents run
  --server http://lens.example.org:8080/mcp` reads it from
  `THORLENS_AUTH_TOKEN`.
- **`GET /healthz`** answers without the token, so a container health check
  needs none; it holds no case data.

The start output has a part for the token. The start that writes a new token
shows it, on a line of its own:

```text
--- Access token -------------------------------------------------------------

  kT3v…the token…9wQ
  New token, kept in /data/config/auth-token.
  Delete that file and restart for another one.
  It is the password of this service. There is no user name.
```

A later start shows the token again only when its output goes to a terminal,
where the person who started it reads it. Output that is kept, such as a
container log or a service journal, gets the token once, at the start that
wrote it; later it names the file and the command that reads it:

```text
  Not shown here, it is kept in /data/config/auth-token.
  Show it        docker exec 3f2a9c1b7d4e cat /data/config/auth-token
```

Outside a container the command is `cat <file>`. A token from
`THORLENS_AUTH_TOKEN` is never shown.

The token is the only protection of the cases: whoever has it can read every
case, change annotations and delete cases. Lens does not count or slow down
failed attempts, which is why a supplied token must be long. **The connection
is not encrypted**, so the token and the evidence cross the network in clear
text. On a network that is not trusted, keep the service on loopback and put a
reverse proxy that terminates TLS in front of it, or use an
[SSH tunnel](#remote-access-through-ssh).

`--no-auth` turns the token off for an address beyond loopback. It is meant
for a container whose port is published on the host's loopback only
(`docker run -p 127.0.0.1:8080:8080`): the service must listen on `0.0.0.0`
inside the container, but only the host reaches it. Without the token the
service answers only requests addressed to `127.0.0.1`, `localhost` or `[::1]`,
as before. That check is not authentication: do not combine `--no-auth` with a
port that other systems can reach.

### Container image

The `Dockerfile` builds THOR Lens as a service: the network receiver for THOR
scans, MCP for AI clients and the web interface in one container. The image is
not published to a registry yet; build it from a checkout:

```bash
docker build -t thor-lens .
docker run -d --name thor-lens -p 8080:8080 -p 9443:9443 -v thor-lens-data:/data thor-lens
docker logs thor-lens
```

The start output in the log shows the new [access token](#serving-on-a-network)
once, and how to send scans and connect an AI client.
`docker exec thor-lens thorlens info` shows the same [output](#start-output)
again later, with the state of the running service. Later, read it with `docker exec thor-lens cat /data/config/auth-token`,
or set your own with `-e THORLENS_AUTH_TOKEN=<token>`. Open
`http://<docker host>:8080`, paste the token on the sign-in page, and connect AI clients to `http://<docker host>:8080/mcp` as the **Connect AI**
tab shows.

| Port | Purpose | Who needs it |
|------|---------|--------------|
| `8080` | Web interface, API and MCP, with the access token, not encrypted | Analysts and AI clients |
| `9443` | Network receiver for THOR JSON Log v3 and v2 over TCP | The systems that THOR scans |

Send a scan to the container with
`--remote-log <docker host>:9443:JSON:TCP` on the THOR 11 command line, or
`--syslog <docker host>:9443:JSON:TCP --jsonv2` with THOR 10 (see
[Network ingestion](#network-ingestion)). The received records become one
case, which opens for the web interface and MCP after its first batch.

In the container, `serve` runs as the unprivileged user `10001` with these
defaults, which make it a service rather than a workstation tool:

| Variable | Default in the image | Meaning |
|----------|----------------------|---------|
| `THORLENS_DATA_DIR` | `/data` | Cases, scenarios, agent configuration and the access token; mount a volume here |
| `THORLENS_BIND_ADDRESS` | `0.0.0.0` | A published port reaches the web interface and MCP, which then ask for the access token |
| `THORLENS_INGEST_LISTEN` | `0.0.0.0:9443` | The network receiver is on |

Every `serve` option can be set this way: `THORLENS_` and the option's name in
capitals with underscores, such as `THORLENS_INGEST_SENDER_ADDRESS` for
`--ingest-sender-address` or `THORLENS_LOG_FORMAT=json`. An option on the
command line wins over its variable, a repeatable option takes a
comma-separated list, and an empty variable is ignored. This works outside a
container too. Options after the image name replace the default command, not
the variables:

```bash
docker run -d --name thor-lens -p 8080:8080 -p 9443:9443 -v thor-lens-data:/data \
  -e THORLENS_PUBLIC_HOST=lens.example.org \
  -e THORLENS_INGEST_CASE=incident-2026-11 \
  thor-lens
```

- **Without the receiver.** An empty `-e THORLENS_INGEST_LISTEN=` turns the
  network receiver off, for a container that only serves imported cases.
- **Host name.** The start output and the setup page show copy-ready commands
  for THOR senders and AI clients. The container cannot know the name under
  which other systems reach the Docker host, so give it with
  `THORLENS_PUBLIC_HOST`. When the receiver is published on another port than
  `9443`, give senders their `host:port` with `THORLENS_INGEST_SENDER_ADDRESS`.
- **Only this host.** To reach the web interface and MCP from the Docker host
  alone, without a token, publish the port on loopback and turn the token off:
  `-p 127.0.0.1:8080:8080 -e THORLENS_NO_AUTH=true`. The receiver port can
  still be published to the network.
- **Sender addresses.** With Docker Desktop and some network modes the
  receiver sees the address of Docker's gateway instead of the sender's, so
  `THORLENS_INGEST_ALLOW_CIDR` cannot tell senders apart there; restrict the
  published port with the host's firewall instead. Lens attributes records to
  hosts and scans by the hostname and scan ID in the records, not by the
  sender's address.
- **Importing files.** Mount the logs and import them into the data volume;
  the case then appears under **Open a case**:

  ```bash
  docker run -d --name thor-lens -p 8080:8080 -v thor-lens-data:/data -v "$PWD/logs:/import:ro" thor-lens
  docker exec thor-lens thorlens import --log /import/host1_thor_audit.jsonl.zst --case incident-1
  ```

- **AI workers.** `thorlens-agents` and the built-in AI workers are in the
  image. Their configuration is `/data/config/agent_config.yaml`, which
  **Agents** in the web interface writes; the model runs elsewhere.
- **Bind mounts.** A host directory mounted at `/data` must be writable by
  user `10001`. A named volume needs nothing.
- **Encryption.** Neither port is encrypted by default. Put a TLS reverse
  proxy in front of port 8080 on a network that is not trusted, and give the
  receiver a certificate with `THORLENS_INGEST_TLS_CERT` and
  `THORLENS_INGEST_TLS_KEY` (see [Network ingestion](#network-ingestion)).
- **Health.** The image's health check asks `/healthz`, which needs no token.

`docker build --build-arg THORLENS_VERSION=0.10.0 -t thor-lens:0.10.0 .` sets the
version that the binaries and the web interface show. The build needs access
to the Go module proxy and the npm registry. The **Container image** workflow
(`.github/workflows/container.yml`) builds the image and runs
`.github/scripts/container-smoke-test.sh` against it on pushes to master and
on pull requests that change the image or the pinned dependencies.

### Browser imports

The start page accepts one or more THOR JSONL, JSON, LOG, Gzip, or Zstandard-compressed
files. All selected files are imported atomically into one case, so reports from
multiple hosts can be compared in the same timeline. The selection shows each
file and its size, supports adding and removing files, and pre-fills an editable
case name from the first file without overwriting later user edits. Matching
plain, `.gz`, `.zst`, and `.zstd` copies cannot be selected together because they
represent the same logical source. The advanced settings allow a log timezone to be chosen
for timestamps without an explicit offset.

The case name and timezone are checked before any file is transferred. A name
that is already taken, an unknown timezone, or a name that is not a valid
Windows folder name is refused at once: case names must not contain
`< > : " | ? *`, end with a period, or be a Windows device name such as `CON`,
`NUL`, `COM1`, or `LPT1`, also with an extension, so that a case folder can be
moved to any system. They must not contain `[` or `]` either: the query engine
reads a case's evidence through a file pattern, and an earlier version reads
another case, such as `demo1` for `demo[1]`, or none. Existing cases with such
names are still listed and open, and read only their own evidence. Nor may
they contain `=`: the query engine reads every folder of the case path named
`key=value` as a column, so a case named `score=5` showed every score as 5.
A case whose path holds such a folder whose key names a column of the evidence
or `month`, also a folder above the cases directory, is refused with an error
that names the folder; earlier versions served the folder's value, or failed
every query. Another `key=value` folder, such as `client=acme` above the cases
directory, is read correctly.
While an upload is being received, opening or deleting a case and starting
another import are refused instead of waiting for it. When the disk of
`--cases-dir` is full, the upload ends with `not enough disk space in the cases
directory to store the upload`.

During the import, the page shows aggregate upload and processing progress as
well as the current file position. **Cancel upload** ends a transfer that is
still running: the service deletes what it received, and the selected files
and settings stay for another attempt. Once the last byte is sent, the
button is disabled until the service reports the import. **Cancel import**
then stops the import until the service starts to open the new case: no
case is created, the service deletes the upload and what it imported so
far, and the form returns with the selected files and settings. A cancel
that arrives as the case is being created does not undo it: the import
completes, and the case can be deleted under **Open case**. When the
service no longer knows the import, for example after a restart, the page
says so and offers **Back to import**; the case exists only if the import
finished before the restart. The completion report separates records
imported normally, records imported with warnings, unparsed records, records
lost, and the total requiring review, with an additional per-file breakdown.
When diagnostics exist, their source file, line, error, and preserved raw preview
can be inspected before opening the timeline. A case is published to
`--cases-dir` only after the complete staged import succeeds.

Use the command-line importer when importing an entire directory into one case.

### Network ingestion

The receiver accepts THOR Syslog JSON/SYSLOGJSON over a separate TCP or TLS
listener. Turning it on makes THOR Lens a [service](#two-modes); the
browser UI remains available only on loopback unless `--bind-address` opens it
too. On a single system on a private network, one option is enough:

```bash
./thorlens serve --ingest-listen 192.168.178.36:9443
```

If that address is assigned to a local interface, THOR Lens keeps the usual
web port `8080` and cases directory `./cases`, derives the case name
`live-thor-network-YYYY-MM-DD`, interprets zone-less embedded log-line times as
UTC, receives TCP without TLS encryption when no TLS certificate and key are configured, and
accepts connections from any source that can reach `192.168.178.36:9443`. A
loopback-only test is just as short and remains reachable only from the local
machine because of its bind address:

```bash
./thorlens serve --ingest-listen 127.0.0.1:9443
```

Case, timezone, source restrictions, and TLS settings can still be configured
individually.
For example:

```bash
./thorlens serve \
  --ingest-listen 192.168.178.36:9443 \
  --ingest-case incident-2026-08-23 \
  --ingest-log-timezone Europe/Berlin
```

Wildcard binds, public or non-local addresses, hostnames, containers, VPNs, and
NAT routes cannot reveal the endpoint that source systems can reach. Supply the
sender-facing address explicitly when it differs from the bind address. Add one
or more source CIDRs when the receiver should be restricted; without them, any
source that can reach the listener may connect. Without a TLS certificate and
key, Lens uses TCP without TLS encryption, which is the normal IR default on a
trusted assessment network:

```bash
./thorlens serve \
  --ingest-listen 0.0.0.0:9443 \
  --ingest-sender-address 192.168.178.36:9443 \
  --ingest-allow-cidr 192.168.178.0/24
```

Use TLS when the route crosses a network that is not fully trusted:

```bash
./thorlens serve \
  --ingest-listen 0.0.0.0:9443 \
  --ingest-sender-address lens.example.org:9443 \
  --ingest-tls-cert ./receiver.crt \
  --ingest-tls-key ./receiver.key \
  --ingest-allow-cidr 10.20.0.0/16
```

`--ingest-listen` is the local bind address; `--ingest-sender-address` is the
destination source hosts can actually reach. Lens does not guess that address,
because LAN, VPN, NAT, and container routes can expose different endpoints. If
the concrete listen address is already the correct sender destination, the
sender-address option can be omitted. For a receiver on every interface,
`--public-host <name>` is enough when senders use the receiver's own port: it
names the host for the sender commands, the web interface and MCP alike.

The CIDR restriction applies with both TCP and TCP-TLS and can be repeated to
allow several source networks. When no `--ingest-allow-cidr` is supplied, the
receiver is deliberately open to every source that can reach its bind address
and port. This avoids source-network configuration delays during incident
response, but the Syslog transport has no Lens client token or sender identity.
Invalid traffic is not imported as evidence: rejected frames within the size
limit are retained as diagnostics, while oversized frames are counted and
discarded. Either makes the scans of its connection ineligible for clean
population statistics; on a connection that carried no scan, such as a port
probe, it is counted as noise and changes nothing. A sender that constructs
valid THOR JSON Log records can still submit them, under any host name and
scan ID, so restrict the listener with `--ingest-allow-cidr`, host firewall
rules, or both when the network is not trusted. Lens records the address of
each scan's first and last sender, flags a scan fed by several addresses, and
logs accepted and denied connections (see
[docs/network-ingestion.md](docs/network-ingestion.md#sender-provenance)).

Point THOR at the local convenience receiver with
`sudo ./thor-linux-64 --remote-log 192.168.178.36:9443:JSON:TCP`, or at the TLS
example with
`sudo ./thor-linux-64 --remote-log lens.example.org:9443:JSON:TCPTLS`. The
aliases `-s` and `--syslog` are equivalent. UDP is intentionally unsupported
because dropped datagrams cannot be detected or reconciled as complete scan
evidence. See [Network ingestion](docs/network-ingestion.md) for framing,
security, lifecycle, recovery, and finalization details.

The receiver keeps transport state, ingestion health, THOR-reported completion,
and report-count coverage separate. A closed or inactive connection therefore
never proves that THOR finished. Durable records are normalized into immutable
case batches within seconds of their arrival, so the case can be opened and
queried from the UI and MCP before every scan finishes. An event already
received is valid evidence; the still-changing scan population is what remains
provisional.

When the receiver is started without an explicit `--case`, Lens automatically
opens its destination case after the first non-empty batch
has been published. MCP clients and built-in AI workers can then use the live
case without a browser action. Until that first batch exists, the setup page's
**Connect AI** tab reports **Waiting for receiver data**. The receiver never
silently displaces another open case, whether it was selected with `--case` or opened
in the UI before the first batch arrived. Operations shows both the receiver
destination and the case MCP is actually serving.

Finalization stops receipt, catches up any remaining committed records,
compacts the Parquet files that many small batches left, and seals the existing
case; its events and their IDs stay the same. Partial finalization must be
requested explicitly. The pre-seal review groups attempts by host, identifies
failed attempts that have a successful same-host retry, and can permanently
delete selected safe candidates atomically before sealing. A retained failed attempt is reported
separately when that host also has a completed scan; only a host without any
usable completed scan makes host coverage partial. Population analysis keeps
complete and incomplete attempts separate because absence from an incomplete
scan is not negative evidence.

The receiver's controls (its status, the THOR sender instructions, the received
scans with **Delete scan**, and the seal) are on the start page's **Network
receiver** tab and, while the receiver's case is open, in **Operations**, where
the case opens when it opens itself. Every seal asks for confirmation: the
dialog names the hosts received with their scan counts and says that receipt
stops for every sender. THOR Lens receives again only after a restart, into a
new case.

The destination case is selected when the service starts and is shown, but not
changed, on the setup page. An unfinished automatically managed receive case is
resumed across restarts, including after a date change. If the preferred daily
name is already occupied by a sealed or unrelated case, Lens chooses the first
free suffix such as `-2`; if more than one unfinished automatic session exists,
it asks for an explicit `--ingest-case` instead of guessing. All accepted hosts
and scan IDs belong to that one receive session. Starting `serve` without
`--ingest-listen` leaves network receiving disabled while browser imports and
existing cases remain available.

THOR Lens keeps every received scan as the THOR log it arrived as, one JSON
Lines file per scan, so the logs stay usable outside THOR Lens. **Operations**
offers each of them and all of them (**Download all logs**) for download, and
`export-logs` copies them to a folder:

```bash
./thorlens export-logs --case live-thor-network-2026-11-20 --out ./thor-logs
docker exec thor-lens thorlens export-logs --case incident-42 --out /data/export
```

See [Getting the received logs out](docs/network-ingestion.md#getting-the-received-logs-out).

`--ingest-log-timezone` applies case-wide only to zone-less timestamps parsed
from embedded log-line text. It does not replace explicit offsets, THOR v3
observation timestamps, or the schema-defined artifact and occurrence times.

### Managing cases

The start page lists the valid cases below `--cases-dir` in the page, the most
recently opened first and cases never opened after them, newest first. With two
or more cases, a search box filters them by case name, host, or source file,
and **Sort by** orders them by last opened, name, creation time, or records.
Every card states the same facts, whether the case was imported or received:
its records, its hosts when the metadata lists them, when it was created, and
when it was last opened if THOR Lens has recorded that, in UTC. Long case names
are shortened visually without changing the stored name.

A badge on each card says whether the case was worked on. **No annotations**
marks a case that was imported or received and that nobody has tagged,
commented, bookmarked or assessed since, and on which no agent has run. A case
with work shows the number of its annotations (tags, comments, verdicts and
bookmarks together), and the badge's tooltip lists each count and the agent
runs. A case on which agents ran without leaving an annotation says so. The
badge is missing while a THOR Lens process has the case open, because its
work is then not counted.

| Action | Where | Result |
|--------|-------|--------|
| Open | **Open** beside a saved case | Opens the case and its timeline. A case that another THOR Lens process has open is refused. |
| Switch | **Switch case…** in the case-name menu of the case header | Lists the other saved cases, the most recently opened first (with a search when there are more than eight), marks the network receiver's case, and says what switching stops, as **Close case…** does. **Switch** beside a case closes the current case, as **Close** does, and opens that one. If the current case cannot be closed, it stays open and the dialog says why. If the other case does not open, the current case stays closed and **Open case** says why, as a failed **Open** does. |
| Operations | **Operations** in the case header | Opens the in-case operator dashboard with case and volume capacity, receiver/scans, MCP binding, requests, and workers. For a case that was received over the network, **Live view** draws the hosts that send around the service, with the state of each link, the records a second and how many of a scan's modules are done ([Live view](docs/network-ingestion.md#live-view)), and every scan row opens what the scan said about its system and its start: operating system, memory, addresses, the account and whether it was elevated, the command line ([System and scan details](docs/network-ingestion.md#system-and-scan-details)). When the open case is the receiver's destination, it shows the receiver's controls, as the start page's **Network receiver** tab does. The open case and current analysis state remain available. |
| Close | **Close case…** in the case-name menu of the case header | Closes the current case for the whole service, interrupts MCP requests, cancels active built-in AI runs, and returns to the case launcher. No case files are deleted and the receiver continues independently. Open a case manually to restore MCP; automatic receiver binding resumes only after a service restart. |
| Delete | Trash button beside a saved case | Opens a confirmation dialog that names the case, repeats the facts of its card with the time range of its events, and counts its saved work. After confirmation it permanently deletes that case folder and, for a case received over the network, its receive session. |

Deleting is deliberately separate from closing and cannot be undone. The warning
identifies the exact case and explains that all case data is deleted, including:

- normalized timeline and event files;
- import metadata and diagnostics;
- tags, comments, bookmarks, selections, and exclusion filters;
- structured AI assessments, evidence references, and human dispositions; and
- case-bound agent run history, traces, logs, and status.

An original audit log stored outside the case folder is not deleted. Back up the
case directory first if any of its generated data or analyst work must be kept.
THOR Lens refuses to delete a case while a case is open or an import is running, and it
asks for a fresh confirmation if the listed case changed in the meantime. Close
the current case before deleting a case from the start page.

The dialog counts the tags, comments, verdicts, bookmarks and agent runs saved
in the case when it opens. When there are any, or they cannot be counted, the
case name must be typed before the case can be deleted. The counts are read
from the case's databases read-only, and not at all while another THOR Lens
process has the case open. A case received over the network also loses the raw
records its receiver kept outside the case folder, in
`<cases-dir>/.incoming/<case>/` (see
[Network ingestion](docs/network-ingestion.md)); the dialog says so. THOR Lens
moves the case and that receive session aside together before it deletes them,
so a deletion that fails leaves neither half. A second THOR Lens process can
share the cases directory: a case that it has open, or whose receive session its
receiver uses, is not deleted (`409 Conflict`, naming the other process).

MCP routes are exposed by default when serving over HTTP and become available
after a case is open. The standard MCP HTTP endpoint is
`http://127.0.0.1:<port>/mcp`. The legacy SSE endpoints `/mcp/sse` and
`/mcp/message` are served only when `serve` runs with `--mcp-legacy-sse`.
The **Connect AI** tab on the setup page
shows the effective endpoint, client-specific configuration, and SSH-tunnel
instructions for an AI client running on another system.

## Make Targets

| Target | Description |
|--------|-------------|
| `make` / `make build` | Build frontend and main backend binary. |
| `make build-frontend` | Install frontend dependencies and build the React UI into `internal/server/static/dist/`, which the Go binary embeds. |
| `make build-backend` | Build `./thorlens` with the last web UI build, without rebuilding it. It says whether it embeds that build, a build older than the files in `web/`, or, with no build, the placeholder page. |
| `make build-agents` | Build `./thorlens-agents`. |
| `make build-release` | Build a release for this machine's platform into `dist/`, as the Release workflow does (see [Releases](#releases)): the web UI from `npm ci` and both binaries with one version, the release line from `internal/version/VERSION` and the commit, such as `0.10-4f3d2e6`, or `THORLENS_VERSION=...` for a release; then the smoke test, the archive, its SBOM and `SHA256SUMS`. The other targets stamp the binaries the same way, but their web UI shows only the release line; a plain `go build` reports the release line. |
| `make notices` | Write the third-party notices for this machine's binaries to `dist/THIRD_PARTY_NOTICES.txt`. |
| `make check-licenses` | Check the licences of the linked Go modules and the production web packages against `.github/third-party-licenses.json`. |
| `make check` | Run the checks that CI runs on every pull request, with its commands: the required-file and `.gitignore` check, `gofmt`, `go vet ./...`, `go test -race ./...`, `npm ci`, `npm run lint` and `npm test` in `web/`, `make build`, `make build-agents`, `make check-licenses` and the smoke test (port `18080`, or `THORLENS_SMOKE_PORT=...`). It needs `curl` and `jq` and leaves both binaries built. The Windows, macOS, vulnerability and fuzz jobs run only in CI. |
| `make rebuild` | Rebuild frontend and backend. |
| `make dev` | Start backend server for `./cases/demo` on port `8080`. |
| `make dev-frontend` | Start Vite dev server on port `5173`. |
| `make serve` | Start the browser importer and saved-case selector on port `8080`. |
| `make serve CASE=./cases/demo` | Serve a specific case. Optional `PORT=...`. |
| `make import LOG_FILE=./audit.json CASE_NAME=demo` | Import a single log file. |
| `make test` | Run Go tests under `./internal/...`. |
| `make lint` | Run frontend ESLint. |
| `make e2e` | Run the browser test against a fresh build of the web UI and a binary, in a temporary directory (see [Development](#development)). Needs `npm ci` in `web/` and Google Chrome. |
| `make clean` | Remove build artifacts, including the web UI build. |
| `make clean-all` | Remove build artifacts and `web/node_modules`. |

## Development

For frontend hot reload, run the backend and Vite dev server in separate terminals:

```bash
# Terminal 1
make build-backend
./thorlens serve --case ./cases/demo --port 8080

# Terminal 2
cd web
npm install
npm run dev
```

Open [http://127.0.0.1:5173](http://127.0.0.1:5173). The Vite server proxies API requests to the Go server on port `8080`.
The Go server needs no web UI build for this; without one, its own port `8080`
serves the placeholder page.

Useful checks:

```bash
go test ./internal/...

cd web
npm run build
npm run lint
npm test
```

`npm test` runs the Vitest unit tests (`*.test.ts(x)` next to the code) once;
`npm run test:watch` reruns them on every change. The tests need Node.js
`^22.13.0`, `^24.0.0` or `>=26.0.0`.

`make e2e` runs the browser test in `web/e2e/` with Playwright. It builds the
web UI (`npx vite build`) and a binary into a temporary directory, serves an
empty cases directory there on port `18090` (`THORLENS_E2E_PORT=...` to
change it), and drives the installed Google Chrome: it imports
`testdata/standard-log-seeds.jsonl` through the browser importer, filters the
Timeline, opens the inspector on a row and bookmarks it, and checks the Case
view, the built-in scenarios on the Agents page, and the case in
Operations. Its browser is new, so it meets the
[guided tours](docs/timeline-ui.md#guided-tours) as a new user does and leaves
each one before it uses the section: it skips the start page's tour, steps
through the Timeline's, closes the tour of the details with `Esc`, follows
the tour of the muted rules from a finding to the status bar, chooses
**Skip all tours** in the Case view, and starts a tour again with **Tour**.
With Go's build cache warm, it takes about 15 seconds. A failure
prints the step and what it waited for, and keeps a screenshot and a trace in
`web/test-results/` and the HTML report in `web/playwright-report/`; open them
with `npx playwright show-report playwright-report` in `web/`. The test needs
`npm ci` in `web/` and downloads no browser: without Google Chrome it fails
with `Chromium distribution 'chrome' is not found`. CI uses Playwright's own
Chromium instead (`npx playwright install chromium` in `web/`, then
`CI=1 make e2e`).

## Releases

The **Release** workflow (`.github/workflows/release.yml`) builds the release
files. A version tag such as `v0.10.0` runs it and uploads the files to a
**draft** GitHub release. Nextron's release process signs the binaries and
publishes the release: this repository holds no signing key, and its workflows
sign nothing. Running the workflow by hand (`gh workflow run release.yml --ref
master`, or **Actions → Release → Run workflow**) builds the same files and
keeps them as workflow artifacts for seven days. A tag must be on the release
line of `internal/version/VERSION`, such as `v0.10.0` or `v0.10.1` for `0.10`.

Each platform is built on its own runner, because DuckDB and SQLite are linked
through cgo. A release has, for each platform:

| File | Contents |
|------|----------|
| `thorlens_<version>_<os>_<arch>.tar.gz`, `.zip` for Windows | `thorlens`, `thorlens-agents`, `LICENSE`, `README.md`, `scenarios/` and `THIRD_PARTY_NOTICES.txt` |
| `thorlens_<version>_<os>_<arch>.sbom.cdx.json` | A CycloneDX 1.6 SBOM: the Go modules and Go standard library that cyclonedx-gomod reads from both binaries, the C libraries DuckDB and SQLite with their CPEs, and the web interface's npm packages, each with its licence |

and one `SHA256SUMS` with the SHA-256 of every archive and SBOM. Before the
draft is created, `govulncheck` scans the six binaries and `npm audit
--omit=dev` the web packages; a finding fails the release. A release binary
also serves its notices at `/THIRD_PARTY_NOTICES.txt`.

`make build-release` runs the same build for the machine's own platform into
`dist/`. It needs Go, Node.js, a C compiler, `curl` and `jq` for the smoke
test, and access to the Go module proxy and the npm registry.

### Platform support

| Platform | Release archive | Built and tested in CI |
|----------|-----------------|------------------------|
| Linux amd64 | Yes, built on Ubuntu 22.04 | Every pull request: `go test -race ./...`, the production build and smoke test, frontend lint and tests. Master and nightly: the browser test (`make e2e`) in headless Chromium |
| Windows amd64 | Yes, built on Windows Server 2022 with MinGW-w64 gcc | Master, tags and nightly: `go vet ./...`, the cgo build and `go test ./...` |
| macOS arm64 (Apple silicon) | Yes, built on macOS 15 for macOS 12 or later | Master, tags and nightly: `go vet ./...`, the cgo build and `go test ./...` |
| Linux arm64, macOS amd64 (Intel) | No | No; go-duckdb has libraries for both, so `make build` works there |

The Windows and macOS jobs (`.github/workflows/platforms.yml`) run on pushes to
master, on version tags and every night, not on every pull request: on this
private repository a Windows minute costs two and a macOS minute ten Linux
minutes. A pull request that changes `platforms.yml`, `go.mod` or `go.sum` runs
them too. The nightly run skips them when a successful run has already tested
the commit that master is at.

For the same reason, the browser test (`.github/workflows/e2e.yml`) runs on
pushes to master, every night and on request (**Actions → Browser test → Run
workflow**), not on every pull request; a pull request that changes
`web/e2e/`, `e2e.yml` or `web/package-lock.json` runs it too. The nightly run
skips it when a successful run has already tested master's commit. When it
fails, the run keeps the Playwright report, with the trace of the failed test,
as the `playwright-report` artifact for 14 days.

### Supply-chain checks

- `govulncheck` and `npm audit --omit=dev` run on pushes to master, on tags and
  every night (`platforms.yml`), and on the release binaries. A finding fails
  the run: an advisory that the Go code can reach, or any advisory in a web
  package that ships. Advisories in Go modules whose affected code is not
  called are listed only.
- `make check-licenses` runs in the production build of every pull request. It
  fails when a Go module linked on any release platform, or a production web
  package, has a licence outside the allowlist in
  `.github/third-party-licenses.json`, or when a Go module's licence cannot be
  read from its licence file. The allowlist is MIT, MIT-0, ISC, 0BSD,
  BSD-2-Clause, BSD-3-Clause, Apache-2.0, MPL-2.0, Zlib, Unlicense, CC0-1.0,
  SQLite's blessing, and the SIL Open Font License 1.1 (OFL-1.1) for the two
  fonts the web interface ships, Inter and JetBrains Mono. The OFL asks that
  each copy carries the fonts' copyright notice and licence, which the notices
  file does, and that the fonts are not sold on their own.
- `go.mod` pins the Go toolchain; `actions/setup-go` installs that version in
  every job. Every action is pinned by commit SHA.
- Dependabot (`.github/dependabot.yml`) proposes grouped monthly minor and
  patch updates of the Go modules, the npm packages and the actions. Major
  versions are upgraded as planned work.
- [SECURITY.md](SECURITY.md) names the supported versions and how to verify a
  release.

## Case Layout

`import --replace` keeps the previous case with this same layout in a hidden
sibling, `cases/.replaced-<name>-<UTC time>/`; see [Replacing a case](#replacing-a-case).

```text
cases/<name>/
├── meta.json                # Import metadata
├── events/                  # Partitioned Parquet timeline events
│   ├── month=2024-11-01/
│   │   └── part-0000.parquet
│   └── ...
├── annotations.sqlite       # Analyst work, dispositions, and structured AI assessments
├── agent_status.sqlite      # Agent runs, traces, steps, and statistics
├── ui_config.json           # Timeline settings, once saved in the Settings dialog
├── .thorlens.lock           # Advisory lock held while a THOR Lens service has the case open; its modification time is when a service last opened the case
└── import_diagnostics.jsonl # Import diagnostics when needed
```

A case received over the network keeps its events in immutable batches,
`events/batches/<batch>/month=<month>/part-0000.parquet`, and its projection
state in `.live/`; its receive session stays in `cases/.incoming/<name>/` (see
[Network ingestion](docs/network-ingestion.md#session-and-storage-model)). The
session holds the received THOR logs, one file per scan in `sources/`;
`thorlens export-logs` and the downloads in Operations
[hand them out](docs/network-ingestion.md#getting-the-received-logs-out).

A case is open in one THOR Lens service at a time. The service holds an advisory lock
on `.thorlens.lock` from opening the case until it closes the case or exits; the
operating system releases the lock even if the process is killed, so the file is never
stale. Do not delete it while a service is running. File systems that cannot take the
lock are covered under
[Troubleshooting](#case-is-already-open-by-another-thor-lens-process).

## Web UI

The web UI is organized around analyst review workflows:

- Start page for browser imports and opening or permanently deleting saved cases.
- Guided tours for new users: the first time a browser shows the start page, a view of a case, the details of an event, a finding with **Mute this rule** or the Live view, a short tour points at its parts one after the other. It never blocks the interface, `Esc` or **Skip tour** leaves it at any step, **Skip all tours** turns the tours off, and **Tour** in the status bar shows the tour of the open view again. See [Guided tours](docs/timeline-ui.md#guided-tours).
- Header with case metadata, a case-name menu with **Switch case…** and **Close case…**, and navigation between Timeline, Case, System, Agents, and Operations.
- System view with one system section by section: its process tree (who started what, listening ports and remote connections, PE-Sieve findings and scores), its file system and registry as far as the log names them, each read level by level, with a search and a jump from an event to its place in the tree, and lists of its services, scheduled tasks, autoruns, network connections, firewall rules, users, executed programs, browser history and more. An account in any of them leads to that account's processes, files, connections, services and sessions, and a file path to its place in the file tree. A process's sockets, handles, memory ranges and the other objects of its image are in the details.
- Histogram with count and score modes, a selected-versus-total baseline, stable host accents, active-filter parity, brush selection, bucket zooming, and date presets.
- Filter panel for object types, time kinds and bases, assessment versus scan activity, detection-bearing evidence, counted hostnames, search, scores, annotations, and exclusions.
- Evidence table with resizable columns, multi-host visibility, observation-time sorting, source provenance, and infinite scrolling.
- Detail inspector with timeline and observation-time semantics, source file/line provenance, normalized fields, structured AI assessments, analyst/AI comments, structured subject/reason/reference data, complete raw JSON, reference drill-down, and annotation controls.
- Event menu (right click, the context-menu key or `Shift+F10`) to bookmark, tag, or exclude the event it opened on, show related events, and copy its ID or entity; text selection helpers for quick filtering and search; `Command/Ctrl+C` copies a focused table row.
- Explicit, separately counted handling for source records, expanded timeline points, untimed assessments, scan activity, and extreme timestamp outliers.
- Case view with **Actionable**, **Needs review**, **AI-cleared**, and
  **Dismissed** lanes; a compact list or cards, one item per source record;
  grouped AI-assessment consensus and provenance; human/AI annotation filters;
  analyst verdicts (confirm as malicious or suspicious, dismiss, restore) in
  the Case view and the inspector; and CSV or printable HTML exports.
- Agent management page for validated scenario editing, scenario execution, run monitoring, persistent investigation traces, and annotation rollback.

Keyboard shortcuts:

| Key | Action |
|-----|--------|
| `k` / `Up` | Previous event |
| `j` / `Down` | Next event |
| `Enter` / `Right` | Open or show event details |
| `Left` / `Esc` | Go back in reference inspection or close details |
| `b` | Toggle bookmark |
| `t` | Focus tag input |
| `/` | Focus search |
| `Shift+F` | Add entity to exclusion filters, after a confirmation that counts the rows it hides |
| `Shift+P` | Add parent path to exclusion filters, after the same confirmation |
| `d` | Clear histogram brush selection |
| `c` | Clear search |

Case view shortcuts (while the Case view is shown):

| Key | Action |
|-----|--------|
| `j` / `Down` | Next item, opened in the inspector |
| `k` / `Up` | Previous item |
| `x` | Select or unselect the item |
| `1` … `9` | Verdict on the selected items or the item, in the order of the Verdict menu |
| `0` | Restore the items or withdraw their confirmation |
| `Shift+F10` / `Menu` | Open the event menu of the item (`Menu` is the context-menu key) |
| `/` | Search the lane |
| `Esc` | Clear the selection |

## Agentic Workflows

THOR Lens includes an agent system that can run YAML investigation scenarios
against the open case. Agents use the MCP server, an LLM provider, and
case-specific scenarios to inspect events. Non-dry runs started from Agent
Management persist a structured assessment for every completed decision (runs
of the standalone CLI do not) and may add tags, comments, or bookmarks only
when the engine's mutation policy permits it.

Agents support:

- Mission-based YAML scenarios in the scenario directory (`./scenarios/`, or
  `scenarios/` in `--data-dir`).
- Built-in scenarios under `built-in/` in it, which every start writes when
  they are missing.
- Validated viewing and editing of existing scenario files in the Agent Management UI.
- Deterministic score-shadow correlation for connecting high-score seeds with related low-score evidence.
- Deterministic candidate discovery that bounds the initial evidence set before
  a model is asked to assess it.
- OpenAI, Anthropic, OpenRouter, and Ollama provider configuration.
- Configurable LLM timeouts, transient retries, structured-output repair retries, and output limits.
- Dry-run mode for read-only investigation.
- Web UI monitoring with completed, partial, failed, and cancelled run outcomes, progress, persistent investigation traces, steps, and stats.
- Agent annotation provenance and safe rollback of the changes of a run,
  also of a `thorlens-agents` run, another MCP client's run, or a deleted run.
- Canonical `malicious`, `suspicious`, `benign`, and `unknown` verdicts with
  confidence, summary, evidence references, provider/model/run/schema version,
  and timestamp.
- Cross-run suppression of equivalent narrative comments while preserving the
  full structured assessment history and grouping corroborating assessments in
  the Case view.
- Subject-of-assessment guidance that treats prior THOR reports, rule
  repositories, regression fixtures, and security-tool artifacts as evidence
  containers unless independent evidence concerns the container itself.
- CLI execution through the separate `thorlens-agents` binary, with the same
  provider selection and run limits but without structured-assessment storage
  (see [Standalone CLI](docs/agents/scenarios.md#standalone-cli)).

Every run has a budget: its scenario's `max_runtime` of active time (pauses do
not count), `max_llm_calls` requests to the model provider, retries included,
and `max_llm_tokens` input and output tokens, checked before each request. The
built-in scenarios allow 240 minutes, 400 calls and 3 million tokens (600 calls
and 4.5 million tokens for score-shadow correlation; 30 minutes, 100 calls and
1 million tokens for the investigation of one event); a run that reaches a
limit ends partial and keeps its work. A run fails at once with the HTTP
status and the provider's message when the provider refuses the API key, its
access, or the model, and after five failed model calls in a row. At most four
runs may be active at once (`--max-agent-runs`). See
[Limits and outcomes](docs/agents/scenarios.md#limits-and-outcomes).

### Choosing a Model

Generic LLM leaderboards do not reflect the asymmetric costs of security triage: sending benign findings to review wastes analyst time, while suppressing a real threat can hide an incident. The [Nextron THOR AI Benchmarks](https://nextron-labs.github.io/thor-ai-benchmarks/#explorer?preset=cw-vs-balanced-ots) compare models on enriched THOR findings using operational measures such as critical miss rate, false review load, threat capture rate, and Balanced Operational Triage Score (OTS).

There is no universally best model. The right choice depends on the safety level, acceptable analyst workload, deployment and data-control constraints, cost, and speed. The benchmark deliberately evaluates one finding at a time without tools, memory, analyst feedback, or customer-specific context. This provides a controlled baseline for model selection; performance in THOR Lens also depends on the investigation scenario, available tools, and case context.

For the motivation, scoring rationale, methodology, and early findings, read [Why I Built My Own LLM Benchmark for THOR Finding Triage](https://cyb3rops.medium.com/why-i-built-my-own-llm-benchmark-for-thor-finding-triage-c8492e3997dc).

Build the agent CLI:

```bash
make build-agents
```

Run from the CLI:

```bash
# Start the main server first so MCP is available
./thorlens serve --case ./cases/demo --port 8080

# Validate, list, and run scenarios
./thorlens-agents validate --scenario ./scenarios/built-in/top-score-neighborhood.yaml
./thorlens-agents list --scenario-dir ./scenarios
./thorlens-agents run \
  --server http://127.0.0.1:8080/mcp \
  --scenario ./scenarios/built-in/top-score-neighborhood.yaml \
  --dry-run
```

The standalone CLI can also evaluate one attributed run against reviewed,
object-based ground truth:

```bash
./thorlens-agents evaluate \
  --case ./cases/demo \
  --run-id <run-id> \
  --ground-truth ./testdata/audit/<ground-truth>.yaml
```

`evaluate` needs a case directory (one with `meta.json`) and one of its runs.
`thorlens-agents` exits as `thorlens` does: `1` when a command fails, such as a
scenario that does not validate or a failed run, and `2` for a mistake in the
command line; an interrupted run exits with `130` or `143`. Earlier versions
exited with `2` for a scenario that did not validate and with `1` for
command-line mistakes.

Starting a run sends the evidence it uses to the configured model provider, local or cloud. Enabling and selecting a cloud provider (OpenAI, Anthropic, OpenRouter, or cloud Ollama) is the operator's decision, so review the provider's retention terms and your data handling requirements first, and use the redaction settings to mask hostnames, user names, paths, and IP addresses. The former `--allow-cloud` flag is still accepted and ignored.

Detailed agent docs:

- [Agent configuration](docs/agents/config.md)
- [Scenario format](docs/agents/scenarios.md)

## MCP Server

The MCP server lets compatible tools query and annotate the currently served case.

### HTTP Transport

Start the server:

```bash
./thorlens serve --case ./cases/demo --port 8080
```

Connect Codex or Claude Code:

```bash
codex mcp add thor-lens --url http://127.0.0.1:8080/mcp
claude mcp add --transport http --scope project thor-lens http://127.0.0.1:8080/mcp
```

Configure `.mcp.json`:

```json
{
  "mcpServers": {
    "thor-lens": {
      "type": "http",
      "url": "http://127.0.0.1:8080/mcp"
    }
  }
}
```

The 52 tools take about 112 KB of every prompt. A client whose model has a
small context window, such as a self-hosted model, appends `?catalogue=read`
(the 37 read tools, 53 KB) or `?catalogue=triage` (19 of them, 34 KB) to the
URL; see [Shorter catalogues](docs/MCP.md#shorter-catalogues).

### Remote access through SSH

The web server and MCP endpoint are bound to loopback by default. To connect
an AI client running on another system without changing that, open an SSH
tunnel from that client system to the machine running THOR Lens. The other way
is [`--bind-address` with the access token](#serving-on-a-network); the tunnel
also encrypts the connection, which the token does not:

```bash
ssh -N -o ExitOnForwardFailure=yes \
  -L 127.0.0.1:8080:127.0.0.1:8080 \
  <SSH_USER>@<THOR_LENS_HOST>
```

Keep that SSH session open. On the client system, configure MCP with the same
local URL used above:

```bash
codex mcp add thor-lens --url http://127.0.0.1:8080/mcp
```

The same tunnel also makes the web interface available at
`http://127.0.0.1:8080`. If port `8080` is already occupied on the client, use a
different client-side port, for example
`-L 127.0.0.1:18080:127.0.0.1:8080`, and then use
`http://127.0.0.1:18080/mcp`.

For a reusable SSH configuration, add:

```sshconfig
Host thor-lens
  HostName <THOR_LENS_HOST>
  User <SSH_USER>
  LocalForward 127.0.0.1:8080 127.0.0.1:8080
  ExitOnForwardFailure yes
  ServerAliveInterval 30
```

Then start the tunnel with `ssh -N thor-lens`. The **Connect AI** page generates
both forms and lets the operator enter the SSH user, host or IP, and local
tunnel port; it offers them for copying once the user and host are filled in,
and shows the client setup command for the tunnel's local endpoint. It does
not guess a LAN address when the browser uses loopback;
Docker, VPN, NAT, and multi-interface systems make such guesses unreliable.
For the [container image](#container-image), the SSH destination is the Docker
host, not a container-internal address, and the tunnel targets the port that
is published there.

See [the complete MCP guide](docs/MCP.md#remote-access-through-ssh) for separate
MCP-port examples and security notes.

HTTP transport routes:

| Route | Description |
|-------|-------------|
| `POST /mcp` | Send MCP JSON-RPC messages. The body may take at most 1 MiB; a larger one answers `413`. `initialize` opens a session and returns its ID in `Mcp-Session-Id`; every later request sends it back, or answers `400`. |
| `GET /mcp` | Open an event stream in a session; THOR Lens sends no notifications on it. |
| `DELETE /mcp` | End the session. |

A session ends when its case is closed, switched or reopened, and its next
request answers `404`; the client then sends a new `initialize`. Earlier
versions issued no session, so a client kept working in whichever case was
open. See [Streamable HTTP](docs/MCP.md#streamable-http).
| `GET /mcp/sse` | Establish a legacy SSE connection. Only with `--mcp-legacy-sse`; otherwise `404`. |
| `POST /mcp/message?sessionId=...` | Send messages for SSE clients; the body must be `application/json` (otherwise `415`) and at most 1 MiB (otherwise `413`). Only with `--mcp-legacy-sse`; otherwise `404`. |

### Stdio Transport

Stdio mode runs only MCP, without the web UI:

```bash
./thorlens serve --case ./cases/demo --mcp-stdio
```

Example configuration:

```json
{
  "mcpServers": {
    "thor-lens": {
      "command": "/absolute/path/to/thorlens",
      "args": ["serve", "--case", "/absolute/path/to/cases/demo", "--mcp-stdio"]
    }
  }
}
```

### MCP Tool Groups

The MCP server exposes tools for:

- Case information: metadata, object type counts, time kind counts.
- Query and search: filtered event search, event detail, batches, temporal neighborhoods, high-score events.
- Aggregation: time buckets, type buckets, score buckets, filtered counts.
- Analysis: schema and top-entity inspection, object-specific activity,
  related events, source-log line neighborhoods, and time range summaries.
- Multi-host population analysis: event prevalence, affected-host discovery,
  host summaries, scan identities, completion state, and denominator context.
- Tags, comments, bookmarks, selections, exclusion filters, attributed agent
  mutations, and the atomic score-shadow annotation bundle.

Free-form MCP tags and comments do not create a structured assessment and
therefore cannot move an event into **AI-cleared**. Structured assessments are
currently written by THOR Lens worker runs.

## HTTP API

The local HTTP API has these route groups; the web UI uses most of them:

| Group | Routes |
|-------|--------|
| Setup and case lifecycle | `GET /api/app-state`, `GET /api/access-token`, `GET /api/cases`, `GET /api/cases/{name}/system-info`, `GET /api/cases/{name}/removal-preview`, `POST /api/cases/{name}/activate`, `POST /api/case/close`, `DELETE /api/cases/{name}` |
| Service operations | `GET /api/operations` |
| Browser imports | `POST /api/imports`, `GET /api/imports/{id}`, `POST /api/imports/{id}/cancel`, `GET /api/imports/{id}/diagnostics` |
| Network ingestion | `GET /api/ingest`, `POST /api/ingest/finalize`, `POST /api/ingest/stop`, `POST /api/ingest/scans/{scan_ref}/removal-preview`, `DELETE /api/ingest/scans/{scan_ref}`, `GET /api/cases/{name}/received-logs`, `GET /api/cases/{name}/received-logs/files/{file_name}`, `GET /api/cases/{name}/received-logs/files/{file_name}/init`, `GET /api/cases/{name}/received-logs/archive` |
| Network ingestion health | `POST /api/ingest/health/acknowledge` (the session-level health causes the analyst saw; see [docs/network-ingestion.md](docs/network-ingestion.md#sender-provenance)) |
| Case and counts | `GET /api/meta`, `/api/time-kinds`, `/api/hostname-counts`, `/api/filtered-counts` |
| Buckets | `GET /api/buckets`, `/api/buckets-by-type`, `/api/buckets-by-score` |
| Events | `GET /api/events`, `GET /api/event/{id}`, `GET /api/event/{id}/process-tree` (the processes of a process event's scan in tree order; `400` for another event), `GET /api/event/{id}/process` (a process's sockets, handles, PE-Sieve findings and memory ranges, and the other objects of the scan that name its image), `GET /api/systems` (the scans of the case, one per scanned system, each with the process event that opens its process tree), `GET /api/system-tree` (`kind=files` or `registry`, `system`: one level of that scan's file or registry tree below `path`, in pages of 2,000 entries, or with `q` the paths that contain it, in pages of 500; `offset` asks for a later page; `min_score=60` keeps the entries with that score or a higher one, 0 to 100, `referenced=1` the paths of a file tree that other objects name without a file or MFT entry in the log, `owner` the files and folders one account owns), `GET /api/event/{id}/system-location` (the scan and the tree and path that hold an event; `tree=files` places a process by its image), `GET /api/event/{id}/investigation` (what an AI investigation that starts from the event would search the case for: the `dimensions` `folder`, `user` and `rule`, each with its `value` or `available: false`, the `quota` of events one dimension adds, and `available` with a `reason` when the service cannot start it), `GET /api/system-sections` (`system`: the lists that scan has objects for, such as `services`, `connections` or `users`, with the number of objects), `GET /api/system-list` (`system`, `list`: one row for each object with the columns of the list, the highest score first, in pages of 5,000 rows; `offset` asks for a later page; a column with `link` `user` or `path` holds an account or a file path), `GET /api/reference-targets`, and lane-aware `GET /api/case-events` (`actionable`, `needs_review`, `ai_cleared`, or `dismissed`; annotation `types` include `assessment`; `run_id` keeps one agent run's events; a row that Needs review holds for a benign AI verdict on a score of 60 or higher carries `case_lane_reason: "benign_high_score"`) |
| Tags and comments | `GET/POST /api/event/{id}/tags`, `DELETE /api/event/{id}/tags/{tag}`, `GET/POST /api/event/{id}/comments`, `DELETE /api/event/{id}/comments/{commentId}`, `POST /api/event/{id}/comments/{commentId}/restore`, `GET/DELETE /api/tags` |
| Tag merge | `POST /api/tags/merge` (gives the chosen tags one name; see below) |
| Tag merge Undo | `POST /api/tags/merge/{id}/undo` (reverts that merge) |
| Bookmarks | `PUT/DELETE /api/event/{id}/bookmark` |
| Case disposition | `PUT/DELETE /api/event/{id}/case-disposition` (an analyst's verdict on the event's source record; see below) |
| Case dispositions | `POST /api/case-dispositions` (several verdicts, restores or an Undo in one request; see below) |
| Selections | `GET/POST /api/selections`, `GET/POST /api/selections/{id}/events`, `DELETE /api/selections/{id}/events/{eventId}` |
| Muted rules | `GET /api/muted-reasons` (`{reasons: [{id, kind, name, created_at}], paused}`), `POST /api/muted-reasons` (`{kind, name}`), `DELETE /api/muted-reasons/{id}`, `PUT /api/muted-reasons/paused` (`{paused}`), each answering the list; `GET /api/reason-rules` (the rules and heuristics that gave events a score, the one that reaches most objects first: `rules` with `events`, `objects`, `hosts`, `max_score` and `muted_id`, and `thor_scored_objects`, `scored_objects`, `muted_max_score`); see below |
| Exclusions | `GET/POST /api/exclusion-filters`, `DELETE /api/exclusion-filters/{id}`; read-only counts: `GET /api/exclusion-filters/preview?pattern=...` (the rows one pattern would hide) and `GET /api/exclusion-filters/hidden` (the rows the saved filters hide together) |
| Exports | `GET /api/case-events/export` with `format=csv` or `format=html` (the default); `POST /api/export/selection/{id}` and `POST /api/export/query` are not implemented and answer `501` |
| Config | `GET/POST /api/config` |
| Agents | `/api/agents/...` for scenario editing, config, runs, progress, traces, annotations, rollback, pause/resume/stop, and deletion |
| Health | `GET/HEAD /healthz` (outside `/api`; answers with or without a case; see [Monitoring the service](#monitoring-the-service)) |
| Agent run list | `GET /api/agents/runs`, newest first: `limit` (default 500) and `after_run`, the last `run_id` of a page, which lists the runs after it (`400` when it names no run) |
| Agent run trace | `GET /api/agents/runs/{id}/thinking`: `after` and `before` (sequence numbers) page through the stored trace, `phase`, `kind` and `q` narrow it, `limit` is the page size (at most 5,000); see [docs/agents/trace.md](docs/agents/trace.md#http-api) |
| Agent run outcomes | `GET /api/agents/run-outcomes?run_id=…&run_id=…` (at most 100 runs): each run's outcome as `/api/agents/runs/{id}/outcome` answers it, and the runs without a record in `not_found` |

The API handlers answer an error with its status and the JSON body
`{"error": "<message>"}`. A `500` says what failed and, when you can fix the
cause, why, as in `Failed to add tag: the disk is full`: a full disk, a lock
that another program holds on the case database, a read-only, missing, damaged
or unreadable file, or a case database that a newer THOR Lens build wrote. The
underlying error can hold SQL and absolute paths, so it goes to the server log
with the request's method and path. Earlier versions answered with that text
and logged nothing; a client should read the status, not the wording of a
`500`. A response that the server cannot encode as JSON,
for example one that holds a NaN, answers `500` with such an error. A JSON
request body larger than 1 MiB answers `413`; earlier versions answered `400`
as for a malformed body. `POST /api/selections` answers a name that is already
taken with `409` and a message that gives the selection's ID; earlier versions
answered `500` with the database's constraint message.

With a case open, an unknown `/api` path answers `404` and a method that a
route does not take answers `405` with an `Allow` header, both with that JSON
body; earlier versions answered them in plain text. When the agent store of a
case cannot be opened, the server log says why and every `/api/agents/...`
route answers `503`; earlier versions answered `404` as for an unknown path.
Every request passes the [request checks](#request-checks) first.

A case request reads the case data of one version while it queries, and a live
publication waits for it. It does not hold that version while it waits for its
client: the request body, at most 1 MiB, is read first and must arrive within
30 seconds (otherwise `400`), and the answer is sent after the queries are done.
`GET /api/case-events/export` reads the lane's events in one query and then
sends the export 500 events at a time, without `Content-Length`; a failure
after the export has started ends the connection, so the download fails
instead of saving a shortened file. Closing or switching the case cancels its
requests and MCP calls; one that still waits for its client two seconds later,
because the client stopped sending or reading, is disconnected. Earlier
versions held the case data while a request waited for its client, so such a
client held up live publications, the requests behind them, and **Close
case…** for as long as it stayed connected.

The time bounds of the event list, the filtered counts and the histograms
(`from`, `to`, `min_date`, `max_date`) take an RFC 3339 time, the same without
an offset (read as UTC), or a date, between `1677-09-22T00:00:00Z` and
`2262-04-11T23:47:16Z`, the range the timeline stores. A bound outside it
answers `400` with that range; earlier versions answered `500`.
`POST /api/config` answers `400` for a `timeline_min_date` that is not empty
and not such a time, for a `timeline_future_days` other than `-1` (no maximum)
or a number of days that keeps today plus those days in the range, and for a
minimum after that maximum. Earlier versions saved such settings, and every
timeline query of the case then failed. `GET /api/config` answers what a
setting like that can be applied as, and the server logs a warning: a date
outside the range moves to its nearer end, an unreadable one becomes the
default `2000-01-01`, a negative number of days means no maximum, too many
days become the most the range allows, and a minimum after the maximum becomes
the default. The file keeps the stored settings until the next save, which
replaces it as a whole (it is written to a temporary file that replaces
`ui_config.json`).

`GET /api/events`, `/api/filtered-counts`, `/api/buckets`,
`/api/buckets-by-type` and `/api/buckets-by-score` answer `400` for a query
parameter they do not read, with a message that lists the ones they accept.
Earlier versions ignored it, so a misspelled filter, such as `sort` for
`sort_by`, answered with the unfiltered evidence. The paging and selection
parameters belong to `/api/events` alone; the histograms accept
`include_untimed`, which the web UI sends with every filter, and ignore it.

`POST /api/event/{id}/tags` answers `400` for a tag made of dots only, such as
`.` or `..`: `DELETE /api/event/{id}/tags/{tag}` cannot address it, because
the browser and the router resolve the path segment first. Such a tag that an
earlier version stored can be removed with **Delete human tags…** in the
Settings dialog's Danger zone (`DELETE /api/tags`).

Closing the case, opening another one, or stopping the service cancels the
case requests that are still running. Such a request answers `503` with
`{"error": "the case was closed while the request ran"}`; earlier versions
answered the event list, the counts, the histograms, Case View, event details,
Operations, run outcomes and the case export with `200` and an empty body.

`DELETE /api/event/{id}/comments/{commentId}` deletes a comment: it stays in
`annotations.sqlite` with the time of the deletion, and the event details,
the comment counts and filters, Case View, both case exports and the MCP tools
leave it out. `POST /api/event/{id}/comments/{commentId}/restore` brings it
back; it is the web interface's **Undo**. Both answer `{"status": "ok"}`, also
when the comment already was deleted or live, and `404` for a comment the
event does not have. The analyst's comments can be deleted, and so can an AI
comment that no run wrote (an MCP `add_comment` without run provenance). An
AI comment that a run wrote answers `409` and names the run: undoing that
run's changes on the Agents page withdraws it. Earlier versions could not
delete a comment at all.

`PUT /api/event/{id}/case-disposition` records an analyst's verdict on an
event. `{"disposition": "confirmed", "reason": "malicious"}` (or
`"suspicious"`) confirms it: the event is **Actionable** whatever the AI
assessments say. `{"disposition": "dismissed", "reason": "false_positive"}`
dismisses it with one of `not_relevant`, `incorrect_ai_interpretation`,
`false_positive`, `benign_expected`, `duplicate`, `out_of_scope`, or `other`.
Both take an optional `note` of up to 2,000 characters and answer the recorded
disposition; any other disposition or reason answers `400`. Earlier versions
accepted only `dismissed`. A new decision replaces the current one, and
`DELETE` ends it (the answer's `disposition` is then `active`), which returns
the event to the lane its annotations and AI assessments give. Each decision
also adds an analyst comment that starts with `Human decision:`; those comments
do not move an event to **Actionable** by themselves. `GET /api/event/{id}` and
the rows of `GET /api/case-events` carry the current `case_disposition`
(`active` once the decision was withdrawn), and
the case exports name it in a `Human Disposition` column (the last CSV column)
and a **Disposition** line.

A verdict covers the event's whole source record: every timeline point that
shares its host, source file and line, and object ID (a file's CREATED,
MODIFIED and ACCESSED times, for example), whether the Case view had loaded
them or not, so no point of a dismissed record stays in a lane or its export.
`PUT` and `DELETE` decide all of them in one transaction, and the answer is the
named event's disposition. Earlier versions decided the named point only;
records decided that way keep their points' decisions until the next verdict
on them.

`POST /api/case-dispositions` decides several items in one request:
`{"decisions": [{"disposition": "dismissed", "reason": "duplicate", "note": "…",
"event_ids": ["…", "…"]}]}`. A decision is `dismissed` or `confirmed` with its
reason, as above, or `active`, which ends the current one and takes no reason
or note. Each covers the source records of its `event_ids`; with
`"scope": "event"` it covers the named events only, which is how the Case
view's **Undo** returns each point to its own earlier decision. A request names
at most 5,000 events and decides at most 5,000 timeline points. The batch is
decided whole or not at all: a malformed decision, an invalid event ID, more
than 5,000 events or points, or two decisions that cover one source record answer
`400`, and an event the timeline does not have answers `404` with its ID in
`missing_event_ids`; neither writes anything. The answer lists, for each named
event in request order, the points it covered, whether each changed, and the
decision each had before (`previous`, `null` when it had none), and counts the
changed points in `changed`.

`GET /api/case-events` and `GET /api/case-events/export` search and filter
the lane like the event list: `q` keeps the events its text matches and
`min_score` (0 to 100) those that score at least that much. `sort_by=score`
orders the lane by score instead of time (`sort_by=time`, the default), in
`sort_direction`. `total` and the export follow the search and the filter;
`lane_totals` still count the whole lanes. Earlier versions ignored these
parameters.

`POST /api/imports` takes the `case_name` and `log_timezone` fields before the
`file` parts and refuses as soon as it can, without reading the rest of the
upload: `400` for an invalid name or timezone, a file before `case_name`, an
invalid or duplicate file name, or more than 256 files, `409` for a taken
name, an open case, or another upload or import that is running, `507` when
the disk of the cases directory is full, and `503` when THOR Lens stops while
the upload arrives. When more than 256 KB of the upload is left, the server
closes the connection after the answer. A script that uploads with curl should pass `-H 'Expect:'`;
with curl's default `Expect: 100-continue`, an early refusal can end in
`Send failure: Broken pipe` instead of the answer. A client that sends the
whole upload before it reads the answer, such as Python's `urllib`, reports a
broken pipe or a reset instead of an early refusal.

`POST /api/imports/{id}/cancel` cancels a queued or running import, sent with
the header `X-THOR-Lens-Request: 1` like the other setup requests. It answers
`202` with the job, which then has `"cancel_requested": true`; poll
`GET /api/imports/{id}` for the outcome. The job ends with status `cancelled`
once the import has stopped and deleted its staging; no case is created, and
the upload is deleted right after. It ends with `completed` instead when the
import created its case before it saw the cancel. A job that is already cancelled is answered
with `200`, one that has created its case or failed with `409`, and an unknown
job with `404`. Stopping the service cancels a running import the same way. Such
a job ends with status `failed` and an `error` that says THOR Lens is stopping,
which a client sees only if its request arrives before the server closes.

`POST /api/agents/runs` and `POST /api/agents/runs/batch` reject a body with an
unknown field, such as `dryrun` for `dry_run`, with `400`. A run always uses
the stored agent configuration: a body that carries `config` answers `400`
(earlier versions let it replace the stored provider settings for that run).
A start answers `400`
for an invalid request, configuration, or scenario (including a step-based
one), `404` for a scenario file that does not exist, `503` when the server
runs without MCP (`--mcp-port 0`) or is closing the case, and `500` when the
stored configuration file exists but cannot be
loaded (see [Agent configuration](docs/agents/config.md)). A batch where some
scenarios start answers `200` and lists the others in `failed`; a batch where
none starts answers the status that all its failures share, `400` when they
differ but are all the request's, and `500` otherwise. Pause, resume, and stop
answer `404` for a run that is not active and `409` for a run that cannot
pause or resume now. `GET /api/agents/runs/{id}`, its `/thinking`, `/steps`,
`/stats` and `/annotations`, `POST /api/agents/runs/{id}/revert-annotations`
and `DELETE /api/agents/runs/{id}` answer `404` for a run that does not exist,
and `500` when the run history cannot be read or written. `/steps` answers
`[]` for a run without steps. `/annotations` lists the run's attribution
records in ID order, at most `limit` (default 1000, at most 10,000); its
`truncated` is `true` when more follow, and `after_id` set to the last `id`
returned reads them. `POST /api/agents/runs/{id}/revert-annotations`
answers `409` for a run that is pending or running, for a stopped run whose
worker has not returned yet (a stop records the run as cancelled at once),
and for a run whose annotations were undone already. The scenario editor's `GET` and `PUT
/api/agents/scenarios/content` answer `404` for a missing file and `500` when
the file cannot be read or written.

`POST /api/agents/runs` with `seed_event_id` starts the investigation of one
event (**Investigate** in the event's details): the built-in
`built-in/event-investigation.yaml`, or the scenario `scenario_path` names when
it has an `event_investigation` section. `dimensions` lists what is searched
besides the event: `folder`, `user`, `rule`. Without the field every dimension
the event has something for is searched; `[]` investigates the event alone.
The start answers `404` for an unknown event and `400` for an unknown
dimension, for `dimensions` without `seed_event_id`, and for a scenario that
does not start from an event. A scenario that does is refused without
`seed_event_id`, in a batch, and by the standalone CLI.

A start answers `429` while `--max-agent-runs` runs (default 4) are active,
and creates no run; the request succeeds unchanged once one has ended. A start
answers `400`, naming each limit, when the scenario's limits or `max_actions`
are negative, above their maximum, or (`max_runtime`) not a whole number of
seconds (see [`scenarios/README.md`](scenarios/README.md#limits)). `POST
/api/agents/runs/batch` starts each scenario file once, however often or in
whatever spelling `scenario_paths` names it. It answers `400` when the batch
names more files than may be active at once, and `429`, starting none of its
runs, when they do not all fit the free places; a batch is admitted whole or
not at all, so that a retry does not start a second copy of the runs that fit.
Earlier versions started a run for every entry and had no cap. A run's
`limits` and a scenario's `effective_limits` also carry `max_llm_tokens`, the
run's token budget; a run recorded before it existed has none.

`GET /api/agents/config` never returns an API key; each provider carries
`has_key`, which says whether one is stored. `POST /api/agents/config` stores a
key without the blanks around it and answers `400` for a key with a blank or
control character inside, for a base URL that it sets or changes unless that
URL is `https`, or `http` to `localhost`, `127.0.0.0/8` or `::1`, without a
user name or password, and for a `${NAME}` reference outside `api_key`. A blank
key keeps the stored one, except that `"has_key": false` removes it and a new
scheme, host or port in the base URL clears it; the answer then lists the
provider in `cleared_api_keys`. See
[Agent configuration](docs/agents/config.md#configure-in-the-web-ui).

`GET /api/agents/scenarios` gives each scenario its `id`, which the runs of it
record as `scenario_id`, and `effective_limits`: the budget a run starts with
when the request does not override `max_actions` (`max_runtime_seconds`,
`max_llm_calls`, `max_actions`, `max_steps`, `max_depth`, as in a run's
`limits`). Its `limits` remain the values the file declares. Earlier versions
sent neither field.

`GET /api/agents/scenarios/content` also answers `hash`, the SHA-256 of the
file's content. `PUT /api/agents/scenarios/content` takes it back as
`base_hash` and answers `409` without writing anything when the file changed on
disk since; without `base_hash` it saves without that check, as earlier
versions did. A save answers the new content's `hash`, and, when it replaced a
built-in scenario (a file under `built-in/`), `backup`: the `path` of the copy
it kept of the replaced file, relative to the scenario directory
(`.backups/built-in/<name>.yaml.<UTC time>.bak`), and `kept`, how many backups
of each scenario are kept (5). Scenario listing skips `.backups/`.

Before `POST /api/agents/runs` or `POST /api/agents/runs/batch` accepts a
start, the server resolves the default provider as the run would, without
contacting it. No default provider, a provider that is not supported, a
missing API key (including a `${NAME}` key whose variable is not set) and a
base URL that is not an absolute `http` or `https` URL answer `400` with the
reason, and no run is recorded; earlier versions accepted such a start, and
the run failed at once. An undo (`revert-annotations`) answers `"status":
"partial"` only when something was left in the case; a run whose annotations
the analyst removed since is undone `completed`, where earlier versions
reported its annotations as skipped legacy changes.

`GET /api/agents/runs/{id}/outcome` answers what a run left in the case:
`verdicts` counts its assessments that were not undone by verdict
(`malicious`, `suspicious`, `benign`, `unknown`), `annotated_events` counts the
events that still carry one of its tags, comments, or bookmarks, `case_events`
counts its timeline points in the Case view, `decisions` splits those into
`open`, `confirmed`, and `dismissed`, and `top` lists up to three of its items
that are not dismissed, one per source record: malicious, then suspicious, then
unknown verdicts, then events it annotated without one, each by score. It
answers `404` for a run that does not exist. `GET /api/case-events` and
`GET /api/case-events/export` take `run_id` to keep the events that run
assessed outside a dry run or still annotates; the lane totals, pages, and
exports then count those events only, and an unknown run selects none.

`POST /api/agents/runs/{id}/revert-annotations` also undoes a run that has no
run record: a run of `thorlens-agents` or another MCP client, or a deleted run.
Such a run qualifies by its changes in the case alone, it answers `404` only
when the run has neither a record nor a change left, and undoing a registered
run of another client ends its registration first. Earlier versions answered
`404` for every run without a record. The undo withdraws the run's tags,
comments, and bookmarks (keeping those another run still claims) and its AI
assessments, which keep their rows for audit; it is final. `GET
/api/agents/runs/{id}/revert-preview` answers what the undo would do now, with
the same `result` fields as the undo (`assessments_reverted` included), and
`lane_exits`, the number of the run's events that would leave each Case lane
(`actionable`, `needs_review`, `ai_cleared`, `dismissed`) once its assessments
are withdrawn; it changes nothing and answers as the undo would refuse. `GET
/api/agents/annotation-runs` lists the runs without a record that still have
changes in the case, each with its `run_id`, `scenario_id`, and the number of
`tags`, `comments`, `bookmarks`, and `assessments` an undo would withdraw.

Earlier versions also routed `POST /api/agents/runs/all`, which started
nothing and always answered `501`. The route is gone, so such a request now
answers `405`; `POST /api/agents/runs/batch` starts several scenarios.

Adding a tag or an exclusion filter that already exists changes nothing. `POST
/api/event/{id}/tags` then answers `{"status": "ok", "created": false}`, and `POST
/api/exclusion-filters` answers with the saved filter's `id` and `"created": false`;
a client must not undo such an add by removing that tag or filter.

Every exclusion filter says who saved it. `GET /api/exclusion-filters` lists
`origin` (`analyst` for a filter saved through `POST /api/exclusion-filters`,
`agent` for one saved over MCP, `unknown` for one saved before this was
recorded, which counts as the analyst's), `client` (`web`, or the name the MCP
client gave), and the `run_id` and `scenario_id` an agent gave. The web API
can still remove any filter; MCP clients can remove only an agent's. Undoing an
agent run withdraws the filters it saved and reports them as
`exclusion_filters_removed`. While a case is active, `GET /api/app-state`
carries `exclusion_filters_version`, which changes whenever a filter is added
or removed, so an open tab reloads the list when it changes. Opening a case
upgrades its `annotations.sqlite` to schema version 3; an earlier THOR Lens
build then refuses the case (`annotations.sqlite has schema version 3, but this
THOR Lens build supports versions 0 to 2`) instead of writing to it.

`POST /api/event/{id}/tags` stores a tag without the blanks around it.
`DELETE /api/event/{id}/tags/{tag}` and the `tag` and `tags` filters of the
event lists compare tags the same way, the stored ones included: deleting
`%20x%20` removes the tag `x`, and a tag that an earlier version stored with
blanks is removed and found under its trimmed spelling too. Earlier versions
compared the stored tag exactly, so such a delete answered `ok` and removed
nothing. `GET /api/tags` counts such a tag under its trimmed spelling, together
with the trimmed copies; earlier versions listed each spelling separately.

`GET /api/tags` answers `{"<tag>": <events>}`, the number of events that carry
each tag. With `include=origin` each tag maps to `{"count": <events>, "human":
<events>, "agent": <events>}` instead: all the events that carry it, those an
analyst tagged, and those an agent tagged, so an event both tagged counts in
`human` and in `agent`. Any other `include` value answers `400`. The web UI
asks for the origins to mark each tag in its Tags filter.

`POST /api/tags/merge` with `{"sources": ["<tag>", ...], "target": "<tag>"}`
gives every tag named in `sources`, an analyst's or an agent's, the name
`target`, in one transaction; an event that already carries `target` in that
origin keeps one, and an agent tag keeps its run provenance. It answers
`{"merge_id", "target", "sources", "human", "agent", "collapsed"}`: the tags it
changed by origin, and how many of them folded into an existing `target`.
`POST /api/tags/merge/{merge_id}/undo` restores the tags and their provenance
as they were. The target follows the rules of `POST /api/event/{id}/tags`
(`400`); a source that no event carries answers `404`, as does the Undo of an
unknown merge or one already undone, and an Undo after a merged tag was
removed or its run undone answers `409`. `case:not-relevant` cannot be merged. The merge record
is schema version 4 of `annotations.sqlite`, which opening a case writes; a
build that supports only version 3 then refuses the case.

A muted rule (`POST /api/muted-reasons`) stays on every event that carries
it and no longer counts towards its score: every `score` the API, the export
and the MCP tools return is the score of the reasons that are left, and `0`
for an event whose reasons are all muted. `kind` is the `signature.kind` of a
reason and `name` its `signature.rule_name`, or its `summary` when it has no
rule name. `GET /api/event/{id}` adds `thor_score`, the score THOR gave the
event, when a muted rule changed it. A change of the list changes the scores
of the whole case: its answer carries the next `X-THOR-Lens-Data-Version`, as
a publication of the receiver does, and a request that names the earlier
version answers `409`. `PUT /api/muted-reasons/paused` with `{"paused": true}`
shows THOR's scores again and keeps the list. `POST` answers `400` for a name
that is empty, longer than 1,000 bytes or holds control characters, and
`DELETE` `404` for an ID that is not on the list. The list is schema version 5
of `annotations.sqlite`, which opening a case writes; a build that supports
only version 4 then refuses the case. See
[Muted rules](docs/timeline-ui.md#muted-rules).

The web UI polls the case summaries, so they leave out lists that can be large.
In a received case, `ingestion.scans` and `ingestion.sources` hold one entry per
THOR scan, and so do `ingestion.session.scans` and `ingestion.session.sources`
in the status of a receiver; a case also lists its `hostnames` and
`source_files`. `GET /api/app-state` leaves all of them out of `active_case`
and of `ingestion.session`, and `GET /api/meta` and `GET /api/cases` leave out
`ingestion.sources`. The counters, such as `identified_scans`, stay. Add
`include` with a comma-separated list of `scans`, `sources`, `hostnames`, and
`source_files` to get the lists, for example `include=scans,sources`.
`POST /api/cases/{name}/activate` and `POST /api/case/close` answer with the
app state without the lists. `GET /api/ingest` always sends the receiver's
lists, `[]` while they are empty. Earlier versions of `GET /api/app-state`
always sent `ingestion.session.scans`, `ingestion.session.sources`,
`active_case.hostnames`, and `active_case.source_files`.

`GET /api/cases` lists the stored cases, the newest created first. Each case's
`last_opened` is when a THOR Lens service last opened it, in UTC: the modification
time of its `.thorlens.lock`, which every service writes when it opens the case.
It is absent for a case that no service which locks cases has opened. An open
that fails after taking the lock, and `import --replace` of the case, which locks
it too, also set it. `GET /api/app-state` does not send it.

Each case's `saved_work` counts what was left on its evidence: `tags`,
`comments`, `verdicts`, `bookmarks`, and `agent_runs`, as the
[removal preview](#managing-cases) counts them (deleted comments, and the tag
and comment that record a verdict, are not counted). A case that was imported
and never worked on has all five at `0`. The counts are read from the case's
databases read-only and kept until one of those files changes. `saved_work` is
absent for a case that this service or another THOR Lens process has open, and
when the work could not be counted; `GET /api/app-state` does not send it.
Earlier versions sent no `saved_work`.

Closing a case is guarded against stale clients. Read the current
`mcp.case_activation_id` from `GET /api/app-state`, then send it quoted in the
close request as `If-Match: "<case_activation_id>"`. `POST /api/case/close`
returns `428 Precondition Required` when the header is missing and `412
Precondition Failed` when another case activation has replaced it.

The web UI sends the activation it opened in the `Thor-Lens-Case-Activation-ID`
header with every request for case data. A request whose activation is no
longer the open one, because another tab or client closed or replaced the
case, is not carried out and answers `409 Conflict` with `this case was closed
or replaced, for example in another browser tab; the request was not carried
out`; the page then reads `GET /api/app-state` and says where the case went.
Earlier versions answered `the current case changed; return to Operations and
reopen the intended case`. A request without the header goes to the open case.
MCP requests are not affected: a stale activation there keeps its own answers
(see [`docs/MCP.md`](docs/MCP.md)).

### Request checks

Without an access token THOR Lens has no authentication and is reached on
loopback only. Both listeners, the web port and a separate `--mcp-port`,
refuse the requests that a web page open in the analyst's browser could send
by itself:

- The `Host` header must name `127.0.0.1`, `localhost` or `[::1]`. The port is
  not checked, so an SSH tunnel to another local port keeps working. Any other
  name, and a request without a `Host`, answers `403`.
- A request that sends `Origin` must come from the same scheme and host. On
  `/api` and `/mcp`, a browser request marked `Sec-Fetch-Site: cross-site` or
  `same-site` is refused too; a page on another local port is same-site. Both
  answer `403`.
- An `/api` request other than `GET`, `HEAD` and `OPTIONS` needs the header
  `X-THOR-Lens-Request: 1` (`403` without it) and, when it has a body,
  `Content-Type: application/json` (`415` otherwise). The browser upload,
  `POST /api/imports`, sends multipart form data instead. `/mcp` needs no
  extra header.

Earlier versions required the header only for the setup routes, read any body
as JSON, and answered any `Host` and `Origin`. A script sends, for example:

```bash
curl -X POST -H 'X-THOR-Lens-Request: 1' -H 'Content-Type: application/json' \
  -d '{"comment": "checked"}' http://127.0.0.1:8080/api/event/<event_id>/comments
```

These checks are not authentication. Any user or process on the THOR Lens host
can send these headers, so it can still call the loopback API and the MCP
endpoint, read every case, change annotations and delete cases. Run THOR Lens
on a host whose local users you trust, or give it an access token.

With an [access token](#serving-on-a-network) the checks change in three
points:

- Every request needs the token: as `Authorization: Bearer <token>`, as the
  cookie `thorlens_access` of the sign-in page, or as the password of HTTP
  Basic authentication. Without it the answer is `401` with
  `WWW-Authenticate: Bearer` and `X-THOR-Lens-Access: token`: the sign-in page
  for a browser that asks for a page, a JSON error on `/api` and `/mcp`. No
  answer carries a `Basic` challenge, so a browser never shows its own login
  dialog. `GET` and `HEAD` `/healthz` need no token.
- `POST /sign-in` takes the token from the form of the sign-in page
  (`token`, and `next` for the path to return to) and sets the cookie:
  `HttpOnly`, `SameSite=Lax`, without a lifetime, and `Secure` when a reverse
  proxy reports `X-Forwarded-Proto: https`. `POST /sign-out` removes it. Both
  refuse a form on another site.
- `GET /api/access-token` answers a request that carries the token or the
  cookie with `{"token": "…", "variable": "THORLENS_AUTH_TOKEN"}`; **Connect
  AI** asks it for **Show access token**. A browser that is signed in can
  therefore read the token itself, so sign out on a system you share. A
  service without a token answers `404`.
- The `Host` header may name any host, because the service is reached under
  the names of its system; a request without a `Host` still answers `403`. A
  page on another site has no token to send.
- An `Origin` must name the request's host under `http` or `https`, so that the
  web interface also works behind a reverse proxy that terminates TLS.

The `Sec-Fetch-Site` rule and the `X-THOR-Lens-Request` and content type rules
apply unchanged.

The web interface comes with a Content Security Policy that allows only its
own scripts and keeps it out of other pages' frames, and every answer carries
`X-Content-Type-Options: nosniff` and `Referrer-Policy: no-referrer`. API and
MCP answers carry `Cache-Control: no-store`. The files under `/assets/`, whose
names hold a hash of their content, may be cached for a year; the page itself
is checked again on every load. `/assets/` answers `404` instead of a list of
its files.

## Architecture

```text
Import
THOR JSONL/JSON/LOG (plain, .gz, .zst, .zstd) -> importer -> partitioned Parquet + meta.json

Receive
THOR JSON Log v3 or v2 -> durable receive spools -> live Parquet generations

Serve
Parquet -> DuckDB -> HTTP API / MCP -> Web UI / LLM tools
SQLite annotations, dispositions, and AI assessments ---------^
```

Every timeline event has a deterministic `event_id` derived from stable event fields, so annotations can survive re-imports when the underlying evidence is unchanged. `import --replace` keeps the previous case's annotation stores so they can be carried over; see [Replacing a case](#replacing-a-case).

The ID also depends on the case name and on the name of the input file, which
`source_file` and `meta.json`'s `source_files` record. An input is named by its
file name; for the ID a `.gz`, `.zst`, or `.zstd` suffix does not count, so a
compressed and a decompressed copy get the same IDs. When inputs of one import
share a file name, each is named instead by the shortest end of its absolute
path that none of the others has, in forward slashes on every platform:
`--log ev/hostA/thor.jsonl --log ev/hostB/thor.jsonl` names them
`hostA/thor.jsonl` and `hostB/thor.jsonl` from any working directory and
however the paths are typed (`./ev/...`, `ev/...`, or absolute). A file given
twice, once relative and once absolute, is imported twice, as `thor.jsonl` and
`thor.jsonl#input-2`. No local path is stored beyond the folders that tell the
inputs apart. Inputs whose file names differ, and single inputs, keep the bare
file name, as browser imports (which refuse two files of the same name) and
network-received cases (whose source files never share a name) always do. A
case imported by an earlier version from inputs that share a file name keeps
its IDs and `source_file` values, the paths as they were typed, until it is
imported again; the new import gives those inputs new IDs, so notes on their
events do not carry over.

## Troubleshooting

### Build tools are missing

Install the required toolchain:

```bash
# macOS
brew install go node
xcode-select --install

# Ubuntu/Debian
sudo apt update
sudo apt install golang-go nodejs npm build-essential
```

On Windows, put a MinGW-w64 gcc on the `PATH` (for example MSYS2's
`mingw-w64-ucrt-x86_64-gcc`); cgo needs it for DuckDB and SQLite.

### Port already in use

`thorlens serve` binds its web port, and a separate `--mcp-port`, before it opens a
case or starts the receiver. A busy port therefore ends the start with an error that
names the address, for example `web interface address 127.0.0.1:8080 is already in use`,
and nothing has been opened or changed. Stop the process that holds the port, or use a
different one:

```bash
./thorlens serve --case ./cases/demo --port 9000
```

### Monitoring the service

`GET /healthz` (or `HEAD`) on the web port tells a monitoring probe whether the
service runs. It needs no case and no request header, answers while a case
opens or closes, and passes the same Host check as every route, so probe
`http://127.0.0.1:8080/healthz` or `localhost`, directly or through an SSH
tunnel. A service with an [access token](#serving-on-a-network) answers it
without the token and under any host name. It answers `200` with a small JSON object: `status` (`ok`), `version`,
`case_active`, and, when the service runs a receiver, `receiver` with its
`lifecycle`, `health`, `transport`, `active_connections`, `receipt_paused`,
`receipt_stopped` and `projection_status`:

```json
{"status":"ok","version":"0.10","case_active":true,"receiver":{"lifecycle":"open","health":"healthy","transport":"idle","active_connections":0,"receipt_paused":false,"receipt_stopped":false,"projection_status":"current"}}
```

It names no case, path or evidence. Once the service has begun to stop it
answers `503` with `status` `stopping`, until its port closes. A probe that
gets no answer or a `503` sees a service that is down or going down; look at
the service log for why. Run the service with `--log-format json` when the log
goes to a log collector.

### Case is already open by another THOR Lens process

A case can be open in only one THOR Lens service at a time: opening it marks agent
runs that are still recorded as running as interrupted by the previous service, which
is only true if no other service has the case. `serve --case`, **Open** on the start
page (HTTP 409), and the receiver's automatic opening therefore refuse a case that
another `thorlens` process has open, with `case demo is already open by another THOR
Lens process`. Nothing has been opened or changed. Close the case in the other
service, or stop that process, and open it again. Choosing another `--port` does not
help, because the case is what is held. A crash or `kill -9` leaves nothing to clean
up: the operating system releases the lock with the process.

The lock is a safeguard, not a condition for opening a case. If the case directory is on
a file system that cannot take it (for example a FAT or exFAT volume on Linux that rejects
`chmod`, or a network share without a lock manager), THOR Lens logs `Could not take the
case lock` and opens the case without the protection; a second THOR Lens process that
opens the same case is then not detected.

`--mcp-stdio` does not take the lock. It opens the case for MCP queries and annotations
only and never reconciles agent runs, so an MCP client can use it beside a service
that has the same case open.

### The browser still shows an older UI

The production web interface is embedded in the `thorlens` executable. Replacing
the executable with `make build` does not update a server process that is already
running. Stop the existing process, start the newly built `./thorlens serve`
again, and reload the browser tab. Use a hard refresh if the tab still displays
the previous interface.

### The browser says the binary was built without its web interface

The binary was built without a web UI build, for example with `go build` or
`go install`, and serves a placeholder page instead; it logs the same warning
when it starts. Run `make build` in a checkout of the repository and start the
new `./thorlens serve`. `make build-backend` alone embeds only a web UI that an
earlier `make build` or `make build-frontend` produced.

### Import rejects a JSON file

THOR Lens expects newline-delimited JSON objects, one record per line, not a
single pretty-printed JSON object or a JSON array. A file whose first non-blank
line is `{` alone or opens an array (`[`, `[{`, `[]`) fails the import with
`detect format for <file>: unsupported JSON document format: expected
newline-delimited JSON objects`, also when other files are imported with it.
Convert an array of records first, for example with
`jq -c '.[]' in.json > out.jsonl`.

### Import fails with `no THOR records found`

No line of the selected files is a THOR audit trail or THOR JSON log record,
for example a THOR text log, an HTML report, or a CSV export. The error lists
each file with its number of lines and the detected format. Import the JSON or
JSONL output of THOR instead.

### Import rejects a THOR JSON log v1

`detect format for <file>: THOR JSON log v1 is not supported: write JSON log v2
with THOR 10 (--jsonfile --jsonv2) or scan with THOR 11` means that the file is
a THOR 10 JSON log in the flat v1 schema: its records name `"log_version":"v1.0.0"`
or no `log_version` at all. The import fails also when other files are imported
with it. Scan again with THOR 10 and `--jsonfile --jsonv2`, or with THOR 11,
and import that log; see [Supported log formats](#supported-log-formats). A v1
record between the records of a v2 or v3 log does not fail the import: it is
kept as an unparsed record and listed in the import diagnostics.

### Import rejects a UTF-16 file

THOR Lens reads UTF-8 only. A file that starts with a UTF-16 byte order mark is
rejected with `UTF-16 input is not supported; convert to UTF-8`. Windows
PowerShell writes such files when it redirects output with `>`. Convert the file
first, for example with `iconv -f UTF-16 -t UTF-8 in.jsonl > out.jsonl`.

### Import rejects binary input

`detect format for <file>: binary input is not supported: ...` means that the
first 8 KiB of the file, after Gzip or Zstandard decoding, hold NUL bytes inside
a line, which a THOR log never does. When the message names an archive or compression
format, such as `the content is a ZIP archive`, unpack the THOR log and import
the log itself; `.tar.gz` collections are archives too. Otherwise the file is
not text, or it is UTF-16 or UTF-32 text without a byte order mark: convert it,
for example with `iconv -f UTF-16LE -t UTF-8 in.jsonl > out.jsonl`.

### Import rejects a pipe or device

`import --log` fails with `<path> is not a regular file (pipes and devices are not supported)`
for a named pipe, `/dev/stdin`, `<(...)`, a device, or a directory. Write the
data to a file first, for example `some-command > audit.jsonl`, and import that
file.

### Import is slow

Increase worker count:

```bash
./thorlens import --log ./audit.jsonl --case demo --workers 8
```

### A diagnostic or an error says `internal error`

THOR Lens hit a panic, a bug in its own code, and kept it to the work that hit
it, so that one record cannot stop the service. A record whose parse panics,
in a file import or among received records, is kept as an unparsed record with
an `internal_error` import diagnostic, and the import or projection goes on; a
received frame whose record parse panics is kept as a receiver diagnostic. A
panic while an import reads a file or writes its events fails that import with
`internal error (details in the log)`, a panic in a browser import fails its
job, a panic on a receiver connection closes that connection and counts a
transport error, and a panic in the live projection makes it retry after a
delay that grows from one second to one minute. The panic value and its stack
are in the service log, at most ten parse panics a minute, and not in the
case. A restart does not parse such a record again: its unparsed record stays
in its live batch, and receiver diagnostics are never parsed as records.
Please report the log entry, with the record if you can share it.

### A case does not open after its annotations database could not be upgraded

`annotations.sqlite` records its schema version. When a newer THOR Lens opens a
case written by an older one, it upgrades the file in one transaction before the
case opens. If the upgrade fails, the case does not open and the message names
the cause, for example `upgrade annotations schema: database is locked` while
another program writes to the file, or `attempt to write a readonly database`.
The file is left as it was. Fix the cause and open the case again. A read-only
`annotations.sqlite` makes SQLite create its `-wal` and `-shm` files read-only
too, so make all three writable. A case on read-only storage whose annotations
already have the current schema still opens for viewing, with
`Opened a read-only annotations.sqlite without recording its schema version` in
the log; changes to its annotations fail, and the next opening with write
access records the version. So does a case on read-only storage at schema
version 1, which version 2 extends only to record an analyst's confirmed
verdict; the log then says
`Opened a read-only annotations.sqlite without upgrading its schema`.

A THOR Lens build refuses a case whose annotations a newer build wrote, with
`annotations.sqlite has schema version N, but this THOR Lens build supports
versions 0 to M`, and changes nothing: the newer schema may hold data this build
would lose. Open the case with the newer build. Schema version 2 (confirmed
verdicts) is written the first time a build with it opens a case, so builds
before it refuse that case afterwards.

### Tags and comments are missing after `import --replace`

The previous case, including its tags, comments, and bookmarks, is kept in a
hidden `.replaced-<name>-<UTC time>` directory next to the new case, and the
import summary prints its path. [Replacing a case](#replacing-a-case) describes
how to copy the notes into the new case and how to delete the old directory.
With `--discard-previous` the previous case is deleted instead.

### import --replace says the case is open

`thorlens import --replace` stops before it imports anything with `case <path>
is open in another THOR Lens process` when a `thorlens serve` has the case open,
or with `case <path> is open in an MCP stdio session (thorlens serve
--mcp-stdio)` when an MCP client has started a stdio session on it. Close the
case in the web interface or stop that service, or end the session (for most
clients, quit the client or turn the server off in its settings), and run the
import again. Each stdio session holds a shared lock, `.thorlens.shared.lock`
in the case directory, until it exits; the file itself stays and is harmless.

### import says the path is not a THOR Lens case

`thorlens import` stops before it imports anything with `<path> already exists
and is not a THOR Lens case (<reason>); choose another case name, or move it
away yourself`. Something other than a case has the case's name in the cases
directory: a folder without `meta.json` (`it has no meta.json file`) or without
an `events` folder (`it has no events folder`), a file (`it is not a folder`), or
a link (`it is a link`). `--replace` and `--discard-previous` never move or
delete it. Check what it is, then import under another case name, or move or
delete it yourself and run the import again.

### Hidden directories in the cases directory use disk space

Imports, browser uploads, and case deletions work in hidden directories next to
the cases: `.uploads/upload-*`, `.<name>.import-*`, and `.thorlens-removing-*`.
Each is deleted when its work finishes or fails. Ctrl-C or `SIGTERM` stops a
`thorlens import` and deletes its `.<name>.import-*` directory; a second signal
exits at once and leaves it. Stopping `thorlens serve` with Ctrl-C or `SIGTERM`
ends a browser upload and deletes it. It also cancels a browser import that is
still running: the log reports `Browser import interrupted by shutdown`, the
import deletes its `.<name>.import-*` directory and its upload, and no case is
created. The stop waits 2 seconds for this. An import that is still writing or
syncing a large file by then ends with the process, and its `.<name>.import-*`
directory stays. An import that has started to move its finished case into place
is not undone: the case is complete and listed after the next start. A crash or
`kill -9` can leave all three.

`thorlens serve` deletes these directories when it starts, once nothing has
written to them for 24 hours. It waits that long because another THOR Lens
service or a `thorlens import` may be using the same cases directory. An import
or upload that is still running holds a lock in its directory,
`.thorlens-staging.lock`, and `thorlens serve` keeps a directory whose lock is
held however old it is, so an import on a computer that slept for days keeps
its directory. The kernel releases the lock when the import ends, however it
ends, so this never keeps a leftover directory. Directories of imports by
earlier versions, and directories on file systems that cannot lock files, have
no held lock and are deleted by their age alone. To free the space sooner, stop
every THOR Lens process that uses the cases directory and delete them. Do not
delete `.replaced-<name>-<UTC time>` directories this way: they are cases kept
by `import --replace`.

### Newly received records are not ready for analysis

The **Network receiver** tab shows this, and `GET /api/ingest` reports
`projection_status: "retrying"`, when Lens cannot add received records to the
case, for example because the disk is full or the case directory is not
writable. The records stay in the receive session. Lens retries after 250
milliseconds, then waits twice as long after each failure, up to 30 seconds;
`projection_failures` counts the failures and `projection_retry_at` gives the
next attempt. The service log names the cause. Once it is fixed, the next retry
catches up, within 30 seconds; queries keep working meanwhile.

### The receiver shows Receiving paused

The receive session reached `--ingest-max-session-mib`, the disk of the cases
directory has less than `--ingest-min-free-mib` free, or a write found the disk
full; `GET /api/ingest` names the cause in `session.limits.pause_reason`.
Senders stay connected and their records wait. Free disk space, or remove
received scans the case does not need, and receiving resumes by itself. To
change a limit, restart the service with a different value. See
[Limits on what senders store](docs/network-ingestion.md#limits-on-what-senders-store).

### An agent run does not start: 429 or "agent runs are active"

At most `--max-agent-runs` runs (default 4) may be active at once, paused and
stopping runs included. Wait for one to end, or stop one, and start again; a
batch needs a free place for each of its scenarios. Restart `thorlens serve`
with a larger `--max-agent-runs` to allow more parallel runs.

### An agent run fails at once with "the model provider cannot serve this run"

The provider refused the run's first model call (`HTTP 401`: the API key,
`HTTP 403`: the key's access to the model, `HTTP 404` or an unknown model: the
model name or base URL), or failed five calls in a row (`HTTP 402` for missing
credit, `429`, `5xx`, or no answer). The run's error names the status and the
provider's message. Fix the agent configuration (Agent Management, Configure
LLM) or the provider account, then start the run again.

### MCP client cannot connect

Check the configured endpoint:

- HTTP transport should use `http://127.0.0.1:8080/mcp`.
- A client on another system cannot connect directly to the loopback endpoint.
  Open the **Connect AI** SSH guide or create the tunnel described under
  [Remote access through SSH](#remote-access-through-ssh), then use the tunneled
  local endpoint on the client system.
- Keep the SSH session running and check that its local forwarding port is not
  already occupied. `ExitOnForwardFailure=yes` makes a failed forward explicit.
- A client that only speaks the legacy SSE transport needs `serve --mcp-legacy-sse`;
  it then connects to `GET /mcp/sse` and sends to `POST /mcp/message?sessionId=...`.
  Without the flag those routes answer `404` with a message that names it.
- Stdio mode requires a valid binary path and case path.

### An API or MCP request answers 403 or 415

THOR Lens refuses the requests that a web page could send by itself; see
[Request checks](#request-checks). A script sends `X-THOR-Lens-Request: 1`
with every `/api` request that changes something, and
`Content-Type: application/json` with its body. A `403` that names
`127.0.0.1, localhost or [::1]` means that the request reached THOR Lens under
another host name, for example through a reverse proxy or a hosts-file alias:
connect through `127.0.0.1` or `localhost`, directly or through an SSH tunnel.
A page on another origin, another local port included, cannot call the API or
MCP.

## License

See [LICENSE](LICENSE) for details.
