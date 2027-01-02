# Operating THOR Lens

This page is for whoever runs THOR Lens for others or keeps cases for longer
than one investigation: where the service keeps its files, how to upgrade and
back up, how much disk and memory to plan for, and how to keep the host safe.

## Where the files are

`thorlens serve` resolves its directories once at start, against its working
directory, and names the data directory with what is at its default place
below it:

```text
--- Data ---------------------------------------------------------------------

  /srv/thorlens  (cases/, scenarios/, config/)
```

A directory that an option moved gets a line with its absolute path, and so do
the query resources when `--query-memory-mib` or `--query-temp-dir` set them:

```text
  /srv/thorlens  (scenarios/, config/)
  Cases          /evidence/cases
  Queries        2048 MiB of memory per engine, temporary files in /var/tmp/lens
```

| What | Default | Flag |
|------|---------|------|
| Data directory | the working directory | `--data-dir` |
| Cases | `<data-dir>/cases` | `--cases-dir` |
| Scenarios | `<data-dir>/scenarios` | `--scenario-dir` |
| Agent configuration | `<data-dir>/config/agent_config.yaml`; without it `~/.thorlens-agents/config.yaml`, then built-in defaults | none |
| Query spill files | the operating system's temporary directory | `--query-temp-dir` |

Without `--data-dir` the layout is the one a service started in a repository
checkout has always used. Give a service that runs from a script or a service
manager a `--data-dir`, so that what it reads does not depend on the directory
it was started in.

The built-in scenarios are part of the binary. At start the service writes each
one that is missing to `<scenario-dir>/built-in/`; it never replaces a file that
is there, because an analyst may have edited it. A built-in on disk that differs
from the binary's is kept, and the log says so at start
(`Kept a built-in scenario that differs from this build's`); delete the file to
get this build's version at the next start. If the directory cannot be written,
the log says so (`Could not write the missing built-in scenarios`) and the
service starts with the scenarios that are there.

Each query engine (one per open case, and short-lived ones for scan details and
scan removal) spills to a directory of its own, `thorlens-duckdb-<random>`,
below the query temp directory. DuckDB creates it when a query first needs it
and removes it when the engine closes; a killed process can leave one behind,
which is safe to delete while no THOR Lens runs. On Linux systems whose `/tmp`
is a memory file system (`tmpfs`), set `--query-temp-dir` to a directory on
disk, or spilled queries take memory after all.

Other commands resolve their own paths:

- `thorlens import` writes to `--cases-dir`, default `./cases` in its working
  directory. For a service with a data directory, pass
  `--cases-dir <data-dir>/cases`.
- `thorlens-agents run` reads `--config`, default `./config/agent_config.yaml`
  in its working directory, and does not read `~/.thorlens-agents/config.yaml`.
  `thorlens-agents list` and `validate` need `--scenario-dir` or `--scenario`.

## Case layout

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
  ([details](network-ingestion.md#session-and-storage-model)).
  `thorlens export-logs` and **Operations**
  [hand these logs out](network-ingestion.md#getting-the-received-logs-out).
- **Replaced cases.** `import --replace` keeps the previous case, with the
  same layout, in `cases/.replaced-<name>-<UTC time>/`
  ([Replacing a case](importing.md#replacing-a-case)).
- **The lock.** A case is open in one THOR Lens service at a time. The
  service holds an advisory lock on `.thorlens.lock` from opening the case
  until it closes it or exits. The operating system releases the lock even
  when the process is killed, so the file is never stale. Do not delete it
  while a service runs. For file systems that cannot lock, see
  [Troubleshooting](troubleshooting.md#case-is-already-open-by-another-thor-lens-process).

## Upgrade and downgrade

Every file THOR Lens writes for a case records the format it has, or has the
format of the first release that did. A build upgrades an older file the first
time it opens it and refuses one that a newer build wrote, so that it never
writes to a format it does not know.

| File | Version | A newer build | An older build |
|------|---------|---------------|----------------|
| `annotations.sqlite` | `PRAGMA user_version`, 6 in this release | upgrades it in one transaction when it opens the case | refuses the case: `annotations.sqlite has schema version N, but this THOR Lens build supports versions 0 to M` |
| `agent_status.sqlite` | `PRAGMA user_version`, 1 from this release; 0 before | records the version when it opens the case | refuses the store: the case opens, AI agents are unavailable for it, and the log has `agent_status.sqlite has schema version N…`. Builds before this release do not read the version and open the store |
| `meta.json` | `format_version`, 1 from this release; a file without it has format 1 | reads it; new imports and the network receiver write version 1 | refuses the case: it is missing from the start page, and `--case` fails with `meta.json has format version N…`. Builds before this release ignore the field |
| `events/` (Parquet) | none of its own | reads the events of earlier releases | not checked |
| receive sessions (`cases/.incoming/`) | manifest version 2 | upgrades version 1 when it opens the session | refuses an upgraded session: `unsupported ingestion manifest version 2` |

Event IDs depend on the import, not on the build: a case keeps its IDs until it
is imported again, and a newer build that imports a record differently gives it
a new ID (see [Event IDs](importing.md#event-ids)).

To upgrade:

1. Stop the service (`Ctrl+C` or `SIGTERM`). It closes the open case; agent runs
   still running are recorded as interrupted.
2. Back up the cases, as below. Opening a case with the new build upgrades
   `annotations.sqlite` and `agent_status.sqlite`, and an old build may refuse
   them afterwards. THOR Lens keeps a copy of the first by itself (see
   [Automatic backup](#automatic-backup)), but of nothing else.
3. Replace the binaries and start the service with the same data directory.
   The start output shows the one it uses. The README has the commands for a
   release archive, a checkout and a container
   ([Install and upgrade](../README.md#install-and-upgrade)).

To downgrade, restore the backup that was taken before the upgrade, or keep
opening the upgraded cases with the newer build. A receive session that may go
back to an older build should be sealed before the upgrade.

### Automatic backup

Before an upgrade of its schema changes `annotations.sqlite`, THOR Lens copies
the file to `annotations-backup-v<old version>-<UTC time>.sqlite` in the case
directory, and the log names the copy (`Upgraded annotations.sqlite; …`). If
the copy cannot be written, for example on a full disk, the case does not open
and the file stays as it was. THOR Lens never deletes or replaces these copies;
delete one when you no longer need it. Deleting the case deletes them too.

To open the case with the older build again:

1. Stop THOR Lens.
2. Move `annotations.sqlite`, `annotations.sqlite-wal` and
   `annotations.sqlite-shm` out of the case directory. They hold the work done
   since the upgrade, which the older build cannot read.
3. Copy the backup to `annotations.sqlite` and start the older build.

## Backup and restore

A case is its directory below the cases directory. Back up:

- `meta.json`, `events/`, `ui_config.json` and `import_diagnostics.jsonl`;
- `annotations.sqlite` (the analysts' work, which nothing can re-create) and
  `agent_status.sqlite` (agent runs and traces), each with its `-wal` and `-shm`
  file while the service is stopped;
- for a received case, `.live/` and the receive session `cases/.incoming/<name>/`;
- outside the cases: `config/agent_config.yaml`, which holds API keys, so keep
  the backup as private as the file, and any scenarios analysts edited or added.

Leave out `.thorlens.lock`, and the other hidden directories of the cases
directory unless you mean to keep them (see
[Hidden directories in the cases directory use disk space](troubleshooting.md#hidden-directories-in-the-cases-directory-use-disk-space)).

**With the service stopped**, copy the case directory as it is.

**While the service runs**, the Parquet files and `meta.json` of an imported
case do not change once the import published them, so copy them at any time.
The SQLite stores run in write-ahead-log mode: the newest changes are in the
`-wal` file until a checkpoint, and copying the files one by one can catch them
in the middle of a write. Copy each store with SQLite's backup API instead, for
example with the `sqlite3` shell:

```bash
sqlite3 cases/investigation1/annotations.sqlite ".backup '/backup/investigation1/annotations.sqlite'"
sqlite3 cases/investigation1/agent_status.sqlite ".backup '/backup/investigation1/agent_status.sqlite'"
```

A received case adds batches while it receives; back it up after it was sealed,
or with the service stopped.

To restore, stop the service (or close the case in it), delete the case's
`annotations.sqlite*` and `agent_status.sqlite*` files, and copy the backup into
the case directory.

## Durability

| What | Written | A crash of THOR Lens | A crash of the system or a power loss |
|------|---------|----------------------|----------------------------------------|
| `annotations.sqlite` | each change is one transaction; the log is synced at every commit (`synchronous=FULL`) | loses nothing that was saved | loses nothing that was saved on Linux and Windows; on macOS, see below |
| `agent_status.sqlite` | the log is synced at checkpoints (`synchronous=NORMAL`) | loses nothing | can lose the run updates since the last checkpoint; the database stays consistent |
| `events/`, `meta.json` | staged, synced, and published by one rename | the import or batch is not published | the same |
| `config/agent_config.yaml` | written to a temporary file, synced, and renamed | keeps the old or the new file | the same |

Syncing the annotations log at every commit took 117 µs per write instead of
55 µs (median of seven rounds of 300 tag and comment writes on an Apple SSD);
the analysts' annotations are the only part of a case that cannot be imported
again. On macOS a sync reaches the drive but not necessarily its medium: SQLite
does not use `F_FULLFSYNC`, which took 4.2 ms per write, so a power loss can
still drop the last annotations there. The database stays consistent.

## Sizing

Measured on macOS (Apple Silicon, 15 cores, 24 GiB) with `thorlens import` and
its default of 4 workers, from the THOR v11 audit trail in `testdata/audit/`
(764,338 records, 618 MB of JSON, 68 MB compressed):

| Input | Timeline rows | Case on disk | Import time | Import peak memory |
|-------|---------------|--------------|-------------|--------------------|
| first 200,000 records | 207,518 | 36 MiB | 2.6 s | 278 MiB |
| first 500,000 records | 1,267,995 | 260 MiB | 10.9 s | 467 MiB |
| all 764,338 records | 1,865,314 | 505 MiB | 36 s | 740 MiB |

Plan for about **300 MiB of disk per million timeline rows**. This audit trail
gave 2.4 timeline rows per record, and its case took 0.86 times the size of its
uncompressed JSON. Small cases have a fixed share: a case of 3,836 rows took
3.4 MB. The stores of a case grow with its annotations and agent traces, by a
few hundred KiB for typical work.

Plan for an import peak of about **250 MiB plus 300 MiB per million timeline
rows**. A browser import runs in the service process, so its memory adds to the
service's. The service with the 1,865,314-row case open held 1.24 GiB after the
histograms, the counts, event pages and two full-text searches (5 to 7 s each).
Each query engine may hold up to `--query-memory-mib` before it spills to disk:
half of the memory DuckDB detects by default (the machine's, or a container's
limit), against DuckDB's own default of 80% for every engine.

Free disk space:

- an import stages the new case in the cases directory, so it needs the size of
  the new case, and `import --replace` keeps the previous case as well;
- spilled queries need room in the query temp directory; DuckDB uses at most 90%
  of what is free there;
- the network receiver keeps `--ingest-min-free-mib` (1 GiB) free on the disk of
  the cases directory and pauses receiving below it.

### Sizing a receiver case

Measured on the same machine with `tools/receiver-load`, which sends synthetic
THOR JSON Log v3 scans to the network receiver, one connection per host as
THOR opens it, and then times MCP calls on the case:

```bash
./thorlens serve --data-dir /tmp/lens-load --ingest-listen 127.0.0.1:9443
go run ./tools/receiver-load -hosts 1000 -records 1000 -seal
```

Every scan has 1,000 records of about 730 bytes: 30% findings on a file, with
three timeline rows each and times spread over 90 days, and 70% messages. Real
THOR logs differ: the sample logs of this repository average about 2 KiB per
record. Thirty-two hosts send at a time, as fast as the receiver reads. All
scans arrived complete and count-consistent, and no record was rejected.

| Hosts | Records | Received in | High-score events, open / sealed | Search in one host, open / sealed | Full-text search, open / sealed | Seal | Case on disk | Receive spools | Service memory |
|-------|---------|-------------|----------------------------------|-----------------------------------|---------------------------------|------|--------------|----------------|----------------|
| 50 | 50,000 | 18 s | 34 ms / 12 ms | 45 ms / 11 ms | 45 ms / 33 ms | 0.6 s | 20 MiB | 39 MiB | 1.3 GiB |
| 200 | 200,000 | 68 s | 106 ms / 27 ms | 170 ms / 36 ms | 152 ms / 83 ms | 2.2 s | 83 MiB | 152 MiB | 1.8 GiB |
| 1,000 | 1,000,000 | 5 min 38 s | 112 ms / 82 ms | 169 ms / 123 ms | 360 ms / 336 ms | 10.5 s | 421 MiB | 758 MiB | 2.1 GiB |

The calls are `get_high_score_events` (100 events), `search_events` with a
hostname and a minimum score, and `search_events` with a text that one file of
one host matches, each the median of five; the counts by hostname and object
type took under 30 ms throughout. Records were queryable about 5 seconds after
the last one was received, the delay of the projection (see
[Network ingestion](network-ingestion.md#session-and-storage-model)).

What to plan with:

- **Disk.** About **1.2 GiB per million received records** of this shape: 0.4
  GiB for the case and 0.75 GiB for the receive spools, which stay after the
  seal as the canonical copy. A compaction of the open case and the seal need
  room for a second copy of the case's events for their duration.
- **Receive rate.** About 3,000 records per second here, whatever the number
  of senders: the receiver syncs each group of records to disk before it
  counts them, and a full sync is slow on macOS. The container image on Docker
  Desktop on the same machine received the 200-host population at 19,800
  records per second; its virtual disk does not wait for the physical one, so
  take that as an upper bound. THOR scans run for hours and send as they find,
  so a burst like this one happens only when many scans end together; senders
  then wait for the receiver, they do not lose records.
- **Query time.** It grows with the size of the case, to about a third of a
  second for a full-text search over a million records. A sealed case answers
  faster than an open one.
- **Memory.** 1.3 to 2.1 GiB after these queries. Each query engine may hold
  up to `--query-memory-mib`.

A case that receives a trickle is the harder one for queries, because it
collects a batch of files every few seconds (see
[Network ingestion](network-ingestion.md#session-and-storage-model)). With 100
hosts that sent their 100,000 records over 8 minutes 20 seconds
(`-senders 10 -rate 20`):

| Case | Parquet files | High-score events | Search in one host | Full-text search |
|------|---------------|-------------------|--------------------|------------------|
| Open, without compaction while it receives (earlier versions) | 474 | 257 ms | 385 ms | 367 ms |
| Open, compacted while it receives | 150 | 93 ms | 132 ms | 125 ms |
| Sealed | 10 | 20 ms | 9 ms | 40 ms |

Between two compactions an open case has up to 64 batches of small files more
than it needs, and more while a large case waits for its next compaction. Seal
a receive session that is complete: the sealed case is the fastest.

Not measured: more than 1,000 hosts, logs of real scans at this scale, several
MCP clients at once, and a Linux server with a physical disk.

## Hardening

- **Loopback by default.** The web interface, the HTTP API and MCP listen on
  `127.0.0.1` unless `--bind-address` names another address. Reach them from
  another host through an SSH tunnel ([MCP remote access](MCP.md#remote-access-through-ssh)).
- **The request checks are not authentication.** They refuse requests a web page
  could send from the analyst's browser (see
  [Request checks](http-api.md#request-checks)), but every user and process on
  the host can call the API and MCP, read every case, change annotations and
  delete cases. Run THOR Lens on a host whose local users you trust.
- **Network access.** `--bind-address` beyond loopback makes the API and MCP
  reachable from other systems. Every request then needs the access token, one
  shared secret that gives full access; the connection is not encrypted. Keep
  the token file (`<data-dir>/config/auth-token`) readable by the service
  account only, and use a TLS reverse proxy or an SSH tunnel on a network that
  is not trusted (see
  [Serving on a network](serving.md#serving-on-a-network)).
- **MCP.** Every MCP client on the host has the same access as the web
  interface. `--mcp-port 0` turns MCP off, and with it built-in agent runs; the
  legacy SSE routes are off unless `--mcp-legacy-sse` turns them on.
- **Network receiver.** `--ingest-listen` opens a separate listener that accepts
  every source that reaches it, over TCP without encryption. On any address
  other than loopback, use `--ingest-tls-cert` and `--ingest-tls-key` and
  restrict the senders with `--ingest-allow-cidr` (see
  [Network ingestion](network-ingestion.md)).
- **The key file.** `config/agent_config.yaml` holds the providers' API keys. A
  save writes it with mode `0600`, and makes an existing file that others could
  read private first. The API never returns a key. Prefer `${NAME}` references
  to environment variables over keys in the file (see
  [Agent configuration](agents/config.md)). On Windows the mode only clears the
  read-only attribute: who may read the file is set by the access list of its
  folder, so keep the data directory in the service user's profile or give it an
  access list of its own.
- **Run unprivileged.** THOR Lens needs no administrator rights: run it as a
  user of its own that can write the data directory, the cases directory and
  the query temp directory, and nothing else. Do not run it as `root` to
  receive on a port below 1024; forward that port to an unprivileged one.
- **Directory permissions.** Imported case directories are created readable by
  their owner only; `cases/` and `config/` are created with mode `0755`. Make
  the data directory readable by the service user only (`chmod 700`), since it
  holds evidence and keys.
