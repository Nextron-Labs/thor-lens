# Network ingestion

THOR Lens can receive THOR 11 JSON Log v3 records, and the JSON Log v2 records
that THOR 10 sends with `--jsonv2`, directly from THOR over a separate Syslog
TCP or TCP-TLS listener. The receiver is optional and disabled
when `--ingest-listen` is omitted. With no receiver configured, the setup page
reports network receiving as disabled while file import and existing-case
workflows continue to work normally. The browser and MCP HTTP endpoints have
their own address, loopback unless `--bind-address` names another one.
Exposing the receiver does not expose case data or MCP. An AI client on
another system can reach MCP through the separate
[SSH-tunnel workflow](MCP.md#remote-access-through-ssh), or directly at a
service that [listens on the network with its access token](serving.md#serving-on-a-network).

The receiver stores accepted records in a durable, append-only receive session
and incrementally projects committed records into a queryable case. As soon as
the first committed batch has been normalized, analysts and MCP clients can
open the case and investigate those records while further scan output arrives.
Finalization is still explicit, but it seals the live case; it is not the point
at which the already received evidence first becomes visible.

## From the first record to the seal

| Stage | What happens |
|---|---|
| Receiving | Records can be queried within seconds, before the scans finish. Each event is valid evidence at once; only the set of scans is still provisional ([status](#what-the-status-means)) |
| First batch | Without `--case`, the case opens by itself and MCP clients can start. The receiver never replaces a case that is already open |
| Restart | Lens resumes the unfinished case, also on a later date, or starts one with the day's name. With several unfinished ones it asks for `--ingest-case` ([details](#session-and-storage-model)) |
| Review | Scans are grouped by host. Keep a failed attempt as context, or delete it for good. A finding that is missing from an incomplete scan does not prove that the host is clean |
| Seal | Receiving stops for every sender, and the case is closed to new records; its events and IDs stay. Receiving starts again only after a restart, into a new case |

Every receiver option is listed under [Options](serving.md#options).

## Start a receiver

Turning the receiver on makes THOR Lens a service (see
[Two modes](serving.md#two-modes)): a workstation works on imported
files and has no receiver. On a single system, the normal local-network
command is intentionally short:

```bash
./thorlens serve --ingest-listen 192.168.178.36:9443
```

When `192.168.178.36` is a private address assigned to a local interface, Lens
uses these receiver defaults:

- the web interface remains at `http://127.0.0.1:8080`;
- cases remain below `./cases/`;
- the preferred destination is `live-thor-network-YYYY-MM-DD`, using the
  local calendar date of the system THOR Lens runs on;
- zone-less timestamps embedded in received log lines are interpreted as UTC;
- transmission uses TCP without TLS encryption when no TLS certificate and key were supplied; and
- any source that can reach the selected address and port may connect unless a
  source CIDR restriction is supplied.

The open receiver default avoids source-network configuration delays during an
incident. It does not make the receiver reachable through interfaces on which
it is not listening, or through firewalls and routes that do not expose the
selected endpoint.

A loopback-only test is equally concise:

```bash
./thorlens serve --ingest-listen 127.0.0.1:9443
```

Override only the values that differ for the investigation:

```bash
./thorlens serve \
  --ingest-listen 192.168.178.36:9443 \
  --ingest-case incident-2026-08-23 \
  --ingest-log-timezone Europe/Berlin
```

Explicit case names, timezones, source CIDR restrictions, and TLS settings take
precedence over the receiver defaults.

### Wildcard, container, and public listeners

Lens cannot reliably infer the reachable destination for a wildcard bind,
hostname, public address, container, VPN, or NAT route. When the bind address is
not itself reachable by senders, provide a sender-facing address. The receiver
remains open to any reachable source unless one or more source CIDR restrictions
are supplied. Without a TLS certificate and key, Lens uses TCP without TLS
encryption. This example both supplies the reachable address and restricts the
source network:

```bash
./thorlens serve \
  --ingest-listen 0.0.0.0:9443 \
  --ingest-sender-address 192.168.178.36:9443 \
  --ingest-allow-cidr 192.168.178.0/24
```

Use TCP-TLS when the route crosses a network that is not fully trusted:

```bash
./thorlens serve \
  --ingest-listen 0.0.0.0:9443 \
  --ingest-sender-address lens.example.org:9443 \
  --ingest-tls-cert ./receiver.crt \
  --ingest-tls-key ./receiver.key \
  --ingest-allow-cidr 10.20.0.0/16
```

`--ingest-listen` controls where Lens binds its receiver socket.
`--ingest-sender-address` is the reachable `host:port` shown to analysts and
used in the copy-ready THOR sender command on the setup page. `0.0.0.0` and
`[::]` are valid bind addresses, but they are not reachable THOR destinations
and are therefore rejected as sender addresses. `--public-host <name>` names
the host alone and keeps the receiver's port; it also completes the addresses
of the web interface and MCP in the start output. If the listen address is
already a concrete reachable address, the sender-address option can be omitted.

This separation is important in a container or behind NAT. Bind the receiver to
`0.0.0.0:<container-port>`, but advertise the DNS name or IP and published port
that source hosts can actually reach. Lens deliberately does not guess this
address: a machine may have several LAN, VPN, container, and public addresses,
and only the operator knows which route THOR hosts use.

TLS authenticates and protects the receiver endpoint; THOR Syslog does not
provide a Lens bearer token or client identity. Without
`--ingest-allow-cidr`, any source that can reach the listener may connect over
either TCP or TCP-TLS. An IPv4 range admits only IPv4 senders and an IPv6 range
only IPv6 senders; a link-local IPv6 sender (`fe80::1%eth0`) matches
`fe80::/10` whatever interface it comes in on. Supply the option repeatedly to
allow several networks, for example:

```bash
  --ingest-allow-cidr 192.168.178.0/24 \
  --ingest-allow-cidr 10.20.0.0/16
```

The open default reduces operational friction during incident response, but it
is not sender authentication. Malformed or unsupported traffic is not imported
as evidence: rejected frames within the 4 MiB record limit are retained in
diagnostic envelopes, and oversized frames are counted and discarded (see
[Sender provenance](#sender-provenance) for what they change). A sender that
constructs valid THOR JSON Log records can still submit them, under any host
name and scan ID, including the finish marker and Report totals that make a
scan look complete. Received records can also contain sensitive host, file,
process, account, and detection data. Use source CIDRs, host firewall rules, or
both when the listener is reachable from a network that is not trusted.

### Sender provenance

Lens cannot authenticate a sender, but it records where each scan came from.
Every scan keeps the address of its first and its last sender (`first_peer`,
`last_peer`, without the port, so a sender that reconnects stays one sender),
and `several_peers` is set once a record of the scan came from another address.
The Receiver panel shows the sender below each scan ID, the receive session
and the sealed case keep these fields, and the service log names every
accepted and denied connection with its address, at most 20 of each a minute
with a count of those left out. A scan fed by several senders is kept, because
a sender may reconnect from another address, but it is not population-eligible:
Lens cannot tell which sender's records made it look complete, so a completion
claim from a second sender never counts. Remove the scan, or seal with partial
permission. Mutual TLS, which would authenticate senders, is not implemented.

A frame that Lens rejects (not a THOR record, truncated, oversized, or not
kept) is charged to the scans its connection carried: they are no longer
population-eligible, the other scans are unaffected, and removing such a scan
clears the cause with it. A frame on a connection that carried no scan, such as
a port probe, is noise: it is counted in `unattributed_frames` and changes no
scan and no seal. A scan's conflicting finish markers, unreadable or
mismatching Report totals, and lines of its spool that recovery cannot read are
its own too. What no scan carries degrades the session health, and
`health_causes` counts it: records that name no host or scan, records refused
by a scan limit, a receipt that stopped after a storage failure and continued
in a later run, and rejected frames found during recovery. **Acknowledge** in
the Receiver panel clears the causes the analyst saw and records who did it
and when in `health_acknowledgements`; a cause that arrived since stays.
Records that name no host or scan still leave completion partial.

The receiver accepts up to 1,024 concurrent senders by default. Size that limit
for the intended assessment population with `--ingest-max-connections`; values
from 1 through 65,536 are accepted. Refused or transport-failed connections are
shown separately from evidence coverage so network noise cannot masquerade as
missing accepted records. A connection that Lens ends itself, because the
service stops or receiving stops, is not a transport error (see
[Session and storage model](#session-and-storage-model)).

One source IP address may hold at most half of these connections, 512 by
default, so that one host, Syslog relay or misbehaving sender cannot take every
connection and turn the rest of the fleet away. The default is half rather than
a few because a NAT gateway or a relay presents a whole site as one address: a
site of up to 512 hosts that scan at once still fits behind one address, and
the other half stays free for every other source. Set it with
`--ingest-max-connections-per-source`, from 1 up to `--ingest-max-connections`.
A connection over either limit is closed at once. One refused for the
per-source limit is counted in `source_limit_refusals` of `GET /api/ingest`
(since the service started), and the service log names its address in
`Network ingestion refused a THOR sender connection: its source address already
holds the connections one source may hold`, at most once a minute per address.
One refused because the receiver holds `--ingest-max-connections` is counted as
a transport error, as before, and logged at most once a minute.

Every open sender connection holds a file descriptor. If the process reaches its
open-file limit, the receiver keeps listening: it retries after a pause that
grows from 5 ms to 1 s, and logs `Network ingestion receiver could not accept a
connection; retrying` at most once a minute. Keep the hard open-file limit
(`ulimit -Hn`) well above `--ingest-max-connections`.

Frame assembly is separately bounded: at most eight frames are assembled at
once into records, an individual record is limited to 4 MiB, and frames that
are still arriving share 32 MiB (eight records). These limits have no option,
except that an `--ingest-max-connections` value below eight lowers the eight
frames and records to that value. A frame takes its
share as its bytes arrive, so a sender that stops in the middle of a frame holds
only what it has sent and does not delay other senders. This holds for an RFC
6587 octet-counted frame as well: the length it declares reserves nothing
until those bytes arrive. An oversized frame is
skipped without being buffered, up to its RFC 6587 length or the next newline,
and the connection continues with the next frame. An oversized frame, or one
that the sender leaves incomplete, is counted as rejected evidence and charged
to the scans of its connection (see [Sender provenance](#sender-provenance))
rather than being ignored. A
frame that is incomplete only because Lens stopped while reading it is not
rejected evidence.

If received log-line content contains timestamps without an offset, set their
case-wide interpretation explicitly when it is not UTC:

```bash
  --ingest-log-timezone Europe/Berlin
```

This setting does not change THOR v3 `meta.time`, timestamps with an explicit
offset, or the typed subject timestamps used by the forensic timeline.

## Configure THOR

THOR's documented Syslog target syntax is:

```text
server:port:format:transport
```

The setup page shows a copy-ready command for each supported source platform.
For the private-interface convenience command above, send JSON over TCP from
the THOR installation directory:

```powershell
.\thor64.exe --remote-log 192.168.178.36:9443:JSON:TCP
```

```bash
sudo ./thor-linux-64 --remote-log 192.168.178.36:9443:JSON:TCP
```

```bash
sudo ./thor-macosx --remote-log 192.168.178.36:9443:JSON:TCP
```

Run the Windows command from an elevated terminal and the Linux or macOS
commands with administrative privileges. For the TLS example, use TCP-TLS in
the same platform-specific command, for example on Linux:

```bash
sudo ./thor-linux-64 --remote-log lens.example.org:9443:JSON:TCPTLS
```

Add `--remote-log` to the normal THOR scan command on the source system; the
executable path and other scan options can stay as usual. `-s` and `--syslog`
are aliases for `--remote-log`, so the equivalent target option is
`--syslog lens.example.org:9443:JSON:TCPTLS`.

THOR 10 names the option `--syslog` and sends the flat JSON Log v1 unless
`--jsonv2` is given, which the receiver rejects; send v2:

```bash
sudo ./thor-linux-64 --syslog 192.168.178.36:9443:JSON:TCP --jsonv2
```

A receiver takes THOR 10 and THOR 11 scans side by side in one case. See
[JSON Log v2](#json-log-v2) for what differs. The setup page shows the THOR 11
command only.

`SYSLOGJSON` is accepted as well. THOR Lens handles newline-delimited TCP
framing and RFC 6587 octet-counted frames. Digits are an RFC 6587 length only
when a space follows them. A line of digits alone is a newline-delimited frame,
and it is rejected like any other line that holds no THOR record.

UDP is deliberately not supported. A receiver cannot reliably detect a lost
UDP datagram, so UDP absence cannot support a defensible completeness claim.

See the official [THOR output options](https://thor-manual.nextron-systems.com/en/latest/usage/output-options.html)
and [JSON Log schema](https://github.com/NextronSystems/jsonlog) for the producer
and record-format specifications.

## What the status means

A receiver that has received nothing shows one line, **No scans received yet**,
with the case the scans arrive in. The received case with its figures, checks
and scan list appears with the first record, or with the first rejected frame.

The setup page keeps four questions separate:

- **Connection and record activity**: whether a sender is connected, and
  separately whether Lens received a record recently. A quiet connection is
  never presented as proof that data or scan work is progressing.
- **Completion evidence**: THOR Lens observed the exact structured
  `Thor Scan finished` message, with its end time, for every identified scan.
- **Coverage**: THOR's reported Assessment and pre-footer Message totals match
  the records received by Lens. For a v2 scan these are THOR's totals of
  alerts, warnings, notices and errors.
- **Receiver health**: Lens recorded no warning that no single scan carries,
  or the analyst acknowledged it. A warning that a scan carries, such as a
  rejected frame on its connection, shows on that scan and makes only it
  ineligible (see [Sender provenance](#sender-provenance)).

A socket close, EOF, inactivity, or service restart never means that THOR
finished. The finish message is evidence reported by the producer; it is not a
schema-level guarantee. Count consistency is additional evidence, not a proof
against every possible upstream loss.

Lens reads a THOR time only when it is RFC 3339 and lies within the years 0000
to 9999 in UTC. A `Thor Scan finished` message with any other `meta.time` or
`end_time` is not completion evidence, also in file imports. A startup message
with such a time sets no startup time, and an error message with one is dated
by its receipt. The record itself is still received and imported.

An accepted and normalized event is valid evidence even while its source scan
is receiving. The provisional part is the scan population: additional findings
may still arrive, so absence from a receiving or partial scan is not negative
evidence. Event rows, details, filters, and MCP results expose the source scan
state without treating the event itself as incomplete.

Normal finalization is available only when completion was reported, the counts
are consistent, and receiver health is clean. Otherwise the analyst must choose
partial finalization explicitly. Before sealing, the setup page groups attempts
by host and shows whether an incomplete or failed attempt has a successful scan
from that same host. The analyst can retain those attempts as context or select
safe cleanup candidates to delete them and seal in one operation.

Case-level host coverage is derived per host, not by treating every scan attempt
as a separate endpoint. If every observed host has at least one population-eligible
completed scan, a retained failed attempt is shown as an additional incomplete
attempt rather than as partial host coverage. A host with no successful completed
scan still produces a prominent partial-host warning. In either case, missing
findings from the incomplete attempt itself are not negative evidence.

## JSON Log v2

THOR 10 sends JSON Log v2 with `--jsonv2`. A v2 record has no `type` and no
`meta` object: `time`, `hostname`, `level`, `module`, `message` and `scanid`
are top-level fields, next to the fields of the module that wrote the record.
The receiver reads it this way:

- **Identity.** `hostname` and `scanid` name the scan. A record with
  `log_version` `v2.x` and no `module` is rejected like any other frame that
  holds no THOR record.
- **Findings and messages.** A record at the level `Alert`, `Warning` or
  `Notice` counts as a finding, with or without a score, because THOR's own
  totals count it so. Every other record is a message.
- **Completion evidence.** The `Report` record `Thor Scan finished` at level
  `Info` with a readable `end_time` and `time`, as for v3.
- **Coverage.** The `Report` records `Results` and `Thor Scan finished` name
  the totals `alerts`, `warnings`, `notices` and `errors`. Lens compares them
  with the records it received at these levels; the errors are counted up to
  the `Results` record. A report whose totals cannot be read leaves the
  coverage unknown.

A received v2 scan therefore reaches the same states as a v3 scan, and a
complete one is eligible for population analysis. What the events hold is
limited as for a v2 file import: one event per record at the time THOR logged
it, with the module as its object type (see
[THOR 10 logs](importing.md#thor-10-logs)).

This follows the v2 logs that THOR 11 writes in its legacy format. It has not
been tested against a THOR 10 installation; if THOR 10 counts its totals
differently, its scans show **count mismatch** and need a partial seal.

## THOR Thunderstorm

A THOR Thunderstorm service scans the files that collectors submit to it. It
can send its log to the receiver like any THOR process: THOR 10 with
`--thunderstorm --jsonv2 --syslog <lens host>:9443:JSON:TCP`, THOR 11 with
`--remote-log <lens host>:9443:JSON:TCP` among the THOR options of
`tools/thunderstorm`. Its stream differs from that of a scan, and the receiver
treats it differently:

- **The service.** The service's own records (startup, the module that takes
  samples, its report) carry the service's host name and scan ID. The receiver
  recognizes a service by that module, `Thunderstorm` in THOR 10 and
  `HTTPServer` in THOR 11, and lists it as **Thunderstorm service** (`kind`
  `thunderstorm_service`). It scanned no host.
- **Collections.** A finding carries the name of the host that submitted the
  file (the collector's `source`) and the scan ID of the service. The receiver
  lists the findings of each submitting host as one **Thunderstorm
  collection** (`kind` `thunderstorm_collection`, with the service's host as
  `service_hostname`).
- **Sample counters.** THOR 11 appends a counter per sample to the scan ID
  (`S-e6Zf4XwENfo-3`). The receiver files such a record under the service's
  scan ID, so that a host is one collection and not one scan per finding. The
  record is stored as it was received; its events carry the scan ID of the
  collection, and the source is marked `sample_scan_ids`. Only the scan ID of
  a service the session has seen is treated this way.

A collection is not a scan of its host. It covers the files a collector
submitted, a file without a finding leaves no record, and the stream names
neither the start nor the end of a collection. Therefore:

- A collection and a service are never eligible for population analysis, and
  their report totals are not compared with their records (coverage
  `unknown`).
- Their completion reads **End not observable** (`completion_not_observable`
  over MCP) instead of **Completion not observed**. A session that holds a
  collection is sealed as a partial case.
- Host coverage leaves out a host that shows nothing but a service, and counts
  the host of a collection as not covered.

Limits and boundaries:

- A collection counts as a scan of the session, which holds 10,000 by default
  (`--ingest-max-scans`). The limit per connection does not apply to the
  connection of a service: it sends the collections of every submitting host
  over one connection, as its normal load. The receiver takes a connection for
  one of a service once it carried a record of a service or of a collection.
- The stream does not separate collection runs. Every run of one host, for as
  long as the service keeps its scan ID, is the same collection.
- A host that submits files under the service's own host name shares the
  service's entry.
- The receiver learns of a service from the records it logs when it starts. A
  stream that begins in the middle, because the service connected to a new
  receive session after its start, is listed as ordinary scans that never
  complete. Within a session the kinds survive a restart of THOR Lens.
- THOR 10 opens its log connection once. If the receiver is not reachable when
  the service starts, THOR logs the failed connection and exports nothing for
  as long as it runs. If the receiver restarts while the service runs, THOR
  10.7.30 does not connect again and logs no error: later findings are only in
  the service's own log files. Start the receiver first, and restart the
  service after a restart of THOR Lens. Whether THOR 11 connects again has not
  been tested.
- A file import of a Thunderstorm log does not form collections: each sample
  ID of a THOR 11 log is a scan identity of its own there.
- The host counts of the receiver panels count host names and include the
  service's.

This was tested with THOR 10.7.30 and THOR 11.0.0-rc.3 on macOS. A
Thunderstorm service that reports the start and the end of a collection run
does not exist yet; the receiver has no rule for such records.

## Session and storage model

One configured receiver represents one future case and can contain many hosts,
connections, and scan IDs. Records are grouped by the v3 `meta.hostname` and
`meta.scan_id`, or the v2 top-level `hostname` and `scanid`, so a reconnect
continues the same logical source while a new scan ID creates a new source.

The destination case is fixed when the service starts. If `--ingest-case` is
omitted, Lens resumes one unfinished automatically managed receive session,
even when the local date changed while the service was stopped. Otherwise it
uses `live-thor-network-YYYY-MM-DD` and adds the first free suffix (`-2`, `-3`,
and so on) when the daily name is already sealed or belongs to another case. If
more than one unfinished automatic session exists, startup stops with a clear
request for an explicit `--ingest-case` rather than merging or abandoning
evidence by guessing. A session whose manifest the receiver cannot read is not
resumed but keeps its name; `--ingest-case` with that name reports why the
receiver refuses it. The Operations page shows the selected case, but does not
allow switching the receiver destination while records may be arriving. This
prevents a single receive session from being split silently across cases. One
case can still receive scans from many hosts concurrently.

A session whose case was published and is gone since is not resumed either: an
earlier version deleted only the case folder, and so does deleting the folder
by hand. Such a session keeps its name and its raw records, and the start logs
where they are. Delete that folder to discard them, or name it with
`--ingest-case` to seal it again, which publishes the case again from those
records. The start output of `serve` says whether the receiver listens and,
when it does not (a sealed session, or one whose seal did not finish), why.
While it listens, the start output shows the THOR call that sends a scan to
it, for Linux, Windows and macOS.

The canonical receive session is stored below, including while its projected
case is available for analysis:

```text
<cases-dir>/.incoming/<ingest-case>/
```

One process at a time receives into a session: it holds an advisory lock on
`.receiver.lock` in that directory, which the operating system releases when the
process ends. A second `serve` for the same session fails with `ingestion session
is already open in another process (held by pid=<pid> started=<time>)`, naming
the process that holds it.

Deleting a received case on the start page deletes its receive session with it:
the raw records, the manifest and the diagnostics in this directory. THOR Lens
moves the session into the case it moves aside for deletion, so a deletion that
stops or fails leaves neither half behind (the next start removes what a
stopped deletion left after a day without writes). A session of the same name
that recorded another session ID is not the case's and is kept. While a
receiver, in this service or another process, has the session open, the case is
not deleted.

On Linux and macOS, the directory and evidence files use owner-only
permissions. On Windows they inherit the access rules of the cases directory;
restrict that directory where other local users must not read them. The manifest
contains relative paths and aggregate evidence state; local filesystem paths
and certificates are not returned by the API, raw records only by the
[download of the received logs](#getting-the-received-logs-out), and peer
addresses only as the first and last sender of each scan.
Received spools remain after publication as the canonical v3 JSON payloads
accepted from the network. Transport framing and Syslog prefixes are removed.
Rejected frames within the record size limit are retained byte-for-byte
inside diagnostic envelopes. Oversized frames are counted and charged like
other rejected frames, but are deliberately not buffered or stored because doing so would
defeat the receiver's memory and disk safety limit. Removal is intentionally
not automatic.

Spool data and its manifest use grouped durable checkpoints (after 256 records
or on a 100 ms cadence). Finalization and orderly shutdown force a checkpoint.
Records keep arriving while a checkpoint syncs the spools and writes the
manifest; only the sender whose record completes a group waits for it. A power
loss can therefore take the records of the checkpoint being written and of the
next group, rather than of one group. Records of different scans are written to
their spools at the same time; those of one scan are written one after another.
A new scan is added to the manifest by the next checkpoint, like its records.
After an interruption, Lens replays complete spool records beyond the last
manifest checkpoint, including the spools of scans that started after it (the
first record of such a spool names its scan), and preserves incomplete tail
bytes as diagnostic evidence; it never truncates that tail silently. A new
spool that holds only the cut-off start of its first record, from which no scan
can be read, is renamed to `<spool>.cut-<id>` next to the spools and counted as
a diagnostic; the scan's next record starts a new spool. The receiver sends no
acknowledgement, so a sender never resends records that a crash lost.

Each scan's spool in `sources/` is named after its host, its scan ID and the
SHA-256 digest of the scan's identity. Sessions that an earlier version
started keep the shorter names it gave their spools. Should the spool a new
scan would get already belong to another scan, which the whole digest makes
practically impossible, Lens refuses that scan's records: each is kept as a
rejected frame with the reason `record refused: another scan's spool already
has the name of this scan's spool`, and the session becomes degraded.

The manifest (`manifest.json`, version 2) holds the session's own state and
names a scan log, `manifest-scans-<id>.jsonl`, with the length that a
checkpoint committed. Each line of the log is the whole state of one scan or
source, and a checkpoint appends only the scans that changed since the
previous one, so what it writes does not grow with the scans a session received
earlier. Once the log has grown to twice what it held after its last
compaction, plus 1 MiB, a checkpoint writes the current state to a new log and
the old one is removed. Lens upgrades a session that an earlier version wrote
(manifest version 1, one file) the first time it opens it. An earlier version
refuses an upgraded session with `unsupported ingestion manifest version 2`
and changes nothing in it.

Stopping the service, **Stop receiving**, or a receive failure, ends the connections of senders
that are still connected. These are not counted as transport errors, and a
frame that Lens was still reading on one of them is discarded rather than kept
as a rejected frame, so it neither changes receiver health nor blocks a clean
seal. Records still in transit are lost all the same, because the sender does
not resend them. A scan that loses records this way shows it in its completion
or coverage: either its finish message never arrives, or THOR's Report totals
no longer match the records received. When the receiver closes, the service log
records one warning, `Network ingestion receiver stopped while THOR senders
were connected; records still in transit were not received`, with the number
of `connections` it ended and of `discarded_frames`. A frame that Lens had
already read when the service stopped is not discarded: it is processed before
the last checkpoint, so a record is stored and a frame that its sender left
incomplete is rejected.

If Lens cannot store received data (a failing disk, or a full one while it
writes a checkpoint; see [Limits on what senders store](#limits-on-what-senders-store)
for a full disk while it writes a record), a spool no longer
matches its checkpoint, or a spool that the checkpoint does not list does not
start with a record of the scan it is named after, it stops receiving from all senders
and the setup page shows **Receiving stopped** (lifecycle `receive_failed`). The data
up to the last checkpoint is kept, and sealing is refused in this state because
the process can no longer checkpoint safely. The service log has the cause; for
a spool that fails validation at startup, it names the spool. Fix the cause and
restart the service: if the spools validate, the session receives again from its last
checkpoint. Receiver health then stays at least degraded, because records sent
while receipt was stopped may be missing, until the analyst acknowledges it
(`receipt_interrupted`, see [Sender provenance](#sender-provenance)). Lens records the stop on the last
checkpoint as it happens, without the records received after that checkpoint,
which the restart replays. If the manifest itself cannot be written, Lens
leaves a `receive-failed` file in the session directory instead, which the next
start moves into the manifest; if neither can be written, it tries once more
when the service stops, so fix the cause before you stop the service where you
can. Only if no attempt succeeds, on a read-only or failing file system for
example, does the restarted session report the health of its last checkpoint,
and the log says so. A session whose seal had already
started is offered for sealing again instead. Sessions that an earlier version
marked `finalization_failed` before any seal started (a receive failure or a
case-name clash) resume the same way.

A case directory that already uses the receiver's case name stops the service
at startup. The clash is checked at every start and is not recorded in the
receive session, so the session starts normally once that directory is renamed
or removed.

Each durable checkpoint is processed by the same normalizer used for file
imports. A complete immutable Parquet batch and matching metadata generation
are published atomically, so an API or MCP operation sees either the previous
generation or the next one, never a half-written update. Lens normalizes,
encodes, writes, syncs and checksums each batch in a staging directory inside
the case's `.live` directory while API and MCP requests go on; they wait only
while Lens moves the finished batch into the case and writes the case
metadata. A batch still staged when the service stops is discarded and staged
again after the next start. A crash is recovered
from source offsets and deterministic batch identities without duplicating
events. Lens verifies the checksums of every committed batch when it opens or
recovers a case; while the case stays open, publishing a batch reads only that
batch's files, not those of every earlier batch. After its first non-empty
batch, the case becomes queryable and—unless
another case is already open—opens automatically for the
Timeline, MCP, and built-in AI workers. This never displaces a case selected
with `--case` or opened in the UI first. Opening Operations never stops receipt
or closes that case. **Close case…**, and **Switch case…**, which closes it
first, keep receipt running
but pause the receiver case's automatic opening for the rest of the process. A case can
still be opened manually to restore MCP access; restarting restores automatic
receiver binding.

Lens collects committed records into larger batches instead of publishing one
per checkpoint: it publishes the waiting records once they amount to 4 MiB, or
5 seconds after it first found them waiting, whichever comes first. Each batch
writes one Parquet file per month its events fall into, and every query reads
every file, so fewer, larger batches keep a long-running case fast. A case
that receives a trickle for hours still collects a batch every few seconds.
Lens therefore compacts an open case while it receives: once the case has 64
batches more than a compaction leaves, it projects the receive session again
into as few batches as one projection writes and swaps them in at once, as a
seal does. Queries and receipt go on meanwhile; records received during a
compaction become queryable after it. Because a compaction reads the whole
session, the next one waits ten times as long as the last one took, and a
minute at least. It needs free disk space for a second copy of the case's
events; one that fails is logged and tried again later, and the case stays as
it is. See [Sizing a receiver case](operations.md#sizing-a-receiver-case) for
what this means for query times. A record
therefore becomes queryable up to about 5 seconds after its checkpoint, plus
the time to normalize the batch; until then the **Network receiver** tab counts
it as processing. The first batch of a case is published at once, so the case
can be opened as soon as records arrive. Sealing projects every committed
record before it publishes the case, a scan removal preview first projects the
waiting records when the case does not hold all of that scan's records yet, and
stopping the service projects the records Lens was holding back. Records
committed but not yet projected when the process ended, for example in a
crash, are projected as soon as the service starts again; the receive session
is their durable copy.

A batch records only its own source ranges and counts. The receiver's
inventory of scans and sources is kept once per case, and each batch names the
inventory it was published with by its checksum, so the metadata of a case
does not grow with its batches times its scans. Cases written by earlier
versions, whose batches each repeat the whole inventory, stay readable and
continue with batches of the current format. An earlier version still opens
such a case for analysis but cannot continue projecting it: it reports the
projection as retrying until a current version resumes it.

Each month's Parquet file of a batch holds its rows in row groups of at most
10,000 rows or about 64 MiB of text, as a file import writes them, so a batch
of wide records needs no more memory than that to write. A batch lists the
same files as before, and an earlier version reads it like any other. One
record yields at most 64 timeline rows; a record that names more times keeps
the rows of its first 64 and gets a `row_limit` import diagnostic, as in a file
import.

If Lens cannot process a committed checkpoint into the case, it keeps the
received data and retries. Until a retry succeeds, the **Network receiver** tab
shows **Newly received records are not ready for analysis** below its
counters, `GET /api/ingest` reports `projection_status: "retrying"` with an
explanation in `projection_error`, and the service log names the cause.
Each retry waits twice as long as the one before, from 250 milliseconds up to
30 seconds, and a success resets the wait. Meanwhile `GET /api/ingest` also
reports how many attempts failed in a row in `projection_failures` and when
Lens tries again in `projection_retry_at`. After you fix the cause, such as a
full disk or a case directory Lens cannot write to, processing resumes at the
next retry, within 30 seconds. A retry checks the case's checksums without
holding up API and MCP requests. When the receiver's case cannot be opened
automatically, Lens retries that the same way.

Finalizing stops that session from accepting more data, projects any remaining
committed records, compacts the case, and seals the existing case metadata.
Compacting matters for a case that received its records in many small batches:
Lens projects the receive session again into as few batches as one projection
writes, each from up to 64 MiB of received data, and swaps them in at once, so
that queries open far fewer files. It runs while API and MCP requests go on,
the events and their IDs stay the same, and so do their tags and comments. If
compacting fails, for example for lack of disk space, the case is sealed with
the batches it has. The seal does not otherwise re-import or replace the case,
and an already open timeline does not need to be reopened.
Sealing is refused with `409 Conflict` while any THOR sender is connected, and
the setup page keeps its seal button disabled until the last connection ends.
Lens does not close a connection because it is idle; to seal while a sender or
Syslog relay keeps its connection open, stop receiving first (see below). Once Lens accepts a seal request, the seal runs to completion even if the
browser tab is closed or reloaded; it is bounded at 30 minutes. Stopping the
service does not cancel a running seal either: the stop waits for it, unlike a
browser import, which it cancels. A seal that fails is shown as **Sealing
failed** and can be tried again, as can one that a crash or `kill -9`
interrupted, after the next start. A seal request that
arrives once the service has begun to stop is refused with `409 Conflict` and
changes nothing; the session can be sealed after the next start. So is a seal
while a browser upload or import is running: receipt goes on, no scan is
removed, and the seal can be tried again once the import has ended. While a
seal runs, browser uploads and opening, closing or deleting a case wait for it.

The receiver's controls (its status, the THOR sender instructions, the received
scans with **Delete scan**, and the seal) are on the start page's **Network
receiver** tab and, while the receiver's case is open, in **Operations**, where
the case opens when it opens itself. While another case is open, Operations
shows only the receiver's status and names its case. **Stop receiving and seal
case** always asks for confirmation. The dialog names the hosts received with
the number of scans from each, and says that receipt stops for every sender:
the seal closes the service's listener, so senders are refused until THOR Lens
restarts, and the restarted receiver writes to a new case (with
`--ingest-case`, name a new one). A session that is not complete is reviewed
in the same dialog before it can be sealed as partial.

A connection is idle once it has carried no frame for a minute: no record is
being read on it, and the last one ended a minute ago or longer. A THOR scan
that has finished but keeps its connection, or a Syslog relay, is idle; so can
be a running scan whose modules are quiet. `idle_connections` in
`GET /api/ingest` counts the idle connections, and a seal refused because of
connected senders says how many are idle and names the hosts whose scans they
carried. **Stop receiving** on the **Network receiver** tab
(`POST /api/ingest/stop`) asks for confirmation, then closes the listener and
every sender connection without sealing, and the case can be sealed next. A
record that a sender was still sending is discarded, as when the service stops,
and records it had not sent yet are not received; the service log has one
warning with the number of `connections` closed and `discarded_frames`.
Receiving cannot be resumed in the same process: `GET /api/ingest` reports
`receipt_stopped: true` and `accepting: false`, and the next start of THOR Lens
receives into the same session again unless it has been sealed. After Stop
receiving, and after a seal, Lens no longer listens, so a THOR sender that
reconnects has its connection refused and what it sends then is not received.

### Limits on what senders store

A sender chooses the hosts, scan IDs, levels and texts its records carry, so
the receiver bounds what it keeps of them. A record's `meta.level`, and the
keys of the counts in THOR's Report records, count under the levels those
Report records count: alerts, warnings, notices, infos and errors. Any other
level, an empty one included, counts as `unknown`. The record itself is stored
as it was sent, so the Timeline shows its level unchanged; a scan whose Report
does not count the same levels shows a count mismatch. The last error text that
the receiver keeps for a scan is cut to 1 KiB. Host names (255 bytes) and scan
IDs (512 bytes) were bounded before.

A session holds at most 10,000 scans (`--ingest-max-scans`), the largest
population the receiver's cost tests cover, and one connection carries at most
1,000 of them (`--ingest-max-scans-per-connection`). A THOR process sends its
scan over a connection of its own; the per-connection limit leaves room for a
Syslog relay that forwards many hosts, while one connection cannot fill more
than a tenth of a session. A [Thunderstorm service](#thor-thunderstorm) sends
the collections of all submitting hosts over one connection; its connection is
bound by the session limit alone. The limit per connection guards against a
sender that invents scans by mistake, not against one that means to: such a
sender can open several connections, and can send what a service sends. A record of a scan beyond either limit is refused:
it is kept as a receiver diagnostic whose reason names the limit, counted as a
rejected frame and in `limits.refused_records` of `GET /api/ingest`, and the
session becomes degraded. The refusal is not remembered: once there is room,
for example after a scan was removed, the scan's next record is received.
Removed scans do not count.

A connection whose first line is an HTTP request, as from a browser that
opened the receiver port, is not a sender. The receiver answers it with
`400 Bad Request` and a sentence that names the port's purpose, closes it,
counts one transport error and logs the peer; none of its lines is kept, so a
stray browser does not open a receiver case that holds only its header lines.

Rejected frames are kept in `receiver-diagnostics.jsonl` up to 64 MiB
(`--ingest-max-diagnostics-mib`). Past that, a rejected frame is still counted
and charged, but its bytes are not kept; `limits.unstored_diagnostics`
counts these frames, and the session keeps the count across restarts.

Receipt pauses while the session stores as many bytes as
`--ingest-max-session-mib` allows (no limit by default), while the disk of the
cases directory has less than `--ingest-min-free-mib` free (1,024 MiB by
default), and after a spool write found the disk full. A pause holds senders
instead of refusing their records: their connections stay open and their next
frame waits unread, so TCP flow control slows them down and nothing they send
is lost to the pause. The **Network receiver** panel shows **Receiving paused**
with the reason, `GET /api/ingest` sets `limits.paused` and
`limits.pause_reason`, and the service log records the pause and the
resumption. Receipt resumes by itself, within 100 ms, once the disk has room
again or removing scans brought the session under its byte limit. Sealing still
waits until every sender has disconnected. The limits are checked between
frames, so the session can pass its byte limit by the frames in progress, at
most eight of 4 MiB by default. The record whose write found the disk full is
counted as a rejected frame that was not kept: THOR does not resend it. A
checkpoint that cannot be written on a full disk stops receipt as described
above, which a restart resumes once there is room.

### Getting the received logs out

The receive spools are the THOR logs of the case: one JSON Lines file per
scan, each line one record as THOR sent it, without the transport framing, a
Syslog prefix or insignificant space. A THOR 10 record stays a JSON Log v2
record. They are kept whether or not anyone asks for them, because THOR Lens
rebuilds the case from them, so they cost no extra disk space. Other tools can
read them, and `thorlens import` imports them again.

Use one of these to get them, rather than reading `sources/` directly: the
spool names carry a digest, and a spool can hold bytes beyond the last
checkpoint while a scan is being received.

- In the web interface, **Operations** lists the scans of the open case with a
  download per scan and **Download all logs**, a ZIP archive with one file per
  scan. The start page's **Network receiver** tab has the same for the case
  the receiver writes to.
- On the command line, `export-logs` copies them to a folder:

  ```bash
  thorlens export-logs --case live-thor-network-2026-11-20 --out ./thor-logs
  thorlens export-logs --case incident-42 --out ./thor-logs --host SRV-DC01
  docker exec thor-lens thorlens export-logs --case incident-42 --out /data/export
  ```

  `--data-dir` and `--cases-dir` name the cases as they do for `serve`, also
  from `THORLENS_DATA_DIR` and `THORLENS_CASES_DIR`. `--host` limits the export
  to the scans of a host and can be repeated. A file that already exists in
  the folder is refused, and nothing is written, unless `--overwrite` is given.

A file is named `<host>_<scan ID>.jsonl`; characters other than letters,
digits, `.`, `_` and `-` become `_`, and a second scan that would get the same
name gets `_2` before the extension. Records that named no host or no scan ID
are in `unidentified-records.jsonl`. Both ways read the last committed
checkpoint, take no lock and change nothing, so they work while the service
receives into the case (each log then ends with the last record of that
checkpoint) and after the case was sealed. A deleted scan has no log, and
deleting the case deletes the logs with it: export them first if they are
needed afterwards. Rejected frames are not part of the logs; they stay in
`receiver-diagnostics.jsonl` of the session.

### Received scan management

The setup page distinguishes **Hosts** from **Scans observed**. One host can
contribute several scan IDs, for example after an interrupted THOR start was
retried. The scrollable received-scans table shows the hostname and scan ID,
the start of the scan as THOR reported it, when its last record arrived (how
long ago, above the time of day), its runtime, the module that runs with how
many of the scan's modules are done ([How far a scan is](#how-far-a-scan-is)),
the record count, the size of the scan's log, the completion state with the
latest THOR error message, and the download of the log. The arrow at the
start of a row opens the scan's
[system and scan details](#system-and-scan-details). A scan is **Complete** once THOR's closing record has arrived. A scan
without a THOR startup record starts with its first received record. The
runtime of a finished scan reaches from its start to the end THOR reported;
that of a scan without an end reaches to its last record: **so far** while its
sender is connected, **to last record** once it is not. The **Overview** of
Operations shows the same table for the open case, with the most recent scans
first.

### Live view

**Live view**, a section of Operations for a case that was received over the
network, draws the receiver as a picture: THOR Lens in the middle, each host
that sent a scan around it, and a line from each host to the service. It reads
the same receiver status as the tables, every 2.5 seconds while it is open.

![Live view: the service in the middle and eleven invented hosts around it, sending, quiet, without data, stopped after an error and complete](../images/live-view.png)

A host stands for all scans it sent and shows the one that sends or is
connected, else the one that sent last, so that a finished scan leads over an
earlier attempt that broke off; `+1` beside its name counts the others. The line of a host says what
its scan does:

| Link | Meaning |
| --- | --- |
| **Sending** (accent, solid) | A record of an unfinished scan arrived in the last 5 minutes. Dots run along the line towards the service while records arrive, closer together and faster the more records a second. |
| **Connected, quiet** (grey, solid) | The connection is open, and no record arrived for 5 minutes. THOR sends nothing while a module has nothing to report, so a long file scan can look like this. |
| **No data** (grey, dashed) | No connection and no record for 5 minutes, and THOR reported no end. |
| **Error** (red, dashed) | As **No data**, and the scan's last message was an error. |
| **Complete** (faint, green dot) | THOR's closing record has arrived. |

The service in the middle shows the records and bytes of the case, the records
a second of all hosts with their course over the last readings, how many hosts
are in each state, the address THOR sends to, and the state of MCP with its
active requests and AI workers. Rates are measured in the browser between two
readings of the status, so they start at zero when the view opens.

With **Details**, a host is a card with its operating system (an icon, from
the platform THOR's `System Information` record names), its state and module,
records, log size and rate, its alerts, warnings and notices, and how far its
scan is: a bar with one segment for each module of the scan, and the count
beside it (`6/10`). See [How far a scan is](#how-far-a-scan-is).
**Names only** shows each host as its name with a state dot. When the window
cannot hold all hosts in the chosen form, hosts show less (a card with the
state, a name, a dot); beyond a few hundred hosts the view draws the hosts that
send first, then those that sent last, and says how many it leaves out.
**Received scans** always lists all.

Selecting a host opens its details over the canvas: system, THOR version,
sender address, scan ID, start, last record, runtime, records, log size,
findings, the modules of the scan in THOR's order (finished, running, not
started), the [system and scan details](#system-and-scan-details) of the scan,
the host's other scans, and the download of the scan's log. Escape closes them.

The receiver records the platform and the THOR version as records arrive
(`os_family`, `os_name` and `thor_version` of a scan in `GET /api/ingest`). A
JSON log v2 record carries no platform object, so a THOR 10 scan shows a
generic icon.

### How far a scan is

THOR reports no percentage of a scan, and it says what it needs to count
modules. Its `Scan Information` record, written before the first module
starts, lists the modules the scan runs (`active_modules`, 10 for a default
THOR 11 scan of a mounted image), and every module writes `Starting module`
and `Finished module`. THOR runs its modules one after another. The receiver
keeps the three lists for each scan (`active_modules`, `running_modules` and
`finished_modules` in `GET /api/ingest`, each at most 64 names), and the
interface shows them as:

- the **Module** column of the scan tables: the module that runs, and
  `6 of 10 modules` below it;
- the bar and the count on a host's card in the live view;
- the list of modules in a host's details, each finished, running or not
  started.

The count says how many modules are done, **not how long the others take**:
`Filescan` is usually the last module and takes most of a scan's time, so a
scan can stand at 9 of 10 for hours. Features such as `Eventlog` or `WER` send
records while a module runs; they are no modules and are not counted. A scan
that announced no modules (a THOR 10 scan, whose JSON log v2 has no such list)
shows how many modules finished, without a total. A scan received by an earlier
version of THOR Lens shows no progress.

### System and scan details

The first column of every scan table opens, below the row of a scan, what the
scan said before its first module started. The details of a host in the live
view show the same. THOR Lens reads it from the head of the scan's stored log
when it is opened, so it is there for every scan whose log is, also one
received by an earlier version and one in a sealed case:

![System and scan details below the row of a received scan: system, scan, network addresses, volumes, command line, outputs and active modules of an invented host](../images/scan-details.png)

- **Startup warnings**: the warnings and errors of the start, such as a scan
  that was started without full access to the disk.
- **System**: host name, domain, system type, operating system, architecture,
  kernel, processor and logical CPUs, memory, uptime at the start, time zone,
  language.
- **Scan**: THOR version, build, signature and Sigma rule versions, the account
  THOR ran as and whether it was **elevated** (a scan that was not is marked),
  the THOR directory, threads, CPU, memory and file size limits, timeout, and
  the type, owner and validity of the license.
- **Network addresses**: each interface with a routable address, with its MAC
  address. Interfaces with only a link-local address are counted, not listed.
- **Volumes**: each local or network mount point with its file system and
  device. THOR 11.0 sends no size of a volume; a version that does has it
  shown.
- **Command line**, **Outputs**, **Active modules**, **Active features** and
  **Disabled components** with THOR's reason.
- **Other startup messages**, closed at first: loaded rule sets and IOC files,
  excludes, ThorDB.

THOR sends its `system information` and `THOR invocation information` objects
as they are in its version and on its platform. A field that this list does not
name is shown too, under its own name, so nothing THOR says there is left out.
Two things are: the value of a command-line argument whose name contains
`key`, `token`, `passw`, `secret` or `credential` reads `(not shown)`, and the
hash of the license is dropped. Both stay in the downloaded log. A THOR 10
scan carries no such objects; its startup messages are listed instead.

#### Identify an incomplete attempt

The green coverage banner inside an open case answers whether every observed
host has at least one usable completed scan. It does not identify which retained
attempt is incomplete, because the same host may also have a successful retry.

1. Open **Operations** from the case header.
2. Review the **Network receiver** status and counters.
3. In **Received scans** (while the receiver writes to the case) or **Scans in
   this case** (a case received earlier), find **Completion not observed** or a
   reported error state.
4. Use that row's hostname and scan ID to distinguish the failed attempt from a
   completed retry for the same host. The row also shows its last receipt time,
   record count, and latest THOR error when one was received.

An incomplete attempt can be retained without making host coverage partial when
that host has another complete scan. Population analysis still treats the two
scan attempts separately: absence from an incomplete scan is never negative
evidence.

![Network receiver: received scans with their module progress, among them a complete scan, running scans and a Thunderstorm service with a collection](../images/network-receiver.png)

Any accidentally included scan can be deleted while the receiver case remains
open, including one for which THOR reported completion. **Delete scan** first
previews the exact number of affected events and then requires a separate
confirmation; the deletion cannot be undone. It deletes the scan's stored log
from the disk as well, and the confirmation says so: download or export the
log first if it is still needed.
Deletion remains unavailable while a sender connection is associated with that
scan, or while an AI run is active for the case. It is also blocked while
saved work that still stands refers to an event from the scan, and the refusal
names each kind with the number of the scan's events it refers to and how to
release it:

| Kind | Released by |
|---|---|
| Comments: the analyst's, and AI comments that no run wrote | Deleting them in the event's Comments tab |
| Analyst tags and bookmarks | Removing them in the event's details |
| Saved selections | Removing the events from the selection |
| An analyst verdict (dismissed or confirmed) | Restoring the event to the case or withdrawing the confirmation |
| AI run results: AI tags and bookmarks, comments a run wrote, assessments and their evidence, the seed, parent and evidence events of their provenance, and the investigation trace of the run | Undoing the run's changes on the Agents page |

History blocks nothing: deleted comments, the `Human decision:` comments that
record a verdict, a withdrawn verdict, a reverted or dry-run assessment, the
provenance of an undone run and the trace of an undone or dry run. Earlier
versions counted all of it, so one comment, or one past AI run, kept a scan
from ever being deleted. That history stays in the case after the deletion,
with the IDs of events that no longer exist: no view of the evidence shows it,
the agent run history still lists it, and a deleted comment of the scan can
no longer be restored.

On confirmation, Lens rebuilds the queryable case atomically from the remaining
receive spools. Other scans can continue to receive records during that work.
The deleted scan is tombstoned before its projection is rebuilt, so replaying
or reconnecting with the same hostname and scan ID cannot silently restore it.
Records that arrive for the deleted scan afterwards are dropped; the receive
session's manifest counts them for that scan, but the setup page and
`GET /api/ingest` do not show that count.
If Lens stops before the rebuilt case is published, or the rebuild fails after
the deletion can no longer be rolled back, the next live projection update
finishes the rebuild.
Its protected receive spool is discarded only after the new case generation is
published successfully.
A discard that fails, or that a stopped process never reached, is tried again at
the next start, when the interrupted rebuild finishes, and after the next scan
deletion. The deletion's answer then carries a `warning`, which the dialog
shows instead of reporting a clean deletion.

The seal action can combine several already previewed removals with finalization
in one request. Lens revalidates every scan, confirmation token, active
connection, annotation reference, and active-agent guard before changing any
scan. It also checks that the seal would be accepted once those scans are
gone, and refuses the request with `409 Conflict` before removing anything
when it would not: when the remaining scans are incomplete and the request
does not allow a partial seal, when no received records would remain, or
while any sender is connected. It then removes the confirmed set in one
durable receiver checkpoint, rebuilds the live projection once, and seals only
after cleanup succeeds. While the cleanup and the seal run, Lens takes no new
sender connection: a sender that connects meanwhile waits, and is turned away
once the seal has stopped receipt, as after any seal. If the cleanup fails or
the seal is refused before receipt stops, Lens takes the waiting sender instead
and receives what it sent. This
supports the common workflow of removing failed attempts after successful
same-host retries without a sequence of separate rebuilds. One seal removes at
most 256 scans. When more attempts qualify, the review checks and offers the
first 256 in the order it lists them; delete the others under **Received
scans** before sealing, or keep them.

After a receive case is sealed, a later receiver without an explicit case name
uses the next free daily suffix. Use `--ingest-case` when separate populations
need stable, meaningful names. A new name follows the rules of `import --case`:
no path separators, no `< > : " | ? * [ ] =`, no trailing period, and no Windows
device name such as `CON`. A receive session or case that already uses a name,
for example one started by an older version, keeps it. The configured case
name is reserved while its receiver session exists, so a browser import cannot
silently take the same destination.

## Local API

The browser uses these loopback-only control-plane endpoints:

- `GET /api/ingest` returns the redacted receiver and session status, named
  by an `ETag`. A request whose `If-None-Match` lists that ETag gets
  `304 Not Modified` without a body while the status is unchanged. The
  Receiver panel polls this way, so it downloads the scan list again only
  after the status changed.
- `POST /api/ingest/finalize` finalizes normally with an `allow_partial`
  decision. It may include previously previewed cleanup confirmations:

  ```json
  {
    "allow_partial": false,
    "cleanup_scans": [
      {"scan_ref": "scan-…", "confirmation_token": "…"}
    ]
  }
  ```

  Every cleanup entry is prevalidated before any is removed. A stale, blocked,
  connected, or referenced scan prevents both cleanup and finalization. So
  does a seal that would be refused once the selected scans are gone
  (`409 Conflict`: incomplete remaining scans with `allow_partial: false`, no
  remaining records, or a connected sender). A seal while a browser upload or
  import is running is refused with `409 Conflict` before receipt stops or
  any scan is removed, with or without cleanup.
  `cleanup_scans` holds at most 256 entries; a longer list is refused with
  `400 Bad Request` before anything changes.
- `POST /api/ingest/scans/{scan_ref}/removal-preview` checks whether a
  disconnected scan can be removed and returns a short-lived
  confirmation token plus its impact.
- `DELETE /api/ingest/scans/{scan_ref}` removes the previewed scan when the
  unchanged confirmation token is supplied with `If-Match`. A scan that
  received records after its preview, even while the removal is checking the
  token, is not removed: the request answers `412 Precondition Failed`, and a
  new preview is needed.
- `GET /api/cases/{name}/received-logs` lists the THOR logs the case was
  received as: `location` (the folder below the cases directory), the total
  `records` and `bytes`, and per log `file_name`, `hostname`, `scan_id`,
  `scan_ref`, `records` and `bytes` as of the last checkpoint. A case without
  a receive session answers `404 Not Found`.
- `GET /api/cases/{name}/received-logs/files/{file_name}` downloads one log
  (`application/x-ndjson`), and `GET /api/cases/{name}/received-logs/archive`
  all of them as a ZIP archive, `<case>-thor-logs.zip`. Both are attachments
  that a browser link saves without a script. They need the access token of a
  service like every other request.
- `GET /api/cases/{name}/received-logs/files/{file_name}/init` answers with
  what the scan of that log said before its first module started
  ([System and scan details](#system-and-scan-details)): `system` and `scan`,
  THOR's `system information` and `THOR invocation information` objects as it
  sent them, the second without the values of secret arguments and the license
  hash; `disabled_components`; and `messages`, the other startup messages with
  `time`, `level`, `module`, `message` and small `fields`, at most 300
  (`more_messages` says that there were more). It reads the head of the log:
  at most 2000 records or 8 MiB, up to the first `Starting module`.
- `POST /api/ingest/stop` stops receiving without sealing: it closes the
  listener and every sender connection and returns the status, as
  `GET /api/ingest` does. A receiver that is not receiving is left as it is.
- `POST /api/ingest/health/acknowledge` acknowledges the session-level health
  causes the analyst saw, `{"causes": {"refused_records": 2}}` as
  `session.health_causes` gave them, and returns the receiver state. Lens
  clears up to that many of each cause, records the acknowledgement with its
  time in `session.health_acknowledgements`, and keeps the session degraded
  for causes that arrived since. It answers `409 Conflict` when the health is
  not degraded, none of the causes is current, or the receiver case is not open.

The mutation endpoints use the same setup-mutation protection as browser case
operations. These endpoints are a local control plane; THOR sends evidence to
the separate TCP/TLS listener, not to the HTTP API.

## Current boundaries

- Input is limited to THOR JSON Log v3 (`v3.x`) and v2 (`v2.x`) records.
  JSON Log v1, text, CEF and key-value Syslog are rejected.
- Records become queryable after their durable receive checkpoint has been
  normalized into an immutable live batch, up to about 5 seconds after the
  checkpoint (see above). They are not exposed from an uncommitted socket
  buffer or partial frame.
- The receiver reports what Lens observed. It does not claim that THOR is still
  running, failed, or reached a percentage of completion.
- TCP provides ordered delivery and backpressure, but native Syslog has no
  application-level receipt acknowledgement. THOR's report totals and the
  receiver health fields must therefore remain visible in completeness-sensitive
  population analysis.
- The receiver defaults zone-less embedded log-line timestamps to UTC. A
  timezone override is case-wide. Reports from hosts that encode different
  implicit local zones should be collected into separately configured cases or
  use timestamps with explicit offsets.
