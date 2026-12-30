# THOR Lens

THOR Lens is a local forensic timeline and investigation workspace for THOR
logs. It imports or receives THOR evidence, shows it in a fast web interface,
and keeps analyst decisions and AI work apart from the immutable evidence.

> [!NOTE]
> New here? Start with the [Quick Start](#quick-start). The focused guides are
> listed under [Documentation](#documentation).

## At a Glance

| Area | What THOR Lens does |
|---|---|
| Input | THOR 11 audit trails and THOR JSON logs v3 and v2, plain or compressed with Gzip or Zstandard; one file, several files or a directory ([formats](#supported-log-formats)) |
| Network receiver | Receives THOR JSON logs v3 and v2 over TCP or TLS and tracks every host and scan as receiving, complete, partial or unknown, with THOR's reported errors kept apart |
| Timeline | One source record becomes one event per timestamp; untimed records and outliers are counted separately |
| Storage | Evidence in partitioned Parquet, queried with DuckDB; analyst work, AI assessments and agent runs in SQLite, per case |
| Review | Timeline, Case view with four assessment-aware lanes, System view, Rules view, keyboard navigation, CSV and HTML exports |
| AI | Built-in agents run YAML scenarios and store verdicts (`malicious`, `suspicious`, `benign`, `unknown`) with confidence, evidence and full run, model and schema provenance |
| MCP | AI clients such as Claude Code and Codex query and annotate the open case; the web interface shows copy-ready setup, also through an SSH tunnel |

## Two Modes

THOR Lens is one program with two modes. The mode is not a setting: it
follows from the options of `thorlens serve`.

![Workstation or service, THOR Lens at a glance: the two modes compared by typical use, start, evidence, who reaches them, sign-in, AI clients, start page and what only each has, above what both share](images/modes-compared.svg)

| | Workstation | Service |
|---|---|---|
| For | An analyst who examines THOR logs on their own system | A team or AI agents that work on the scans of many systems |
| Start | `./thorlens serve` | The [container image](#container-image), or `./thorlens serve --ingest-listen 0.0.0.0:9443 --bind-address 0.0.0.0` |
| Evidence comes from | Files, imported in the browser or with `thorlens import` | THOR scans that send their log to the [network receiver](#network-ingestion); files as well |
| Web interface and MCP | On `127.0.0.1`, without a login | On the network, with the [access token](#serving-on-a-network); on `127.0.0.1` when only the receiver is on |
| Main interface | The web interface | MCP for AI clients; the web interface shows the receiver and the case |
| Color in the interface | Blue | Green |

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

### How the mode is decided and shown

- **Rule.** A service has the network receiver on (`--ingest-listen`) or a web
  interface beyond loopback (`--bind-address`). Anything else is a
  workstation. Both run the same code, from the importer to the MCP tools.
- **Receiver on loopback.** `--ingest-listen` with the web interface on
  `127.0.0.1` is a service without an access token: only its own system
  reaches the web interface and MCP. Earlier versions called it a workstation.
- **Start output.** The first line says `workstation mode` or `service mode`
  and who reaches the web interface.
- **Toolbar.** Every view shows the mode's icon in the mode's color.
- **Start page.** A sidebar lists the tasks (a service: receiver and
  **Connect AI** first; a workstation: the importer), the mode, who reaches
  it, whether it asks for the token and how evidence arrives. **About this
  mode** explains it. The status bar shows where THOR sends scans and where AI
  clients connect.
- **Address.** A service's address (`http://<host>:8080/`) shows the start
  page, also while a case is open; **Return to active analysis** opens the
  case. A workstation with an open case shows the case. A link inside a case
  stays in the case in both modes.
- **API.** `GET /api/app-state` reports the mode as `operating_mode`. Its
  `mode` field is something else: `ready` with an open case, `setup` without.
- **Imports.** A workstation has no receiver. A service imports files too, so
  a case can hold received scans and imported logs side by side.

## Demo Video

Both modes in 10:43 minutes, with captions and no sound, in THOR Lens 0.10.

https://github.com/user-attachments/assets/44ce648d-aab6-4c35-a3b7-8369417e502f

- **Service.** The start page, Operations with its sections, the MCP setup,
  and the live view while ten hosts send their scans.
- **Workstation.** An import of the
  [approved shared audit trail](testdata/audit/README.md#the-approved-shared-audit-trail),
  the Timeline and the System view, muting a noisy rule (PE-Sieve), an analyst
  comment, an AI investigation and the exports. It ends in the Case view.

The ten hosts of the service part, their systems and findings are invented.

## Screenshots

| | |
|---|---|
| ![THOR Lens timeline explorer: the histogram of a case above its table of events](images/timeline-explorer.png) **Timeline explorer** | ![THOR Lens Case review: events with an analyst's verdicts, comments and tags](images/case-review.png) **Assessment-aware Case review** |
| ![THOR Lens service start page: the mode, the open case, and where THOR and AI clients connect](images/service-start.png) **Service start page** | ![THOR Lens network receiver: received scans with their module progress, among them a complete scan, running scans and a Thunderstorm service with a collection](images/network-receiver.png) **Network receiver** |
| ![THOR Lens scan details: below the row of a received scan, the system it ran on and how THOR was started](images/scan-details.png) **System and scan details** | ![THOR Lens live view: the service in the middle and the hosts that send scans around it, sending, quiet, without data, stopped after an error and complete](images/live-view.png) **Live view** |

The timeline and the Case review show the
[approved shared audit trail](testdata/audit/README.md#the-approved-shared-audit-trail).
The hosts of the four service pictures, their systems and findings are
invented.

## Install and Upgrade

The [releases](https://github.com/Nextron-Labs/thor-lens/releases) have an
archive for Linux amd64, Windows amd64 and macOS arm64. To build THOR Lens
yourself, go on with [Before You Start](#before-you-start).

### Install a release

1. **Download** the archive for your platform and `SHA256SUMS`, and check the
   archive (`shasum -a 256` instead of `sha256sum` on macOS):

   ```bash
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   On Windows, compare the output of `Get-FileHash <archive>` with the file.
2. **Unpack** it. Each version gets a folder of its own, such as
   `thorlens_0.13.0_linux_amd64`.
3. **Start** it in that folder, with a data directory outside of it:

   ```bash
   ./thorlens serve --data-dir ~/thorlens-data
   ```

The data directory holds the cases, scenarios and AI settings. Without
`--data-dir` they go into the folder you start THOR Lens in, and the next
version, in its own folder, does not see them. `thorlens import` takes
`--cases-dir ~/thorlens-data/cases` instead.

**macOS** blocks a downloaded program that is not signed and notarized. The
release notes say whether the binaries are signed. If they are not, check the
archive as above and then allow the unpacked folder:

```bash
xattr -dr com.apple.quarantine thorlens_0.13.0_darwin_arm64
```

### Upgrade

Read **Before upgrading** in the release notes, stop THOR Lens (`Ctrl+C`), and
[back up](docs/operations.md#backup-and-restore) the cases that matter. Then:

| Installed as | Upgrade |
|---|---|
| Release, with `--data-dir` | Unpack the new version and start it with the same `--data-dir` |
| Release, without `--data-dir` | Unpack the new version and start it with `--data-dir <old folder>`, or move the data out first (below). A new version that has no cases and finds some in a `thorlens_…` folder next to its own shows this command at start and on the start page |
| Checkout | `git pull`, `make build` and start again. The cases stay in `./cases` |
| Container | `git pull`, build the image, replace the container and keep the volume (below) |

To move the data out of an old release folder, once:

```bash
mkdir ~/thorlens-data
mv thorlens_0.10.0_linux_amd64/cases ~/thorlens-data/
mv thorlens_0.10.0_linux_amd64/config ~/thorlens-data/   # AI settings, if there are any
```

Move `scenarios/` too if you edited or added scenarios. Otherwise leave it:
THOR Lens writes the built-in ones of its version, but never replaces a file
that is there.

A container is replaced with the options it was started with; the cases and the
access token are in the volume:

```bash
docker build -t thor-lens .
docker stop thor-lens && docker rm thor-lens
docker run -d --name thor-lens -p 8080:8080 -p 9443:9443 -v thor-lens-data:/data thor-lens
```

**Going back.** A newer version may upgrade the annotations of a case when it
opens it, and older versions refuse the case afterwards. THOR Lens keeps a copy
of the annotations in the case directory first; see
[Upgrade and downgrade](docs/operations.md#upgrade-and-downgrade).

## Before You Start

| Requirement | Detail |
|---|---|
| Go | 1.26 or later. `go.mod` pins the `go1.26.12` toolchain; an older Go 1.26 downloads it on first use |
| C compiler | gcc or clang; MinGW-w64 gcc on Windows. DuckDB and SQLite are linked through cgo |
| Node.js | `^20.19.0` or `>=22.12.0` for the build (Vite 8). The frontend unit tests need `^22.13.0`, `^24.0.0` or `>=26.0.0` |
| npm | The version bundled with that Node.js |
| Make | Optional, but every common workflow uses it |

<details>
<summary>Install the toolchain</summary>

```bash
# macOS
brew install go node
xcode-select --install

# Ubuntu/Debian
sudo apt update
sudo apt install golang-go nodejs npm build-essential
```

On Windows, put a MinGW-w64 gcc on the `PATH`, for example MSYS2's
`mingw-w64-ucrt-x86_64-gcc`.

</details>

## Quick Start

1. **Build.**

   ```bash
   git clone https://github.com/Nextron-Labs/thor-lens.git
   cd thor-lens
   make build
   ```

2. **Start.** Run `./thorlens serve` and open
   [http://127.0.0.1:8080](http://127.0.0.1:8080).
3. **Import.** Select one or more THOR logs, check the suggested case name and
   start the import. All files form one case, so several hosts can be reviewed
   together. The case is saved below `./cases/`, and its timeline opens once
   every file has been imported.
4. **Close or switch.** The case-name menu in the header offers **Close
   case…** (back to the start page; nothing is deleted) and **Switch case…**.
   The start page reopens or deletes saved cases; see
   [Managing cases](#managing-cases).

From the command line, for scripts and batch work:

```bash
./thorlens import --log ~/Downloads/thor_audit_2024-01-15.jsonl --case investigation1
./thorlens serve --case ./cases/investigation1
```

| Exit code | Meaning |
|---|---|
| `0` | Success |
| `1` | The command failed, for example on a missing log file, an existing case or an interrupted import. One `Error: ...` line goes to stderr |
| `2` | A mistake in the command line: an unknown command or flag, a missing or invalid value, an invalid combination of flags, or an argument that is not a flag. The usage follows for an unknown command or flag, a value of the wrong type, a missing required flag and an unexpected argument |

<details>
<summary>Build notes: what <code>make build</code> produces, and why <code>go install</code> does not work</summary>

- `make build` builds the web UI into `internal/server/static/dist/`, which
  Git ignores, and embeds it into `./thorlens`.
- `make build-agents` builds the standalone agent CLI `./thorlens-agents`.
- A plain `go build ./cmd/thorlens` or `go install ./cmd/thorlens` in the clone
  needs no Node.js. That binary serves a page at `/` saying it was built
  without its web interface and logs a warning; the HTTP API and MCP work.
- The module path `github.com/NextronSystems/thor-lens` is not the repository
  address `github.com/Nextron-Labs/thor-lens`, so build from a clone:
  - `go install github.com/Nextron-Labs/thor-lens/cmd/thorlens@latest` fails,
    because the module declares the other path.
  - `go install github.com/NextronSystems/thor-lens/cmd/thorlens@latest` works
    only with read access to the private repository and
    `GOPRIVATE=github.com/NextronSystems/thor-lens`. It downloads the whole
    module, the 65 MB test log in `testdata/audit/` included, and builds the
    binary without its web interface.

</details>

## Supported Log Formats

THOR Lens reads newline-delimited JSON written by THOR, plain or compressed
with Gzip (`.gz`) or Zstandard (`.zst`, `.zstd`). It detects the format from
the content.

| Format | How THOR produces it | File import | Network receiver |
|---|---|---|---|
| THOR 11 audit trail | THOR 11 with `--audit-trail`; default name `<hostname>_thor_audit_<time>.jsonl.zst` | **Supported**: full timeline from the timestamps of every object | Not supported: THOR writes it to a file only |
| THOR JSON log v3 | THOR 11 default output, `<hostname>_thor_<time>.jsonl`; sent with `--remote-log <host>:<port>:JSON:TCP` | **Supported**: full timeline from the timestamps of the assessed objects | **Supported** (`JSON` and `SYSLOGJSON`, over `TCP` or `TCPTLS`) |
| THOR JSON log v2 | THOR 10 with `--jsonfile --jsonv2`; sent with `--syslog <host>:<port>:JSON:TCP --jsonv2` | **Supported with limits** (below) | **Supported with the same limits** (`JSON` and `SYSLOGJSON`, over `TCP` or `TCPTLS`) |
| THOR JSON log v1 | THOR 10 with `--jsonfile` alone; the default JSON schema of THOR 10 | **Not supported** | Not supported |
| THOR 10 audit trail | THOR 10 with `--audit-trail` (experimental, another schema) | Not supported | Not supported |
| THOR text log | THOR 10 default output (`.txt`); THOR 11 with `--text` | Not supported | Not supported |
| Syslog in `DEFAULT`, `CEF` or `SYSLOGKV` format, or over UDP | `--syslog` (THOR 10) or `--remote-log` (THOR 11) with one of these formats | — | Not supported |
| HTML report, hash list and statistics CSV | Written next to the logs by THOR 10 and THOR 11 | Not supported | Not supported |

**Limits of JSON log v2**, the format to use with THOR 10. Lens reads its
records as scan output, not as a forensic timeline:

- Every record is one event at the time THOR logged it (`LOGGED`). The
  timestamps of the assessed file, process or registry key do not position it.
- The object type is the THOR module, such as `Filescan` or `ProcessCheck`, so
  views and MCP tools that select `file`, `process` or `registry` objects do
  not find these events.
- A file import does not track v2 scans for completion, so population analysis
  has no denominator for them. The network receiver does: it compares THOR's
  totals in the `Thor Scan finished` record with the records it received.
- Search, scores, levels, hostnames, scan IDs and reasons work as for v3.
- Tested with v2 logs that THOR 11 wrote in its legacy formats, not with logs
  of a THOR 10 installation.

**JSON log v1** stores a finding's object and reasons as numbered top-level
fields (`file`, `md5`, `reason_1`, `subscore_1`, …), which Lens does not map. A
record without `log_version` and without the v3 `meta` envelope counts as v1.
An import that includes a v1 file fails and names the file
([fix](#troubleshooting)).

**THOR Thunderstorm.** The receiver also takes the log of a Thunderstorm
service, in either JSON version. It lists the findings of each submitting host
as a Thunderstorm collection, which is not a scan of that host; see
[THOR Thunderstorm](docs/network-ingestion.md#thor-thunderstorm).

## Importing Logs

The importer detects the [supported formats](#supported-log-formats) by
itself. Browser imports work the same way; see
[Browser imports](#browser-imports).

```bash
# One file
./thorlens import --log ~/Downloads/thor_audit_2024-01-15.jsonl --case investigation1

# Multiple files in one cross-host case
./thorlens import --log ./host1.json --log ./host2.json --case campaign

# All supported files directly in a directory
./thorlens import --log-dir ./scan-outputs --case campaign

# Gzipped input and more workers
./thorlens import --log ./audit.jsonl.gz --case investigation1 --workers 8

# A Zstandard-compressed THOR v11 audit trail
./thorlens import --log ./audit.jsonl.zst --case investigation1

# Zone-less log-line timestamps in the evidence host's timezone
./thorlens import --log ./audit.jsonl.gz --case investigation1 --log-timezone Europe/Berlin

# Replace an existing case; the previous one stays as ./cases/.replaced-investigation1-<UTC time>
./thorlens import --log ./audit.jsonl --case investigation1 --replace

# Replace it and delete the previous case, including its tags and comments
./thorlens import --log ./audit.jsonl --case investigation1 --replace --discard-previous
```

### Import options

| Option | Description |
|---|---|
| `--log`, `-l` | A THOR log file. Repeat `--log` for each file. A comma is part of the path: `--log a.jsonl,b.jsonl` names one file |
| `--log-dir` | Import every supported file directly in this directory (not recursive) |
| `--case`, `-c` | Case name, required. A name, not a path: the case is created as `<cases-dir>/<name>/`. See [Case names](#case-names) |
| `--cases-dir` | Where the case is created. Default: `./cases` |
| `--workers`, `-w` | Parallel workers, `1` to `64`. Default: `4` |
| `--replace` | Replace an existing case after the staged import succeeds. The previous case is kept; see [Replacing a case](#replacing-a-case) |
| `--discard-previous` | With `--replace`: delete the previous case once the new one is published |
| `--log-timezone` | Timezone for log-line timestamps without an offset: an IANA name such as `Europe/Berlin`, or `Local`. Default: `Local` |

### Case names

A case name must be a valid Windows folder name, so that a case folder can
move to any system. The same rules apply to browser imports and to a new
`--ingest-case`.

- No `< > : " | ? *`, no trailing period, and no device name such as `CON`,
  `NUL`, `COM1` or `LPT1`, also with an extension.
- No `[` or `]`: the query engine reads a case's evidence through a file
  pattern.
- No `=`: the query engine reads every folder named `key=value` in the case
  path as a column. A case path with such a folder whose key names an evidence
  column or `month`, also above the cases directory, is refused with an error
  that names the folder. Other folders, such as `client=acme`, are fine.
- Existing cases with such names are still listed, opened and replaced, and
  read only their own evidence.

### How an import runs

- **Staged.** The import writes into a hidden staging directory and publishes
  the case only after every file is written and synced to disk. A failed
  import creates no case.
- **Interrupted.** Ctrl-C or `SIGTERM` stops it, deletes the staging
  directory, creates no case and leaves a case that `--replace` would replace
  as it was. A second Ctrl-C or `SIGTERM` exits at once and leaves the staging
  directory ([cleanup](#hidden-directories-in-the-cases-directory-use-disk-space)).
- **Regular files only.** Every input is opened twice, once to detect its
  format and once to import it. Named pipes, `/dev/stdin`, process
  substitution such as `<(...)` and devices are refused.
- **`--log-dir`** takes `.jsonl`, `.json` and `.log` files and their `.gz`,
  `.zst` and `.zstd` copies. When a plain file and compressed copies share a
  name, the plain file is imported; with compressed copies only, the first
  one, once.
- **Memory.** Events are written to Parquet one month at a time, in row groups
  of at most 10,000 rows or about 64 MiB of text. When the unwritten months
  hold about 256 MiB together, the largest is written out, so wide records or
  dates over many months need no more memory than that. The scan evidence in
  `meta.json` is counted while the lines are read.

### Unusual input

| Input | What happens |
|---|---|
| Compressed data under any name | Recognized by its signature, not its name: a Gzip file named `.jsonl` or a Zstandard file named `.gz` imports normally |
| A `.gz`, `.zst` or `.zstd` name without compressed content | Refused: `the name ends in .gz, but the content is not Gzip data`. Rename it if it is plain text |
| Gzip with several members, or zero bytes after the last member | Read normally; the zero bytes, which tape and block-device copies add, are ignored |
| Other data after the last Gzip member, or a truncated file | The import fails with the file and line, such as `read audit.jsonl.gz line 1037: gzip data is truncated: unexpected EOF` |
| UTF-16 byte order mark (PowerShell `>` redirect) | Refused; convert the file to UTF-8 first |
| UTF-8 byte order mark (Notepad, `Out-File`) | Ignored |
| Empty or whitespace-only lines | Skipped and reported as blank lines (`blank_lines` in `meta.json`). They still count in the line numbers, so `source_line` matches the file. Input with blank lines only fails with `no input records found` |
| A line that is not a THOR record | Kept as an unparsed record. If no line of the whole import is a THOR record, the import fails with `no THOR records found` and publishes nothing |
| Binary data: a NUL byte inside a line within the first 8 KiB, after decompression (ZIP, TAR, 7-Zip, XZ, Bzip2, executables, UTF-16 or UTF-32 without byte order mark) | The import fails with `binary input is not supported` and the file, also next to other files. NUL bytes at the start or end of a line (block padding, torn writes) are not binary; a NUL further on makes only its line unparsed |
| Other bytes that are not valid UTF-8 | Stored as U+FFFD in every text column, `raw_record` included; `source_file` and `source_line` still identify the record |
| A line longer than 64 MiB | Not loaded. Stored as one unparsed record with the SHA-256 of the line and its first and last 1 KiB, and an `oversize_line` diagnostic with its length. The other lines keep their line numbers and event IDs |
| A record with more than 64 timestamps | Keeps the rows of its first 64, in time order, with a `row_limit` diagnostic; `raw_record` still holds every time. Real THOR logs have at most 8. Received cases apply the same limit |
| A JSON array or a pretty-printed JSON document | Refused; see [Troubleshooting](#troubleshooting) |

### Timestamps

A record becomes one timeline row per time it names, and every row carries the
whole raw record.

| Source | Timeline time | Observation time (`observed_at`) |
|---|---|---|
| JSON log v3 | The schema-defined subject timestamps (occurrence, artifact and scheduled times), through an explicit `subject.type` mapping | `meta.time`. Never taken as proof that the object changed at scan time |
| Audit trail record | The record's `timestamps`. A `THOR audit record` envelope without other timestamps is read through the v3 subject mapping; legacy records without the `type` field fall back to any timestamp-like field | `timestamps.OBSERVED`: when THOR assessed the object, not when the activity happened |
| Audit trail message (`THOR audit message`) | None | Its `time`. The structured `Init` record sets hostname and scan ID for the later records of the file; messages before it stay unattributed. A newer `log_version` does not change the format |
| `log line` objects of the audit trail | Common timestamp prefixes and Apache/nginx access-log times, as time kind `LOG_TIME_EXTRACTED`. THOR's own and structured times win | None |
| JSON log v2 | `LOGGED` only | None |

- **Untimed.** An assessment without a usable timeline time stays searchable
  as `UNTIMED`; with an `observed_at` it shows as **Observed only**. `THOR
  message` records are kept apart as observation-only scan activity. The API
  fields `untimed_rows` and `fully_untimed_rows` count missing *timeline* time.
- **Never timeline time.** Compiler headers, link targets, certificate and
  other payload dates, and zero or sentinel values. Epoch and zero values in
  the new audit envelope stay off the timeline; the record is kept. An epoch
  date can be deliberate in archive metadata, so it alone does not prove a
  missing time.
- **THOR's unset times** are dropped in every format, legacy audit records
  included: the Windows time `2185-07-21T23:34:33.709551616Z`, the OLE date
  `1899-12-30T00:00:00Z` (a scheduled task without a next run), and the DOS
  date `1979-11-30T00:00:00Z` of an archive member, also in local time
  (`1979-11-30T00:00:00+01:00` for a CAB member). The earliest DOS date,
  `1980-01-01T00:00:00Z`, stays: archivers write it on purpose.
- **Out of range.** An observation time outside 1677-09-22 to 2262-04-11 UTC
  cannot be stored. It is left out of `observed_at` with an
  `invalid_timestamp` diagnostic; the rest of the record is imported.
- **Zone-less log-line times** use `--log-timezone`. Explicit offsets win,
  also after one space (`2026-07-20 11:41:18 +0200`), and known UTC log
  formats are read as UTC. `meta.json` keeps `log_timezone` and adds
  `log_timezone_resolved`: the IANA name (for `Local`, the importing machine's
  zone), or the offsets such as `UTC+01:00/UTC+02:00` for a zone without a
  name, as on Windows.
- **Daylight saving time.** A zone-less time in the skipped or the repeated
  hour takes the offset in effect before the change, as RFC 5545 does. In
  `Europe/Berlin` the skipped `2026-03-29 02:30` becomes `01:30Z`, and the
  repeated `2026-10-25 02:30` its first occurrence, `00:30Z`, so lines from the
  second pass sort an hour early. Such a record gets an `ambiguous_local_time`
  diagnostic and counts as imported with warnings, but does not lower the
  health of a THOR v3 scan.

<details>
<summary>Legacy audit records from hosts that are not on UTC</summary>

The `timestamps` of a legacy audit record can hold the local wall clock marked
`Z`, while the object states the same time with its real offset:
`"LASTRUN":"2026-06-02T18:24:07Z"` next to
`"last_run":"2026-06-02T18:24:07-07:00"`. The importer compares each such time
with the object field that holds it:

| Envelope time | Result |
|---|---|
| The field's wall clock | The row moves to the instant the field states (`2026-06-03T01:24:07Z`), to the second as in the envelope; `raw_record` keeps both |
| The field's instant | No change |
| No such field, or the field shows another time | No change: nothing proves it wrong |

`meta.json` reports `legacy_envelope_times_moved` and, for the same input
files, `legacy_envelope_times_unchecked`; a file with no moved time adds to
neither, and a live case does not count them. The offset is never guessed, and
`--log-timezone` plays no part.

</details>

### Scores

- **Standard JSON logs** keep THOR's `score` as logged.
- **Audit records** carry no total score. Lens derives it from the reason
  scores, sorted in descending order, with THOR's documented formula
  `100 * (1 - (1 - s0/100/2^0) * (1 - s1/100/2^1) * ...)`. For a THOR 11 scan
  written both as an audit trail and as a standard log, this reproduces THOR's
  score for every assessment with reasons.
- **Zero or negative reason scores**, such as THOR's false-positive filters,
  are left out because THOR does not document how it combines them. Such a
  record can show a higher score than THOR reports.
- **Audit Report counts** are kept, but cannot prove complete coverage: the
  audit includes objects outside the standard finding counts.

### Replacing a case

`import` refuses a case name that already exists. With `--replace` it imports
into a private staging directory and swaps the result in only when every
write has succeeded. A failed import leaves the existing case as it was.

| Situation | What happens |
|---|---|
| The path is not a THOR Lens case: no `meta.json` file or no `events` folder, a file, or a link | Refused before anything is imported, with or without the flags; nothing is touched ([fix](#import-says-the-path-is-not-a-thor-lens-case)) |
| The case's `meta.json` is damaged | It can still be replaced |
| A THOR Lens service or an MCP stdio session (`thorlens serve --mcp-stdio`) has the case open | Refused before anything is imported ([fix](#import---replace-says-the-case-is-open)). Stdio sessions of earlier versions take no lock and are not detected |
| Something opens the case during the import | The import holds the case locks. A service reports that the case is open in another THOR Lens process; a starting stdio session stops with `case <name> is being replaced by thorlens import --replace` |
| Windows | Windows cannot rename a folder with an open file, so the import releases the locks right before it renames the old case. A process that opens the case in that moment makes the rename and the import fail; the case stays as it was |
| Success | The old case is renamed, not copied, to `<cases-dir>/.replaced-<name>-<UTC time>` (with `-2` and so on if taken). The import summary prints the path |
| `--discard-previous` | The old case is deleted right after the new one is published, for scripts and CI. Its notes are gone |

The kept case holds everything the old one had: the Parquet events,
`meta.json`, `annotations.sqlite` (tags, comments, bookmarks, dispositions,
exclusion filters, AI assessments) and `agent_status.sqlite` (agent runs). The
start page neither lists nor deletes it, and it keeps all its disk space.

| Task | How |
|---|---|
| Open the old case | `./thorlens serve --case ./cases/.replaced-investigation1-20261022T101500Z` |
| Delete it | `rm -r ./cases/.replaced-investigation1-20261022T101500Z` |
| Carry its notes over | The steps below |

1. Stop `thorlens serve`.
2. If you already opened the new case, delete its own
   `./cases/investigation1/annotations.sqlite*` and `agent_status.sqlite*`.
   This discards anything you added since the replacement.
3. Copy every file that starts with a store's name. After an unclean shutdown
   the `-wal` file holds recent notes that the main file does not.

   ```bash
   cp ./cases/.replaced-investigation1-20261022T101500Z/annotations.sqlite* \
      ./cases/.replaced-investigation1-20261022T101500Z/agent_status.sqlite* \
      ./cases/investigation1/
   ```

Notes belong to event IDs. These stay the same when the same log files, with
the same names and content, are imported under the same case name (see
[Architecture](#architecture)). A record that a newer version imports
differently, for example with another timestamp, gets a new event ID.

## Starting the Web Interface

| Command | Result |
|---|---|
| `./thorlens serve` | The start page at `http://127.0.0.1:8080`: import logs, open saved cases |
| `./thorlens serve --case ./cases/investigation1` | Opens that case at once. For `serve`, `--case` is the case directory, not its name |
| `./thorlens serve --port 9090 --cases-dir ./investigations` | Another port and cases directory |
| `./thorlens info` | Prints the [start output](#start-output) again |

- **Loopback.** The web interface and MCP listen on `127.0.0.1` by default,
  because they read evidence and change annotations. From another system, use
  an [SSH tunnel](#remote-access-through-ssh) or
  [`--bind-address` with the access token](#serving-on-a-network). The network
  receiver is a separate listener and opens neither.
- **Data directory.** Cases, scenarios and the agent configuration live below
  the working directory, or below `--data-dir`. `serve` names that directory
  at start ([Operations](docs/operations.md#where-the-files-are)).
- **Environment.** Every option can also be set as `THORLENS_<OPTION>`, such
  as `THORLENS_PORT=9090` ([details](#container-image)).

### Start output

`serve` prints what to do next: where the web interface is, how a log gets
in, and how an AI client connects. A workstation without a case:

```text
==============================================================================
  THOR Lens 0.13 | workstation mode | this system only, no login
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

| Part | When it appears |
|---|---|
| Load a THOR log | No case is open. The `Shell` line uploads a log, imports it and opens the case in one request; replace the case name and the file, and keep `case_name` before `file` |
| The case | `--case` is given. MCP is ready at once |
| Cases of another THOR Lens folder | A workstation has no cases, and a release folder next to its data directory has some, as after an [upgrade](#upgrade). It names the folder and the command that starts THOR Lens with it |
| Send THOR scans here | The receiver is on: the THOR call for Linux, Windows and macOS, the destination case, the command that copies the received logs out, and a warning while the receiver is unencrypted or open to every source |
| Access token | The service has a token. Its commands read it from `THORLENS_AUTH_TOKEN` instead of holding it |

- Every command fits on one line, and the output is plain ASCII.
- When an import is done, the log says so:
  `... INF Case is open, MCP clients can connect case=incident-1 ... mcp=http://127.0.0.1:8080/mcp`.
- A service on every interface (`0.0.0.0`, as in a container) cannot know the
  name others use. It shows `<THOR_LENS_HOST>`, and outside a container the
  addresses of its system. `--public-host lens.example.org` completes every
  address and command.
- **`thorlens info`** prints the output again, for example when a container's
  start has scrolled out of its log. Give it the options the service started
  with; a container has them in its environment. It starts and writes nothing,
  asks the local `/healthz` and adds one line: `Running, a case is open.`,
  `Running, no case is open.` or `Not running: …`. Like `serve`, it shows the
  access token only on a terminal (`docker exec -t`).

  ```bash
  ./thorlens info --port 9090 --data-dir /srv/thorlens
  docker exec thor-lens thorlens info
  ```

### Serve options

**General**

| Option | Default | Description |
|---|---|---|
| `--case`, `-c` | none | Case directory to open at start |
| `--cases-dir` | `<data-dir>/cases` | Saved cases and browser imports |
| `--data-dir` | Working directory | Agent configuration (`config/agent_config.yaml`), scenarios (`scenarios/`) and cases (`cases/`) |
| `--port`, `-p` | `8080` | HTTP port |
| `--scenario-dir` | `<data-dir>/scenarios` | Scenarios for the agent UI. Missing built-in scenarios are written at start; existing files are never replaced |
| `--query-memory-mib` | `0`: half of the machine's memory | MiB each query engine may hold before it spills to disk |
| `--query-temp-dir` | The system's temporary directory | Where query engines spill, each in its own directory that is removed when it closes |
| `--max-agent-runs` | `4` (`1` to `64`) | Agent runs active at once: pending, running, paused or stopping. A start beyond it answers `429` |

**Network access**

| Option | Default | Description |
|---|---|---|
| `--bind-address` | `127.0.0.1` | Address of the web interface and MCP. `0.0.0.0` or `::` listens on every interface, as a container needs. Any address beyond loopback needs the [access token](#serving-on-a-network) |
| `--public-host` | none | Name or IP address under which other systems reach this one, such as `lens.example.org`, without scheme or port. Completes the addresses and commands of a service on `0.0.0.0` or `::`. For the receiver, `--ingest-sender-address` wins. Refused when no other system can reach the service |
| `--auth-token-file` | `<data-dir>/config/auth-token` beyond loopback | File with the access token: at least 16 characters, no blanks. Written with a new token when missing. `THORLENS_AUTH_TOKEN` wins over the file. A token given this way is required on loopback too |
| `--no-auth` | Off | No token beyond loopback. The service then answers only requests addressed to `127.0.0.1`, `localhost` or `[::1]`, as through `docker run -p 127.0.0.1:8080:8080` or an SSH tunnel. Not together with a token |

**MCP**

| Option | Default | Description |
|---|---|---|
| `--mcp-stdio` | Off | MCP over stdio only; no web server. Requires `--case` |
| `--mcp-port` | The web port | `0` turns MCP off, and with it the start of built-in agent runs. Another port starts a separate MCP listener on `--bind-address`. Endpoint: `/mcp` |
| `--mcp-legacy-sse` | Off | Also serve the legacy SSE transport at `/mcp/sse` and `/mcp/message`; without it they answer `404`. Not with `--mcp-stdio` or `--mcp-port 0` |

**Network receiver** ([details](#network-ingestion))

| Option | Default | Description |
|---|---|---|
| `--ingest-listen` | Off | Turns the TCP/TLS receiver on at this address. Without `--case`, its destination case opens after the first queryable batch |
| `--ingest-sender-address` | The listen address | `host:port` that THOR senders reach, when it differs from the bind address: wildcard binds, containers, NAT |
| `--ingest-case` | Resumed, or `live-thor-network-YYYY-MM-DD` | Destination case. Without it, Lens resumes one unfinished automatically managed receive case or starts the daily name, with `-2`, `-3` and so on when needed. A new name follows the [case name rules](#case-names) |
| `--ingest-tls-cert`, `--ingest-tls-key` | None | TLS certificate and key; both together |
| `--ingest-allow-cidr` | Any source | Allowed source network. Repeat for more |
| `--ingest-log-timezone` | `UTC` | Case-wide zone for zone-less times in received log-line text: `Local`, `UTC` or an IANA name |
| `--ingest-max-connections` | `1024` (`1` to `65536`) | Concurrent sender connections |
| `--ingest-max-connections-per-source` | Half of the above (`512`) | Concurrent connections from one source IP address, so one host or relay cannot take them all |
| `--ingest-max-scans` | `10000` (`1` to `1000000`) | Scans one receive session holds. Records of further scans are refused, kept as receiver diagnostics and counted |
| `--ingest-max-scans-per-connection` | `1000`, at most `--ingest-max-scans` | Scans one connection carries, as a Syslog relay may. A Thunderstorm service's connection, which carries all its hosts, is exempt |
| `--ingest-max-diagnostics-mib` | `64` | MiB of rejected frames a session keeps as diagnostics; later ones are only counted |
| `--ingest-max-session-mib` | `0`: no limit | MiB a session may store before receiving pauses until scans are removed |
| `--ingest-min-free-mib` | `1024` | Free MiB to keep on the disk of the cases directory; below it receiving pauses. `0` turns the check off |

**Logging**, for `serve` and `import`, before or after the command name

| Option | Default | Description |
|---|---|---|
| `--log-level` | `info` | Lowest level logged: `debug`, `info`, `warn` or `error` |
| `--log-format` | `console` | `console`: one readable line per entry, colored only on a terminal. `json`: one object per line with `time`, `level` and `message` |
| `--debug` | Off | Same as `--log-level debug`, and wins over it |

- The log goes to stderr. Every line starts with the UTC time to the
  millisecond, such as `2026-11-16T09:12:03.418Z`.
- `serve` logs each answered request with method, path, status and
  `duration_ms`. At `info`: requests that change something (`/api` other than
  `GET`, `HEAD`, `OPTIONS`) and every `4xx` and `5xx`. At `debug`: everything
  else, such as polling and static files.
- Query strings and bodies are never logged: they can hold search terms and
  evidence.

### Serving on a network

`--bind-address` makes the web interface and MCP reachable from other systems,
as a container or a shared analysis server needs. The receiver keeps its own
address (`--ingest-listen`), so THOR senders can come from a wider network
than analysts and AI clients.

```bash
./thorlens serve --bind-address 0.0.0.0 --ingest-listen 0.0.0.0:9443 \
  --ingest-sender-address lens.example.org:9443
```

Beyond loopback, every request needs the **access token**: one shared secret,
no user accounts.

| Topic | Detail |
|---|---|
| Where it comes from | `THORLENS_AUTH_TOKEN`, or the file named by `--auth-token-file`. Otherwise `<data-dir>/config/auth-token`; when that is missing, `serve` writes a new random token there, readable by its owner only. Later starts read the same file, so clients keep working. Delete the file for a new token |
| Browser | The sign-in page has one field for the token; there is no user name. A cookie derived from the token, not the token itself, lasts until the browser closes or until **Sign out** in the header |
| MCP clients and scripts | `Authorization: Bearer <token>`. A tool that only sends HTTP Basic, such as `curl -u`, sends the token as the password with any user name. **Connect AI** (start page and **Operations**) shows the token on request, with setup commands that read it from `THORLENS_AUTH_TOKEN` |
| Built-in AI workers | Get the token from the service. `thorlens-agents run --server http://lens.example.org:8080/mcp` reads `THORLENS_AUTH_TOKEN` |
| `GET /healthz` | Answers without the token, for health checks. It holds no case data |
| Start output | The start that writes a new token shows it. Later starts show it only on a terminal; a container log or service journal gets the file and the command that reads it, such as `docker exec 3f2a9c1b7d4e cat /data/config/auth-token` (outside a container: `cat <file>`). A token from `THORLENS_AUTH_TOKEN` is never shown |

```bash
curl -H "Authorization: Bearer $THORLENS_AUTH_TOKEN" http://lens.example.org:8080/api/app-state
```

> [!WARNING]
> The token is the only protection of the cases: whoever has it can read every
> case, change annotations and delete cases. Failed attempts are not counted
> or slowed down, so a supplied token must be long. **The connection is not
> encrypted.** On a network that is not trusted, keep the service on loopback
> behind a reverse proxy that terminates TLS, or use an
> [SSH tunnel](#remote-access-through-ssh).

**`--no-auth`** is for a container whose port is published on the host's
loopback only (`docker run -p 127.0.0.1:8080:8080`). The service listens on
`0.0.0.0` inside the container but answers only requests addressed to
`127.0.0.1`, `localhost` or `[::1]`. That check is not authentication: never
combine `--no-auth` with a port that other systems can reach.

### Container image

The `Dockerfile` builds THOR Lens as a service: network receiver, MCP and web
interface in one container. The image is not published to a registry yet.

1. **Build and start** from a checkout:

   ```bash
   docker build -t thor-lens .
   docker run -d --name thor-lens -p 8080:8080 -p 9443:9443 -v thor-lens-data:/data thor-lens
   ```

2. **Get the token.** `docker logs thor-lens` shows the new
   [access token](#serving-on-a-network) once, with how to send scans and
   connect AI clients. Later: `docker exec thor-lens cat /data/config/auth-token`
   or `docker exec thor-lens thorlens info`. To set your own, add
   `-e THORLENS_AUTH_TOKEN=<token>`.
3. **Sign in** at `http://<docker host>:8080` with the token.
4. **Send scans.** THOR 11: `--remote-log <docker host>:9443:JSON:TCP`.
   THOR 10: `--syslog <docker host>:9443:JSON:TCP --jsonv2`. The records become
   one case, which opens for the web interface and MCP after its first batch.
5. **Connect AI clients** to `http://<docker host>:8080/mcp`, as the
   **Connect AI** tab shows.

| Port | Purpose | Who needs it |
|---|---|---|
| `8080` | Web interface, API and MCP; with the access token; not encrypted | Analysts and AI clients |
| `9443` | Network receiver for THOR JSON logs v3 and v2 over TCP | The systems that THOR scans |

`serve` runs as the unprivileged user `10001`, with these defaults:

| Variable | Default in the image | Meaning |
|---|---|---|
| `THORLENS_DATA_DIR` | `/data` | Cases, scenarios, agent configuration and the access token; mount a volume here |
| `THORLENS_BIND_ADDRESS` | `0.0.0.0` | A published port reaches the web interface and MCP, which then ask for the token |
| `THORLENS_INGEST_LISTEN` | `0.0.0.0:9443` | The network receiver is on |

**Every `serve` option as a variable:** `THORLENS_` and the option name in
capitals with underscores, such as `THORLENS_INGEST_SENDER_ADDRESS` for
`--ingest-sender-address`, or `THORLENS_LOG_FORMAT=json`. This works outside a
container too.

- The command line wins over a variable.
- A repeatable option takes a comma-separated list.
- An empty variable is ignored.
- Options after the image name replace the default command, not the variables.

```bash
docker run -d --name thor-lens -p 8080:8080 -p 9443:9443 -v thor-lens-data:/data \
  -e THORLENS_PUBLIC_HOST=lens.example.org \
  -e THORLENS_INGEST_CASE=incident-2026-11 \
  thor-lens
```

| Need | How |
|---|---|
| No receiver | `-e THORLENS_INGEST_LISTEN=` (empty), for a container that serves imported cases only |
| Complete commands for senders and AI clients | `-e THORLENS_PUBLIC_HOST=<name>`: the container cannot know the Docker host's name. A receiver published on another port than `9443` also needs `THORLENS_INGEST_SENDER_ADDRESS=<host:port>` |
| Web interface for the Docker host only, without a token | `-p 127.0.0.1:8080:8080 -e THORLENS_NO_AUTH=true`. The receiver port can still be published to the network |
| Restrict senders | With Docker Desktop and some network modes, the receiver sees Docker's gateway address instead of the sender's, so `THORLENS_INGEST_ALLOW_CIDR` cannot tell senders apart: restrict the published port with the host's firewall. Lens attributes records by the hostname and scan ID in them, not by the sender's address |
| Import files | Mount the logs and import them into the volume (below). The case appears under **Open a case** |
| AI workers | `thorlens-agents` and the built-in workers are in the image. Their configuration, `/data/config/agent_config.yaml`, is written by **Agents** in the web interface; the model runs elsewhere |
| Bind mount at `/data` | Must be writable by user `10001`. A named volume needs nothing |
| Encryption | Neither port is encrypted by default. Put a TLS reverse proxy in front of port 8080, and give the receiver `THORLENS_INGEST_TLS_CERT` and `THORLENS_INGEST_TLS_KEY` |
| Health | The image's health check asks `/healthz`, which needs no token |
| Version | `docker build --build-arg THORLENS_VERSION=0.13.0 -t thor-lens:0.13.0 .` sets the version the binaries and the web interface show. The build needs the Go module proxy and the npm registry |

```bash
docker run -d --name thor-lens -p 8080:8080 -v thor-lens-data:/data -v "$PWD/logs:/import:ro" thor-lens
docker exec thor-lens thorlens import --log /import/host1_thor_audit.jsonl.zst --case incident-1
```

The **Container image** workflow (`.github/workflows/container.yml`) builds the
image and runs `.github/scripts/container-smoke-test.sh` against it, on pushes
to master and on pull requests that change the image or the pinned
dependencies.

### Browser imports

The start page imports one or more THOR log files (`.jsonl`, `.json`, `.log`,
Gzip or Zstandard) into one case, atomically, so several hosts share one
timeline.

- **Selection.** Shows each file with its size; files can be added and
  removed. The case name is prefilled from the first file and keeps your
  edits. File names must be unique, and plain and compressed copies of one
  file cannot be selected together.
- **Advanced settings.** A log timezone for timestamps without an offset.
- **Checked first.** A taken or [invalid](#case-names) case name and an
  unknown timezone are refused before any file is sent.
- **While an upload runs**, opening or deleting a case and another import are
  refused at once. A full disk ends the upload with `not enough disk space in
  the cases directory to store the upload`.
- **Cancel upload** ends a transfer that is still running. The service deletes
  what it received; the files and settings stay selected.
- **Cancel import** works until the service starts to open the new case: no
  case is created, and the upload and the partial import are deleted. A cancel
  that arrives while the case is being created does not undo it; delete the
  case under **Open case**.
- **After a restart** the page says the service no longer knows the import and
  offers **Back to import**. The case exists only if the import finished
  before the restart.
- **Report.** Records imported normally, imported with warnings, unparsed,
  lost and to review, per file. Diagnostics show source file, line, error and
  a raw preview before the timeline opens.
- **A whole directory:** use `thorlens import --log-dir`.

### Network ingestion

The receiver takes THOR's `JSON` and `SYSLOGJSON` output over its own TCP or
TLS listener. Turning it on makes THOR Lens a [service](#two-modes); the web
interface stays on loopback unless `--bind-address` opens it too. Framing,
security, lifecycle, recovery and sealing are covered in
[docs/network-ingestion.md](docs/network-ingestion.md).

**1. Start the receiver.**

```bash
# Local test, reachable from this machine only
./thorlens serve --ingest-listen 127.0.0.1:9443

# One system on a private network
./thorlens serve --ingest-listen 192.168.178.36:9443

# Own case name, and the timezone of zone-less log-line times
./thorlens serve --ingest-listen 192.168.178.36:9443 \
  --ingest-case incident-2026-08-23 --ingest-log-timezone Europe/Berlin

# Every interface, senders from one network only
./thorlens serve --ingest-listen 0.0.0.0:9443 \
  --ingest-sender-address 192.168.178.36:9443 \
  --ingest-allow-cidr 192.168.178.0/24

# TLS, when the route crosses a network that is not fully trusted
./thorlens serve --ingest-listen 0.0.0.0:9443 \
  --ingest-sender-address lens.example.org:9443 \
  --ingest-tls-cert ./receiver.crt --ingest-tls-key ./receiver.key \
  --ingest-allow-cidr 10.20.0.0/16
```

With `--ingest-listen` alone: web port `8080`, cases in `./cases`, the case
`live-thor-network-YYYY-MM-DD`, zone-less log-line times as UTC, TCP without
TLS, and any source that reaches the address may connect.

**2. Point THOR at it.**

```bash
sudo ./thor-linux-64 --remote-log 192.168.178.36:9443:JSON:TCP
sudo ./thor-linux-64 --remote-log lens.example.org:9443:JSON:TCPTLS
```

`-s` and `--syslog` are aliases. UDP is not supported: dropped datagrams
cannot be detected, so the scan could not be proven complete.

**Addresses and access**

- **Two addresses.** `--ingest-listen` is the local bind address,
  `--ingest-sender-address` the one senders reach. Lens does not guess it,
  because LAN, VPN, NAT and container routes differ; leave it out when the
  listen address is already right. On every interface, `--public-host <name>`
  is enough when senders use the receiver's own port.
- **Open by default.** Without `--ingest-allow-cidr` (TCP and TLS,
  repeatable), every source that reaches the listener may connect. This avoids
  delays during incident response, but Syslog has no client token or sender
  identity: a sender can submit valid records under any host name and scan ID.
  On a network that is not trusted, restrict the listener with
  `--ingest-allow-cidr`, the host firewall, or both.
- **Invalid traffic** never becomes evidence. Rejected frames within the size
  limit are kept as diagnostics; oversized frames are counted and dropped.
  Either makes the scans of that connection ineligible for clean population
  statistics. On a connection without a scan, such as a port probe, it is
  counted as noise.
- **Sender provenance.** Lens records each scan's first and last sender
  address, flags a scan fed by several addresses, and logs accepted and denied
  connections ([details](docs/network-ingestion.md#sender-provenance)).

**Lifecycle**

| Stage | What happens |
|---|---|
| Receiving | Records become immutable case batches within seconds, so the UI and MCP can query the case before scans finish. Received events are valid evidence; only the scan population is provisional. Transport state, ingestion health, THOR-reported completion and report-count coverage are tracked apart: a closed or quiet connection never proves that THOR finished |
| First batch | Without `--case`, the destination case opens by itself, and MCP clients and AI workers can start. Until then **Connect AI** shows **Waiting for receiver data**. The receiver never displaces a case that is already open. **Operations** shows both the destination and the case MCP serves |
| Restart | The destination is chosen at start and shown, not changed, on the setup page. An unfinished automatically managed case is resumed, also on a later date. If the daily name belongs to a sealed or unrelated case, Lens takes the first free suffix such as `-2`. With more than one unfinished automatic session it asks for `--ingest-case` |
| Review before sealing | Attempts are grouped by host, and failed attempts with a successful retry on the same host are marked; selected safe candidates can be deleted for good, atomically, before sealing. A failed attempt that stays is reported separately when its host also has a completed scan; only a host without any usable completed scan makes host coverage partial. Population analysis keeps complete and incomplete attempts apart: absence from an incomplete scan is not negative evidence |
| Seal | Stops receipt for every sender, catches up committed records, compacts the Parquet files of many small batches and seals the case; its events and IDs stay. The confirmation names the hosts with their scan counts. Partial finalization must be requested explicitly. Receiving starts again only after a restart, into a new case |

- **Controls**: the receiver's status, the THOR sender instructions, the
  received scans with **Delete scan**, and the seal. They are on the start
  page's **Network receiver** tab and, while the receiver's case is open, in
  **Operations**.
- **Received logs.** Every scan is kept as the THOR log it arrived as, one
  JSON Lines file per scan. **Operations** offers each one and **Download all
  logs**; `export-logs` copies them to a folder
  ([details](docs/network-ingestion.md#getting-the-received-logs-out)):

  ```bash
  ./thorlens export-logs --case live-thor-network-2026-11-20 --out ./thor-logs
  docker exec thor-lens thorlens export-logs --case incident-42 --out /data/export
  ```

- **`--ingest-log-timezone`** applies only to zone-less times parsed from
  log-line text. Explicit offsets, THOR v3 observation times and the
  schema-defined times keep their values.
- **Off** without `--ingest-listen`. Browser imports and saved cases still
  work.

### Managing cases

The start page lists the cases below `--cases-dir`: the most recently opened
first, then cases never opened, newest first.

- **Search and sort.** With two or more cases: a search by case name, host or
  source file, and **Sort by** last opened, name, creation time or records.
- **Card.** Records, hosts (when the metadata lists them), creation time, and
  last opened if recorded, in UTC. Long names are shortened on screen only.
- **Badge.** **No annotations** when nobody tagged, commented, bookmarked or
  assessed anything and no agent ran. Otherwise the number of annotations; the
  tooltip lists each count and the agent runs. No badge while another THOR
  Lens process has the case open.
- **System & scan details**, for a case with one known host: operating system,
  hardware, network addresses, scanner versions and scan settings from THOR's
  latest `Init` record. Loads when expanded, also for earlier imports. Cases
  with several or unknown hosts show no summary; logs without startup
  information show an explanation.

| Action | Where | Result |
|---|---|---|
| Open | **Open** beside a saved case | Opens the case and its timeline. Refused while another THOR Lens process has it open |
| Switch | **Switch case…** in the case-name menu | Lists the other cases, most recently opened first (with a search above eight), and marks the receiver's case. **Switch** closes the current case, as **Close** does, and opens the other one. If the close fails, the current case stays open; if the open fails, **Open case** says why |
| Operations | **Operations** in the case header | Dashboard: case and volume capacity, receiver and scans, MCP binding, requests, workers. For a received case, the [Live view](docs/network-ingestion.md#live-view) and each scan's [system and start details](docs/network-ingestion.md#system-and-scan-details). The receiver's controls when the case is its destination |
| Close | **Close case…** in the case-name menu | Closes the case for the whole service, interrupts MCP requests and cancels built-in AI runs. Nothing is deleted, and the receiver keeps running. Opening a case restores MCP; automatic receiver binding resumes only after a restart |
| Delete | Trash button beside a saved case | A confirmation that names the case, repeats its facts with the time range of its events and counts its saved work. Then the case is deleted for good |

**Deleting cannot be undone.** It removes the case folder with:

- the timeline events, import metadata and diagnostics;
- tags, comments, bookmarks, selections and exclusion filters;
- AI assessments, evidence references and human dispositions;
- agent run history, traces, logs and status;
- for a case received over the network, its receive session with the raw
  records in `<cases-dir>/.incoming/<case>/`.

Rules of the delete dialog:

- An original log outside the case folder stays. Back up the case directory
  first if you need any of its data.
- With saved work, or when it cannot be counted, type the case name to
  confirm. The counts are read read-only, and not while another process has
  the case open.
- Refused while a case is open or an import runs: close the current case
  first. A case that changed meanwhile asks for a new confirmation.
- The case and its receive session are moved aside together first, so a
  failed deletion leaves neither half.
- Another THOR Lens process can share the cases directory. A case it has open,
  or whose receive session its receiver uses, is not deleted
  (`409 Conflict`, naming the other process).

## Web UI

| Part | What it offers |
|---|---|
| Start page | Browser imports; open, search or delete saved cases; in a service, the network receiver and **Connect AI** |
| Header | Case metadata; the case-name menu with **Switch case…** and **Close case…**; the views Timeline, Case, System, Rules, Agents and Operations |
| Histogram | Count and score modes, a selected-versus-total baseline, stable host colors, filters applied alike, brush selection, bucket zoom, date presets |
| Filters | Object types, time kinds and bases, assessment versus scan activity, detection-bearing evidence, hostnames, search, scores, annotations, exclusions |
| Event table | Resizable columns, several hosts, observation-time sorting, source provenance, infinite scrolling. Source records, expanded timeline points, untimed assessments, scan activity and timestamp outliers are counted separately |
| Inspector | Timeline and observation time, source file and line, normalized fields, AI assessments, analyst and AI comments, subject, reason and reference data, the raw JSON, reference drill-down, annotation controls |
| Event menu | Right click, the context-menu key or `Shift+F10`: bookmark, tag or exclude the event, show related events, copy its ID or entity. Text selection helpers for filters and search; `Command/Ctrl+C` copies a focused row |
| Case view | The lanes **Actionable**, **Needs review**, **AI-cleared** and **Dismissed**; a list or cards, one item per source record; grouped AI consensus and provenance; human and AI annotation filters; analyst verdicts (confirm as malicious or suspicious, dismiss, restore) here and in the inspector; CSV or printable HTML export |
| System view | One system, section by section. Its process tree (who started what, listening ports and remote connections, PE-Sieve findings, scores). Its file system and registry as far as the log names them, read level by level, with a search and a jump from an event to its place. Lists of services, scheduled tasks, autoruns, connections, firewall rules, users, executed programs, browser history and more. An account leads to its processes, files, connections, services and sessions, a path to its place in the file tree. A process's sockets, handles, memory ranges and the other objects of its image are in the details |
| Rules view | The case from the side of THOR's rules: every rule and heuristic that gave an object a score, the one that matched most objects first, with its score bands and how many objects it alone matched. A rule shows its objects, where they are (folders, hosts, types), the other rules that matched them and what THOR says about it. Before a mute it says how many objects would lose their score and warns about Alerts and Warnings; a rule is muted in the whole case or, in a case of several hosts, on one host ([details](docs/timeline-ui.md#rules)) |
| Agents | Scenario editing with validation, scenario runs, run monitoring, investigation traces, undo of a run's annotations |
| Guided tours | The first time a browser shows the start page, a view of a case, an event's details, a finding with **Mute this rule** or the Live view, a short tour points at its parts. It never blocks: `Esc` or **Skip tour** leaves it, **Skip all tours** turns tours off, and **Tour** in the status bar replays the open view's tour ([details](docs/timeline-ui.md#guided-tours)) |

The complete guide is [docs/timeline-ui.md](docs/timeline-ui.md).

### Keyboard shortcuts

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

**Case view shortcuts**, while the Case view is shown:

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

## AI Agents

Built-in agents run YAML investigation scenarios against the open case, through
MCP and a model provider. A run started from **Agents** that is not a dry run
stores a structured assessment for every completed decision. It adds tags,
comments or bookmarks only where the engine's mutation policy allows it.

| Feature | Detail |
|---|---|
| Scenarios | Mission-based YAML in the scenario directory (`./scenarios/`, or `scenarios/` in `--data-dir`). Built-in scenarios live in `built-in/` and are written at every start when missing. Existing files can be viewed and edited, with validation, in **Agents** |
| Evidence selection | Deterministic candidate discovery bounds the evidence before a model assesses it. Deterministic score-shadow correlation connects high-score seeds with related low-score evidence |
| Providers | OpenAI, Anthropic, OpenRouter, Ollama, and any server that speaks the OpenAI chat API, such as oMLX, LM Studio, vLLM or llama.cpp ([Local model servers](docs/agents/config.md#local-model-servers)). A connection test in the settings. Configurable timeouts, transient retries, structured-output repair retries and output limits |
| Verdicts | `malicious`, `suspicious`, `benign` or `unknown`, with confidence, summary, evidence references, provider, model, run, schema version and time |
| Monitoring | Outcomes completed, partial, failed and cancelled; progress, investigation traces, steps and stats |
| Comments | Equivalent narrative comments are not repeated across runs; the full assessment history stays, and corroborating assessments are grouped in the Case view |
| Undo | Every change keeps its run provenance. A run's changes can be undone, also those of a `thorlens-agents` run, another MCP client's run, or a deleted run |
| Dry run | Read-only investigation |
| Evidence containers | Prior THOR reports, rule repositories, regression fixtures and security-tool artifacts are treated as containers of evidence, unless independent evidence concerns the container itself |
| CLI | `thorlens-agents`: the same providers and run limits, without stored structured assessments ([Standalone CLI](docs/agents/scenarios.md#standalone-cli)) |

### Run limits

A scenario sets a budget for every run:

| Limit | Built-in scenarios | Score-shadow correlation | One-event investigation |
|---|---|---|---|
| `max_runtime`: active time, pauses excluded | 240 minutes | 240 minutes | 30 minutes |
| `max_llm_calls`: requests to the provider, retries included | 400 | 600 | 100 |
| `max_llm_tokens`: input and output tokens, checked before each request | 3 million | 4.5 million | 1 million |

- A run that reaches a limit ends **partial** and keeps its work.
- A run fails at once, with the HTTP status and the provider's message, when
  the provider refuses the API key, its access or the model, and after five
  failed model calls in a row.
- At most four runs are active at once (`--max-agent-runs`).
- See [Limits and outcomes](docs/agents/scenarios.md#limits-and-outcomes).

> [!IMPORTANT]
> A run sends the evidence it uses to the configured model provider, local or
> cloud. Choosing a cloud provider (OpenAI, Anthropic, OpenRouter or cloud
> Ollama) is the operator's decision: review the provider's retention terms and
> your data handling rules first, and use the redaction settings to mask
> hostnames, user names, paths and IP addresses. The former `--allow-cloud`
> flag is accepted and ignored.

### Choosing a model

- **Leaderboards mislead.** Security triage has asymmetric costs: benign
  findings sent to review waste analyst time, while a suppressed threat can
  hide an incident.
- **Benchmark.** The
  [Nextron THOR AI Benchmarks](https://nextron-labs.github.io/thor-ai-benchmarks/#explorer?preset=cw-vs-balanced-ots)
  compare models on enriched THOR findings: critical miss rate, false review
  load, threat capture rate and the Balanced Operational Triage Score (OTS).
- **No best model.** Weigh the safety level, the acceptable analyst workload,
  deployment and data control, cost and speed.
- **A baseline only.** The benchmark rates one finding at a time, without
  tools, memory, feedback or customer context. In THOR Lens, results also
  depend on the scenario, the tools and the case.
- **Background:**
  [Why I Built My Own LLM Benchmark for THOR Finding Triage](https://cyb3rops.medium.com/why-i-built-my-own-llm-benchmark-for-thor-finding-triage-c8492e3997dc).

### Standalone CLI

```bash
make build-agents

# The main server must run, so that MCP is available
./thorlens serve --case ./cases/demo --port 8080

# Validate, list and run scenarios
./thorlens-agents validate --scenario ./scenarios/built-in/top-score-neighborhood.yaml
./thorlens-agents list --scenario-dir ./scenarios
./thorlens-agents run \
  --server http://127.0.0.1:8080/mcp \
  --scenario ./scenarios/built-in/top-score-neighborhood.yaml \
  --dry-run

# Evaluate one run against reviewed, object-based ground truth
./thorlens-agents evaluate \
  --case ./cases/demo \
  --run-id <run-id> \
  --ground-truth ./testdata/audit/<ground-truth>.yaml
```

- `evaluate` needs a case directory (one with `meta.json`) and one of its runs.
- Exit codes as for `thorlens`: `1` when a command fails, such as a scenario
  that does not validate or a failed run; `2` for a command-line mistake;
  `130` or `143` for an interrupted run.
- More: [Agent configuration](docs/agents/config.md) ·
  [Scenario format](docs/agents/scenarios.md)

## MCP Server

AI clients query and annotate the open case through MCP. The complete
reference is [docs/MCP.md](docs/MCP.md).

| Transport | How | Notes |
|---|---|---|
| Streamable HTTP (preferred) | `http://127.0.0.1:8080/mcp` | On the web port, or on `--mcp-port`. Available once a case is open |
| stdio | `./thorlens serve --case ./cases/demo --mcp-stdio` | MCP only, without the web interface |
| Legacy SSE | `/mcp/sse` and `/mcp/message` | Only with `--mcp-legacy-sse`; otherwise `404` |

**Connect a client:**

```bash
claude mcp add --transport http --scope project thor-lens http://127.0.0.1:8080/mcp
codex mcp add thor-lens --url http://127.0.0.1:8080/mcp
```

Or in `.mcp.json`:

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

<details>
<summary>stdio configuration</summary>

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

</details>

- **Context size.** The 52 tools take about 112 KB of every prompt. For a
  model with a small context window, such as a self-hosted one, append
  `?catalogue=read` (the 37 read tools, 53 KB) or `?catalogue=triage` (19 of
  them, 34 KB) to the URL ([Shorter catalogues](docs/MCP.md#shorter-catalogues)).
- **Connect AI** on the start page shows the effective endpoint, the setup for
  each client and the SSH tunnel for a client on another system.

| Route | Use |
|---|---|
| `POST /mcp` | MCP JSON-RPC messages, body at most 1 MiB (`413` otherwise). `initialize` opens a session and returns its ID in `Mcp-Session-Id`; every later request sends it back, or answers `400` |
| `GET /mcp` | An event stream in a session; THOR Lens sends no notifications on it |
| `DELETE /mcp` | Ends the session |
| `GET /mcp/sse` | Legacy SSE connection; only with `--mcp-legacy-sse` |
| `POST /mcp/message?sessionId=...` | Messages of SSE clients: `application/json` (`415` otherwise), at most 1 MiB (`413` otherwise); only with `--mcp-legacy-sse` |

A session belongs to one case activation. Closing, switching or reopening the
case ends it: its next request answers `404`, and the client sends a new
`initialize` ([Streamable HTTP](docs/MCP.md#streamable-http)).

### Remote access through SSH

A tunnel keeps THOR Lens on loopback and encrypts the connection, which the
[access token](#serving-on-a-network) does not.

1. On the client system, open the tunnel and keep it running:

   ```bash
   ssh -N -o ExitOnForwardFailure=yes \
     -L 127.0.0.1:8080:127.0.0.1:8080 \
     <SSH_USER>@<THOR_LENS_HOST>
   ```

2. Configure the client with the local URL, such as
   `codex mcp add thor-lens --url http://127.0.0.1:8080/mcp`. The web
   interface is at `http://127.0.0.1:8080` too.
3. Is port `8080` taken on the client? Use another local port, such as
   `-L 127.0.0.1:18080:127.0.0.1:8080`, and `http://127.0.0.1:18080/mcp`.

<details>
<summary>Reusable SSH configuration</summary>

```sshconfig
Host thor-lens
  HostName <THOR_LENS_HOST>
  User <SSH_USER>
  LocalForward 127.0.0.1:8080 127.0.0.1:8080
  ExitOnForwardFailure yes
  ServerAliveInterval 30
```

Then start the tunnel with `ssh -N thor-lens`.

</details>

- **Connect AI** builds both forms once you enter the SSH user, the host and
  the local port, and shows the client command for the tunnel's endpoint. It
  does not guess a LAN address: Docker, VPN, NAT and several interfaces make
  guesses unreliable.
- For the [container image](#container-image), the SSH destination is the
  Docker host, and the tunnel targets the port published there.
- A separate MCP port and security notes:
  [docs/MCP.md](docs/MCP.md#remote-access-through-ssh).

### Tool groups

| Group | Tools for |
|---|---|
| Case information | Metadata, object type counts, time kind counts |
| Query and search | Filtered event search, event details, batches, temporal neighborhoods, high-score events |
| Aggregation | Time, type and score buckets, filtered counts |
| Analysis | Schema and top entities, object activity, related events, source-log line neighborhoods, time range summaries |
| Multi-host population | Event prevalence, affected hosts, host summaries, scan identities, completion state, denominators |
| Annotations | Tags, comments, bookmarks, selections, exclusion filters, attributed agent changes, the atomic score-shadow annotation bundle |

Free-form MCP tags and comments create no structured assessment, so they cannot
move an event into **AI-cleared**. THOR Lens worker runs write those.

## HTTP API

The web interface runs on a local HTTP API that scripts can use too. Every
route, parameter and status code is in [docs/http-api.md](docs/http-api.md).

| Group | Main routes |
|---|---|
| Setup and cases | `GET /api/app-state`, `GET /api/cases`, `POST /api/cases/{name}/activate`, `POST /api/case/close`, `DELETE /api/cases/{name}` |
| Imports | `POST /api/imports`, `GET /api/imports/{id}`, `POST /api/imports/{id}/cancel` |
| Network receiver | `GET /api/ingest`, `POST /api/ingest/finalize`, `GET /api/cases/{name}/received-logs` |
| Events and counts | `GET /api/events`, `GET /api/event/{id}`, `GET /api/case-events`, `GET /api/filtered-counts`, `GET /api/buckets` |
| System view | `GET /api/systems`, `GET /api/system-tree`, `GET /api/system-list` |
| Rules view | `GET /api/rules`, `GET /api/rules/objects`, `GET /api/rules/detail` |
| Annotations | Tags, comments, bookmarks, case dispositions, selections, exclusion filters, muted rules |
| Agents | `/api/agents/...` |
| Health | `GET /healthz`, without a case or token ([details](#monitoring-the-service)) |

What every script needs:

- **Changes** (`/api` requests other than `GET`, `HEAD` and `OPTIONS`) send
  `X-THOR-Lens-Request: 1` and, with a body, `Content-Type: application/json`.
  Otherwise the answer is `403` or `415`.
- **With an access token**, send `Authorization: Bearer <token>`.
- **Errors** answer `{"error": "<message>"}`. Read the status, not the wording.
- **Not authentication.** Without a token, these checks only stop requests
  that a web page could send by itself. Any user or process on the THOR Lens
  host can still call the loopback API and MCP, so run it on a host whose
  local users you trust, or give it a token
  ([Request checks](docs/http-api.md#request-checks)).

```bash
curl -X POST -H 'X-THOR-Lens-Request: 1' -H 'Content-Type: application/json' \
  -d '{"comment": "checked"}' http://127.0.0.1:8080/api/event/<event_id>/comments
```

## Case Layout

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

- **Received cases** keep their events in immutable batches,
  `events/batches/<batch>/month=<month>/part-0000.parquet`, and their
  projection state in `.live/`. The receive session stays in
  `cases/.incoming/<name>/`, with one THOR log per scan in `sources/`
  ([details](docs/network-ingestion.md#session-and-storage-model)).
  `thorlens export-logs` and **Operations**
  [hand these logs out](docs/network-ingestion.md#getting-the-received-logs-out).
- **Replaced cases.** `import --replace` keeps the previous case, with the
  same layout, in `cases/.replaced-<name>-<UTC time>/`
  ([Replacing a case](#replacing-a-case)).
- **The lock.** A case is open in one THOR Lens service at a time. The
  service holds an advisory lock on `.thorlens.lock` from opening the case
  until it closes it or exits. The operating system releases the lock even
  when the process is killed, so the file is never stale. Do not delete it
  while a service runs. For file systems that cannot lock, see
  [Troubleshooting](#case-is-already-open-by-another-thor-lens-process).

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

Every timeline event has a deterministic `event_id`, so annotations survive a
re-import of unchanged evidence (and [Replacing a case](#replacing-a-case)
keeps the old stores to copy). The ID depends on:

| Input | Detail |
|---|---|
| Stable event fields | The evidence itself |
| The case name | The same case name gives the same IDs |
| The input's name | As recorded in `source_file` and in `meta.json`'s `source_files`. A `.gz`, `.zst` or `.zstd` suffix does not count, so a compressed and a decompressed copy get the same IDs |

**Inputs with the same file name in one import:**

- Each is named by the shortest end of its absolute path that none of the
  others has, with forward slashes on every platform. `--log
  ev/hostA/thor.jsonl --log ev/hostB/thor.jsonl` names them `hostA/thor.jsonl`
  and `hostB/thor.jsonl`, however the paths are typed (`./ev/...`, `ev/...` or
  absolute).
- A file given twice, once relative and once absolute, is imported twice, as
  `thor.jsonl` and `thor.jsonl#input-2`.
- No local path is stored beyond the folders that tell the inputs apart.
  Inputs with different names, single inputs, browser imports and received
  cases keep the bare file name.
- A case that an earlier version imported from same-named inputs keeps its
  IDs and `source_file` values (the paths as typed) until it is imported
  again. The new import gives those inputs new IDs, so notes on their events
  do not carry over.

## Development

### Make targets

| Target | Description |
|---|---|
| `make` / `make build` | Build the web UI and `./thorlens` |
| `make build-frontend` | Install the frontend dependencies and build the web UI into `internal/server/static/dist/`, which the binary embeds |
| `make build-backend` | Build `./thorlens` with the last web UI build, without rebuilding it. It says whether it embeds that build, one older than the files in `web/`, or the placeholder page |
| `make build-agents` | Build `./thorlens-agents` |
| `make build-release` | Build a release for this platform into `dist/`, as the Release workflow does ([Releases](#releases)): the web UI from `npm ci`, both binaries with one version (the release line of `internal/version/VERSION` and the commit, such as `0.13-4f3d2e6`, or `THORLENS_VERSION=...`), the smoke test, the archive, its SBOM and `SHA256SUMS`. The other targets stamp the binaries the same way, but their web UI shows only the release line; a plain `go build` reports the release line |
| `make notices` | Write the third-party notices of this platform's binaries to `dist/THIRD_PARTY_NOTICES.txt` |
| `make check-licenses` | Check the licences of the linked Go modules and production web packages against `.github/third-party-licenses.json` |
| `make check` | What CI runs on every pull request, with its commands: the required-file and `.gitignore` check, `gofmt`, `go vet ./...`, `go test -race ./...`, `npm ci`, `npm run lint` and `npm test` in `web/`, `make build`, `make build-agents`, `make check-licenses` and the smoke test (port `18080`, or `THORLENS_SMOKE_PORT=...`). Needs `curl` and `jq`; leaves both binaries built. The Windows, macOS, vulnerability and fuzz jobs run only in CI |
| `make rebuild` | Rebuild frontend and backend |
| `make dev` | Start the backend for `./cases/demo` on port `8080` |
| `make dev-frontend` | Start the Vite dev server on port `5173` |
| `make serve` | Start the start page (importer and case selector) on port `8080` |
| `make serve CASE=./cases/demo` | Serve one case. Optional `PORT=...` |
| `make import LOG_FILE=./audit.json CASE_NAME=demo` | Import one log file |
| `make test` | Go tests under `./internal/...` |
| `make lint` | Frontend ESLint |
| `make e2e` | The browser test (below). Needs `npm ci` in `web/` and Google Chrome |
| `make clean` | Remove build artifacts, the web UI build included |
| `make clean-all` | Also remove `web/node_modules` |

### Frontend hot reload

```bash
# Terminal 1
make build-backend
./thorlens serve --case ./cases/demo --port 8080

# Terminal 2
cd web
npm install
npm run dev
```

Open [http://127.0.0.1:5173](http://127.0.0.1:5173). Vite forwards API requests
to the Go server on port `8080`, which needs no web UI build for this (its own
port then serves the placeholder page).

### Tests

| Command | What it runs |
|---|---|
| `make check` | Everything CI runs on a pull request, except the browser test |
| `go test ./internal/...` | The Go tests |
| `npm test` in `web/` | The Vitest unit tests (`*.test.ts(x)` next to the code), once. `npm run test:watch` reruns them on every change. Needs Node.js `^22.13.0`, `^24.0.0` or `>=26.0.0` |
| `npm run lint` and `npm run build` in `web/` | ESLint and the production build |
| `make e2e` | The browser test |

**The browser test** (`make e2e`, Playwright, `web/e2e/`):

- **Setup.** Builds the web UI (`npx vite build`) and a binary into a temporary
  directory and serves an empty cases directory on port `18090`
  (`THORLENS_E2E_PORT=...` to change it).
- **Steps.** Drives the installed Google Chrome: imports
  `testdata/standard-log-seeds.jsonl` in the browser, filters the Timeline,
  bookmarks a row in the inspector, and checks the Case view, the built-in
  scenarios on the Agents page and the case in Operations.
- **Guided tours.** As a new browser it meets the
  [guided tours](docs/timeline-ui.md#guided-tours) and leaves each one: it
  skips the start page's tour, steps through the Timeline's, closes the
  details tour with `Esc`, follows the muted-rules tour from a finding to the
  status bar, chooses **Skip all tours** in the Case view and starts a tour
  again with **Tour**.
- **Time.** About 15 seconds with a warm Go build cache.
- **Failure.** Prints the step and what it waited for, and keeps a screenshot
  and a trace in `web/test-results/` and the report in `web/playwright-report/`
  (`npx playwright show-report playwright-report` in `web/`).
- **Browser.** Downloads none: without Google Chrome it fails with `Chromium
  distribution 'chrome' is not found`. CI uses Playwright's Chromium
  (`npx playwright install chromium` in `web/`, then `CI=1 make e2e`).

## Releases

| Topic | Detail |
|---|---|
| Trigger | A version tag such as `v0.13.0` runs the **Release** workflow (`.github/workflows/release.yml`) and uploads the files to a **draft** GitHub release. The tag must be on the release line of `internal/version/VERSION`, such as `v0.13.0` or `v0.13.1` for `0.13` |
| Manual run | `gh workflow run release.yml --ref master`, or **Actions → Release → Run workflow**: the same files, kept as workflow artifacts for seven days |
| Signing | This repository holds no signing key, and its workflows sign nothing. The binaries are unsigned unless the release notes say otherwise |
| Checks | Before the draft is created, `govulncheck` scans the six binaries and `npm audit --omit=dev` the web packages; a finding fails the release |
| Local build | `make build-release` builds this platform into `dist/`. Needs Go, Node.js, a C compiler, `curl` and `jq`, and access to the Go module proxy and the npm registry |

Each platform is built on its own runner, because DuckDB and SQLite are linked
through cgo. Each platform gets:

| File | Contents |
|---|---|
| `thorlens_<version>_<os>_<arch>.tar.gz`, `.zip` for Windows | `thorlens`, `thorlens-agents`, `LICENSE`, `README.md`, `scenarios/` and `THIRD_PARTY_NOTICES.txt` |
| `thorlens_<version>_<os>_<arch>.sbom.cdx.json` | A CycloneDX 1.6 SBOM: the Go modules and standard library that cyclonedx-gomod reads from both binaries, the C libraries DuckDB and SQLite with their CPEs, and the web interface's npm packages, each with its licence |

One `SHA256SUMS` lists the SHA-256 of every archive and SBOM. A release binary
also serves its notices at `/THIRD_PARTY_NOTICES.txt`.

### Platform support

| Platform | Release archive | Built and tested in CI |
|---|---|---|
| Linux amd64 | Yes, built on Ubuntu 22.04 | Every pull request: `go test -race ./...`, the production build and smoke test, frontend lint and tests. Master and nightly: the browser test (`make e2e`) in headless Chromium |
| Windows amd64 | Yes, built on Windows Server 2022 with MinGW-w64 gcc | Master, tags and nightly: `go vet ./...`, the cgo build and `go test ./...` |
| macOS arm64 (Apple silicon) | Yes, built on macOS 15 for macOS 12 or later | Master, tags and nightly: `go vet ./...`, the cgo build and `go test ./...` |
| Linux arm64, macOS amd64 (Intel) | No | No; go-duckdb has libraries for both, so `make build` works there |

| Workflow | Runs on | Also on pull requests that change |
|---|---|---|
| Windows and macOS (`.github/workflows/platforms.yml`) | Pushes to master, version tags, nightly. Not on every pull request: on this private repository a Windows minute costs two and a macOS minute ten Linux minutes | `platforms.yml`, `go.mod`, `go.sum` |
| Browser test (`.github/workflows/e2e.yml`) | Pushes to master, nightly, and on request (**Actions → Browser test → Run workflow**). A failed run keeps the Playwright report with its trace as the `playwright-report` artifact for 14 days | `web/e2e/`, `e2e.yml`, `web/package-lock.json` |

The nightly runs skip a commit that a successful run has already tested.

### Supply-chain checks

- **Vulnerabilities.** `govulncheck` and `npm audit --omit=dev` run on pushes
  to master, on tags, nightly (`platforms.yml`) and on the release binaries. An
  advisory that the Go code can reach, or any advisory in a shipped web
  package, fails the run. Advisories in Go code that is not called are only
  listed.
- **Licences.** `make check-licenses` runs in the production build of every
  pull request. It fails when a Go module linked on any release platform, or a
  production web package, has a licence outside the allowlist in
  `.github/third-party-licenses.json`, or when a Go module's licence file
  cannot be read. Allowed: MIT, MIT-0, ISC, 0BSD, BSD-2-Clause, BSD-3-Clause,
  Apache-2.0, MPL-2.0, Zlib, Unlicense, CC0-1.0, SQLite's blessing, and the
  SIL Open Font License 1.1 (OFL-1.1) for the fonts Inter and JetBrains Mono.
  The OFL asks that each copy carries the fonts' copyright notice and licence,
  which the notices file does, and that the fonts are not sold on their own.
- **Pinning.** `go.mod` pins the Go toolchain, which `actions/setup-go`
  installs in every job. Every action is pinned by commit SHA.
- **Updates.** Dependabot (`.github/dependabot.yml`) proposes grouped monthly
  minor and patch updates of the Go modules, npm packages and actions. Major
  versions are upgraded as planned work.
- **Security policy.** [SECURITY.md](SECURITY.md) names the supported versions
  and how to verify a release.

## Troubleshooting

| Symptom | Cause | Fix |
|---|---|---|
| The build fails: Go, Node.js or a C compiler is missing | The toolchain is not installed | See [Before You Start](#before-you-start) |
| `web interface address 127.0.0.1:8080 is already in use` | Another process holds the port. `serve` binds its ports first, so nothing was opened or changed | Stop that process, or use another port: `./thorlens serve --case ./cases/demo --port 9000` |
| The browser still shows an older UI | The web interface is embedded in the binary; a running process keeps the old one | Stop the process, start the new `./thorlens serve`, reload the tab (hard refresh if needed) |
| The page says the binary was built without its web interface | Built with `go build` or `go install`; the log has the same warning | `make build` in a checkout, then restart. `make build-backend` only embeds a UI that `make build` or `make build-frontend` built before |
| `unsupported JSON document format: expected newline-delimited JSON objects` | A JSON array or one pretty-printed object (first line `{` alone, `[`, `[{` or `[]`), also next to other files | Convert it: `jq -c '.[]' in.json > out.jsonl` |
| `no THOR records found` | No line is a THOR record, such as a text log, HTML report or CSV. The error lists each file with its lines and detected format | Import THOR's JSON or JSONL output |
| `THOR JSON log v1 is not supported: write JSON log v2 with THOR 10 (--jsonfile --jsonv2) or scan with THOR 11` | A THOR 10 log in the flat v1 schema (`"log_version":"v1.0.0"` or none), also next to other files | Scan again with THOR 10 and `--jsonfile --jsonv2`, or with THOR 11 ([formats](#supported-log-formats)). A v1 record inside a v2 or v3 log only becomes an unparsed record |
| `UTF-16 input is not supported; convert to UTF-8` | A UTF-16 byte order mark, as Windows PowerShell's `>` writes it | `iconv -f UTF-16 -t UTF-8 in.jsonl > out.jsonl` |
| `binary input is not supported: ...` | NUL bytes inside lines of the first 8 KiB: an archive when the message names one, such as `the content is a ZIP archive` (`.tar.gz` collections too); otherwise not text, or UTF-16 or UTF-32 without byte order mark | Unpack the THOR log and import it, or convert: `iconv -f UTF-16LE -t UTF-8 in.jsonl > out.jsonl` |
| `<path> is not a regular file (pipes and devices are not supported)` | A named pipe, `/dev/stdin`, `<(...)`, a device or a directory | Write the data to a file first (`some-command > audit.jsonl`) |
| The import is slow | Too few workers | `--workers 8` |
| Tags and comments are missing after `import --replace` | The old case is kept in `.replaced-<name>-<UTC time>` next to the new one, unless `--discard-previous` deleted it | Copy the notes over: [Replacing a case](#replacing-a-case) |
| **Newly received records are not ready for analysis**; `GET /api/ingest` reports `projection_status: "retrying"` | Lens cannot add received records to the case, for example a full disk or a case directory that is not writable. The records wait in the receive session | Fix the cause the service log names. Retries start after 250 ms and double up to 30 s (`projection_failures`, `projection_retry_at`); the next one catches up. Queries keep working |
| The receiver shows **Receiving paused** | The session reached `--ingest-max-session-mib`, the disk has less than `--ingest-min-free-mib` free, or a write found it full (`session.limits.pause_reason`). Senders stay connected | Free disk space or remove received scans the case does not need; receiving resumes by itself. Restart to change a limit ([limits](docs/network-ingestion.md#limits-on-what-senders-store)) |
| An agent run does not start: `429` or "agent runs are active" | `--max-agent-runs` runs (default 4) are active, paused and stopping runs included | Wait for one to end or stop one. A batch needs a free place per scenario. Or restart with a higher `--max-agent-runs` |
| An agent run fails at once: "the model provider cannot serve this run" | The provider refused the first call (`HTTP 401`: API key; `403`: access to the model; `404` or an unknown model: model name or base URL) or failed five in a row (`402` for missing credit, `429`, `5xx`, no answer) | Fix the agent configuration (**Agents → Configure LLM**) or the provider account, then start again |
| An API or MCP request answers `403` or `415` | A missing `X-THOR-Lens-Request: 1` or `Content-Type: application/json`. A `403` naming `127.0.0.1, localhost or [::1]`: the request used another host name, such as a reverse proxy or a hosts-file alias | Send the headers ([Request checks](docs/http-api.md#request-checks)); connect through `127.0.0.1` or `localhost`, directly or through an SSH tunnel. A page on another origin, another local port included, cannot call the API or MCP |
| An MCP client cannot connect | Wrong endpoint, a client on another system, the tunnel, an SSE-only client, or stdio paths | Use `http://127.0.0.1:8080/mcp`. From another system, use an [SSH tunnel](#remote-access-through-ssh), keep it open and check that its local port is free (`ExitOnForwardFailure=yes` reports a failed forward). An SSE-only client needs `serve --mcp-legacy-sse`, then `GET /mcp/sse` and `POST /mcp/message?sessionId=...`. Stdio needs valid binary and case paths |

### Monitoring the service

`GET /healthz` (or `HEAD`) on the web port tells a probe whether the service
runs.

- **No preconditions.** No case, request header or token is needed, and it
  answers while a case opens or closes.
- **Host check.** It passes the same check as every route: probe
  `http://127.0.0.1:8080/healthz` or `localhost`, directly or through an SSH
  tunnel. With an [access token](#serving-on-a-network), any host name works.
- **`200`** with `status` (`ok`), `version`, `case_active` and, with a
  receiver, `receiver`: `lifecycle`, `health`, `transport`,
  `active_connections`, `receipt_paused`, `receipt_stopped` and
  `projection_status`. It names no case, path or evidence.
- **`503`** with `status` `stopping` once the service has begun to stop, until
  its port closes. No answer or a `503`: the service is down or going down;
  the service log says why.
- **Log collectors:** run the service with `--log-format json`.

```json
{"status":"ok","version":"0.13","case_active":true,"receiver":{"lifecycle":"open","health":"healthy","transport":"idle","active_connections":0,"receipt_paused":false,"receipt_stopped":false,"projection_status":"current"}}
```

### Case is already open by another THOR Lens process

A case can be open in only one THOR Lens service at a time: opening it marks
agent runs still recorded as running as interrupted, which is true only if no
other service has the case.

- **Refused.** `serve --case`, **Open** on the start page (HTTP `409`) and the
  receiver's automatic opening refuse such a case with `case demo is already
  open by another THOR Lens process`. Nothing was opened or changed.
- **Fix.** Close the case in the other service, or stop that process, and open
  it again. Another `--port` does not help: the case is what is held.
- **Crashes.** A crash or `kill -9` leaves nothing to clean up; the operating
  system releases the lock with the process.
- **No lock possible.** On a file system that cannot take the lock, such as a
  FAT or exFAT volume on Linux that rejects `chmod`, or a network share without
  a lock manager, THOR Lens logs `Could not take the case lock` and opens the
  case unprotected. A second process on the same case is then not detected.
- **`--mcp-stdio`** takes no lock. It only queries and annotates and never
  reconciles agent runs, so it can run beside a service on the same case.

### import --replace says the case is open

| Message | Cause | Fix |
|---|---|---|
| `case <path> is open in another THOR Lens process` | A `thorlens serve` has the case open | Close the case in the web interface, or stop that service |
| `case <path> is open in an MCP stdio session (thorlens serve --mcp-stdio)` | An MCP client started a stdio session on it | End the session: for most clients, quit the client or turn the server off in its settings |

Then run the import again. The import stops before it imports anything. Each
stdio session holds a shared lock, `.thorlens.shared.lock` in the case
directory, until it exits; the file stays and is harmless.

### import says the path is not a THOR Lens case

`thorlens import` stops before it imports anything with `<path> already exists
and is not a THOR Lens case (<reason>); choose another case name, or move it
away yourself`. Something other than a case has the case's name:

| Reason | What is there |
|---|---|
| `it has no meta.json file` | A folder without `meta.json` |
| `it has no events folder` | A folder without an `events` folder |
| `it is not a folder` | A file |
| `it is a link` | A link |

`--replace` and `--discard-previous` never move or delete it. Check what it
is, then import under another case name, or move or delete it yourself.

### Hidden directories in the cases directory use disk space

Imports, uploads and deletions work in hidden directories next to the cases.
Each is deleted when its work finishes or fails.

| Directory | Used by | Left behind when |
|---|---|---|
| `.uploads/upload-*` | Browser uploads | A crash or `kill -9`. Ctrl-C or `SIGTERM` of `serve` ends the upload and deletes it |
| `.<name>.import-*` | `thorlens import` and browser imports | A second Ctrl-C or `SIGTERM` of `thorlens import`; a browser import still writing or syncing a large file 2 seconds after `serve` was told to stop; a crash or `kill -9` |
| `.thorlens-removing-*` | Case deletions | A crash or `kill -9` |

- **On stop.** Stopping `serve` cancels a running browser import (`Browser
  import interrupted by shutdown`): it deletes its directory and upload, and
  no case is created. An import already moving its finished case into place is
  not undone; the case is listed after the next start.
- **Automatic cleanup.** `thorlens serve` deletes these directories at start
  once nothing has written to them for 24 hours, since another service or
  import may use the same cases directory. A running import holds
  `.thorlens-staging.lock` in its directory, which keeps it however old (for
  example after a computer slept for days). Directories of earlier versions,
  and on file systems that cannot lock, go by age alone.
- **Sooner.** Stop every THOR Lens process that uses the cases directory and
  delete them by hand. Never delete `.replaced-<name>-<UTC time>` directories
  this way: they are cases kept by `import --replace`.

### A case does not open after its annotations database could not be upgraded

`annotations.sqlite` records its schema version. A newer THOR Lens upgrades the
file in one transaction before the case opens, and first keeps a copy of it in
the case directory
([Automatic backup](docs/operations.md#automatic-backup)).

| Message | Meaning | Fix |
|---|---|---|
| `upgrade annotations schema: database is locked`, `attempt to write a readonly database` | The upgrade failed; the case did not open, and the file is as it was | Fix the cause, such as another program writing to the file, and open again. For a read-only file, make `annotations.sqlite` and its `-wal` and `-shm` files writable |
| `back up annotations.sqlite before the upgrade of its schema: …` | The copy could not be written; the case did not open, and the file is as it was | Free disk space, or make the case directory writable, and open again |
| `annotations.sqlite has schema version N, but this THOR Lens build supports versions 0 to M` | A newer build wrote the file; this build changes nothing, because it could lose the newer data | Open the case with the newer build, or go back to the [automatic backup](docs/operations.md#automatic-backup) |
| Log: `Opened a read-only annotations.sqlite without recording its schema version` | Read-only storage, current schema | The case opens for viewing; annotation changes fail. The next opening with write access records the version |
| Log: `Opened a read-only annotations.sqlite without upgrading its schema` | Read-only storage at schema version 1 | The case opens for viewing; version 2 only adds an analyst's confirmed verdict |

Opening a case writes the newest schema the build has: version 2 for confirmed
verdicts, 3 for the origin of exclusion filters and for deleted comments, 4
for tag merges, 5 for muted rules. Older builds refuse the case afterwards.

### A diagnostic or an error says `internal error`

THOR Lens hit a panic, a bug in its own code, and kept it to the work that hit
it:

| Where | Result |
|---|---|
| Parsing a record, in a file import or among received records | An unparsed record with an `internal_error` diagnostic; the import or projection goes on |
| Parsing the record of a received frame | The frame is kept as a receiver diagnostic |
| Reading a file or writing events in an import | The import fails with `internal error (details in the log)` |
| A browser import | Its job fails |
| A receiver connection | The connection closes, and a transport error is counted |
| The live projection | It retries after a delay that grows from one second to one minute |

The panic and its stack are in the service log (at most ten parse panics a
minute), not in the case. A restart does not parse such a record again. Please
report the log entry, with the record if you can share it.

## Documentation

| Guide | Covers |
|---|---|
| [docs/README.md](docs/README.md) | The index of all focused documentation |
| [docs/product-vision.md](docs/product-vision.md) | The investigative model and the evidence-first design |
| [docs/timeline-ui.md](docs/timeline-ui.md) | Setup, Timeline, Case, System, Agents and keyboard controls |
| [docs/network-ingestion.md](docs/network-ingestion.md) | Direct THOR reception, completeness, cleanup and sealing |
| [docs/MCP.md](docs/MCP.md) | MCP transports, remote access and every tool |
| [docs/http-api.md](docs/http-api.md) | Every HTTP route, parameter and status code, and the request checks |
| [docs/operations.md](docs/operations.md) | The data directory, upgrades, backups, sizing and hardening |
| [docs/agents/config.md](docs/agents/config.md) | Model providers, reliability, context limits and data handling |
| [scenarios/README.md](scenarios/README.md) | The scenario schema (canonical); [docs/agents/scenarios.md](docs/agents/scenarios.md) covers editing, running and evaluation |
| [docs/test-data.md](docs/test-data.md) | The approved shared audit trail, demo logs, fixtures and ground truth |

## License

See [LICENSE](LICENSE) for details.
