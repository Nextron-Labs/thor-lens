# Importing logs

How `thorlens import` turns THOR logs into a case, what it accepts, and how it
reads times and scores. The browser importer follows the same rules; its own
controls are in [Browser imports](timeline-ui.md#browser-imports). Which THOR
outputs can be imported is in
[Supported log formats](../README.md#supported-log-formats).

| You want to | Read |
|---|---|
| Import from the command line | [Commands](#commands), [Import options](#import-options) |
| Import again under the same name | [Replacing a case](#replacing-a-case) |
| Know why a file is refused | [Unusual input](#unusual-input), [Troubleshooting](troubleshooting.md#importing) |
| Know what a time on the timeline means | [Timestamps](#timestamps) |
| Compare a score with THOR's | [Scores](#scores) |

## Commands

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

## Import options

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

### Exit codes

Every `thorlens` command ends with one of these:

| Exit code | Meaning |
|---|---|
| `0` | Success |
| `1` | The command failed, for example on a missing log file, an existing case or an interrupted import. One `Error: ...` line goes to stderr |
| `2` | A mistake in the command line: an unknown command or flag, a missing or invalid value, an invalid combination of flags, or an argument that is not a flag |

With exit code `2` the usage follows for an unknown command or flag, a value of
the wrong type, a missing required flag and an unexpected argument.

## Case names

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

## How an import runs

- **Staged.** The import writes into a hidden staging directory and publishes
  the case only after every file is written and synced to disk. A failed
  import creates no case.
- **Interrupted.** Ctrl-C or `SIGTERM` stops it, deletes the staging
  directory, creates no case and leaves a case that `--replace` would replace
  as it was. A second Ctrl-C or `SIGTERM` exits at once and leaves the staging
  directory ([cleanup](troubleshooting.md#hidden-directories-in-the-cases-directory-use-disk-space)).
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

## THOR 10 logs

**JSON log v2** is the format to use with THOR 10. Lens reads its records as
scan output, not as a forensic timeline:

- Every record is one event at the time THOR logged it (`LOGGED`). The
  timestamps of the assessed file, process or registry key do not position it.
- The object type is the THOR module, such as `Filescan` or `ProcessCheck`, so
  views and MCP tools that select `file`, `process` or `registry` objects do
  not find these events.
- A file import does not track whether v2 scans are complete. Comparisons
  across hosts, which count only complete scans, therefore leave them out. The
  network receiver does track it: it compares THOR's totals in the `Thor Scan
  finished` record with the records it received.
- Search, scores, levels, hostnames, scan IDs and reasons work as for v3.
- Tested with v2 logs that THOR 11 wrote in its legacy formats, not with logs
  of a THOR 10 installation.

**JSON log v1** stores a finding's object and reasons as numbered top-level
fields (`file`, `md5`, `reason_1`, `subscore_1`, …), which Lens does not map. A
record without `log_version` and without the v3 `meta` envelope counts as v1.
An import that includes a v1 file fails and names the file
([fix](troubleshooting.md#importing)).

## Unusual input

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
| A JSON array or a pretty-printed JSON document | Refused; see [Troubleshooting](troubleshooting.md#importing) |

## Timestamps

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

## Scores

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

## Event IDs

Every timeline event has a deterministic `event_id`, so annotations survive a
re-import of unchanged evidence (and [Replacing a case](#replacing-a-case)
keeps the old stores to copy). The ID depends on:

| Input | Detail |
|---|---|
| Stable event fields | The evidence itself |
| The case name | The same case name gives the same IDs |
| The input's name | As recorded in `source_file` and in `meta.json`'s `source_files`. A `.gz`, `.zst` or `.zstd` suffix does not count, so a compressed and a decompressed copy get the same IDs |

### Inputs with the same file name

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

## Replacing a case

`import` refuses a case name that already exists. With `--replace` it imports
into a private staging directory and swaps the result in only when every
write has succeeded. A failed import leaves the existing case as it was.

| Situation | What happens |
|---|---|
| The path is not a THOR Lens case: no `meta.json` file or no `events` folder, a file, or a link | Refused before anything is imported, with or without the flags; nothing is touched ([fix](troubleshooting.md#import-says-the-path-is-not-a-thor-lens-case)) |
| The case's `meta.json` is damaged | It can still be replaced |
| A THOR Lens service or an MCP stdio session (`thorlens serve --mcp-stdio`) has the case open | Refused before anything is imported ([fix](troubleshooting.md#import---replace-says-the-case-is-open)). Stdio sessions of earlier versions take no lock and are not detected |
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
[Architecture](#event-ids)). A record that a newer version imports
differently, for example with another timestamp, gets a new event ID.
