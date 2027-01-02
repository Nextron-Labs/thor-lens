# Troubleshooting

Find the message or the symptom in the group it belongs to. Longer cases have
a section of their own below the tables.

- [Building and starting](#building-and-starting)
- [Importing](#importing)
- [Receiving scans](#receiving-scans)
- [AI agents](#ai-agents)
- [API and MCP clients](#api-and-mcp-clients)
- [Cases and their files](#cases-and-their-files)

## Building and starting

| Symptom | Cause | Fix |
|---|---|---|
| The build fails: Go, Node.js or a C compiler is missing | The toolchain is not installed | See [Build from source](../CONTRIBUTING.md#build-from-source) |
| `web interface address 127.0.0.1:8080 is already in use` | Another process holds the port. `serve` binds its ports first, so nothing was opened or changed | Stop that process, or use another port: `./thorlens serve --case ./cases/demo --port 9000` |
| The browser still shows an older UI | The web interface is embedded in the binary; a running process keeps the old one | Stop the process, start the new `./thorlens serve`, reload the tab (hard refresh if needed) |
| The page says the binary was built without its web interface | Built with `go build` or `go install`; the log has the same warning | `make build` in a checkout, then restart. `make build-backend` only embeds a UI that `make build` or `make build-frontend` built before |

## Importing

| Symptom | Cause | Fix |
|---|---|---|
| `unsupported JSON document format: expected newline-delimited JSON objects` | A JSON array or one pretty-printed object (first line `{` alone, `[`, `[{` or `[]`), also next to other files | Convert it: `jq -c '.[]' in.json > out.jsonl` |
| `no THOR records found` | No line is a THOR record, such as a text log, HTML report or CSV. The error lists each file with its lines and detected format | Import THOR's JSON or JSONL output |
| `THOR JSON log v1 is not supported: write JSON log v2 with THOR 10 (--jsonfile --jsonv2) or scan with THOR 11` | A THOR 10 log in the flat v1 schema (`"log_version":"v1.0.0"` or none), also next to other files | Scan again with THOR 10 and `--jsonfile --jsonv2`, or with THOR 11 ([formats](../README.md#supported-log-formats)). A v1 record inside a v2 or v3 log only becomes an unparsed record |
| `UTF-16 input is not supported; convert to UTF-8` | A UTF-16 byte order mark, as Windows PowerShell's `>` writes it | `iconv -f UTF-16 -t UTF-8 in.jsonl > out.jsonl` |
| `binary input is not supported: ...` | NUL bytes inside lines of the first 8 KiB: an archive when the message names one, such as `the content is a ZIP archive` (`.tar.gz` collections too); otherwise not text, or UTF-16 or UTF-32 without byte order mark | Unpack the THOR log and import it, or convert: `iconv -f UTF-16LE -t UTF-8 in.jsonl > out.jsonl` |
| `<path> is not a regular file (pipes and devices are not supported)` | A named pipe, `/dev/stdin`, `<(...)`, a device or a directory | Write the data to a file first (`some-command > audit.jsonl`) |
| The import is slow | Too few workers | `--workers 8` |
| Tags and comments are missing after `import --replace` | The old case is kept in `.replaced-<name>-<UTC time>` next to the new one, unless `--discard-previous` deleted it | Copy the notes over: [Replacing a case](importing.md#replacing-a-case) |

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

## Receiving scans

| Symptom | Cause | Fix |
|---|---|---|
| **Newly received records are not ready for analysis**; `GET /api/ingest` reports `projection_status: "retrying"` | Lens cannot add received records to the case, for example a full disk or a case directory that is not writable. The records wait in the receive session | Fix the cause the service log names. Retries start after 250 ms and double up to 30 s (`projection_failures`, `projection_retry_at`); the next one catches up. Queries keep working |
| The receiver shows **Receiving paused** | The session reached `--ingest-max-session-mib`, the disk has less than `--ingest-min-free-mib` free, or a write found it full (`session.limits.pause_reason`). Senders stay connected | Free disk space or remove received scans the case does not need; receiving resumes by itself. Restart to change a limit ([limits](network-ingestion.md#limits-on-what-senders-store)) |

## AI agents

| Symptom | Cause | Fix |
|---|---|---|
| An agent run does not start: `429` or "agent runs are active" | `--max-agent-runs` runs (default 4) are active, paused and stopping runs included | Wait for one to end or stop one. A batch needs a free place per scenario. Or restart with a higher `--max-agent-runs` |
| An agent run fails at once: "the model provider cannot serve this run" | The provider refused the first call (`HTTP 401`: API key; `403`: access to the model; `404` or an unknown model: model name or base URL) or failed five in a row (`402` for missing credit, `429`, `5xx`, no answer) | Fix the agent configuration (**Agents → Configure LLM**) or the provider account, then start again |

## API and MCP clients

| Symptom | Cause | Fix |
|---|---|---|
| An API request answers `403` or `415` | A missing `X-THOR-Lens-Request: 1` or `Content-Type: application/json` | Send the headers ([Request checks](http-api.md#request-checks)) |
| A `403` that names `127.0.0.1, localhost or [::1]` | The request used another host name, such as a reverse proxy or a hosts-file alias | Connect through `127.0.0.1` or `localhost`, directly or through an SSH tunnel |
| A web page cannot call the API or MCP | It is on another origin, which another local port is too | Not possible by design; call the API from a script |
| An MCP client on the same system cannot connect | Wrong endpoint, or no case is open | Use `http://127.0.0.1:8080/mcp` and open a case |
| An MCP client on another system cannot connect | THOR Lens listens on loopback only, or the tunnel is down | Use an [SSH tunnel](MCP.md#remote-access-through-ssh), keep it open and check that its local port is free. `ExitOnForwardFailure=yes` reports a failed forward |
| An MCP client that speaks only SSE cannot connect | The legacy SSE routes are off | Start `serve` with `--mcp-legacy-sse`, then use `GET /mcp/sse` and `POST /mcp/message?sessionId=...` |
| A stdio client cannot start THOR Lens | A wrong path | Give valid paths to the binary and the case |

## Cases and their files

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
([Automatic backup](operations.md#automatic-backup)).

| Message | Meaning | Fix |
|---|---|---|
| `upgrade annotations schema: database is locked`, `attempt to write a readonly database` | The upgrade failed; the case did not open, and the file is as it was | Fix the cause, such as another program writing to the file, and open again. For a read-only file, make `annotations.sqlite` and its `-wal` and `-shm` files writable |
| `back up annotations.sqlite before the upgrade of its schema: …` | The copy could not be written; the case did not open, and the file is as it was | Free disk space, or make the case directory writable, and open again |
| `annotations.sqlite has schema version N, but this THOR Lens build supports versions 0 to M` | A newer build wrote the file; this build changes nothing, because it could lose the newer data | Open the case with the newer build, or go back to the [automatic backup](operations.md#automatic-backup) |
| Log: `Opened a read-only annotations.sqlite without recording its schema version` | Read-only storage, current schema | The case opens for viewing; annotation changes fail. The next opening with write access records the version |
| Log: `Opened a read-only annotations.sqlite without upgrading its schema` | Read-only storage at schema version 1 | The case opens for viewing; version 2 only adds an analyst's confirmed verdict |

Opening a case writes the newest schema the build has: version 2 for confirmed
verdicts, 3 for the origin of exclusion filters and for deleted comments, 4
for tag merges, 5 for muted rules, 6 for rules muted on one host. Older builds
refuse the case afterwards.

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
