# Running the service

How `thorlens serve` starts, every option it takes, and how to open it to
other systems: on a network, in a container, and to a health check. Where it
keeps its files, backups, sizing and hardening are in
[Operations](operations.md).

| You want to | Read |
|---|---|
| Know which mode runs, and why | [Two modes](#two-modes) |
| Look up an option | [Options](#options) |
| Let other systems reach the web interface or MCP | [Serving on a network](#serving-on-a-network) |
| Run THOR Lens in Docker | [Container image](#container-image) |
| Receive scans over the network | [Network ingestion](network-ingestion.md) |
| Check from outside that the service runs | [Monitoring the service](#monitoring-the-service) |

## Two modes

THOR Lens is one program with two modes. The mode is not a setting: it
follows from the options of `thorlens serve`.

![Workstation or service, THOR Lens at a glance: the two modes compared by typical use, start, evidence, who reaches them, sign-in, AI clients, start page and what only each has, above what both share](../images/modes-compared.svg)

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

## Starting

| Command | Result |
|---|---|
| `./thorlens serve` | The start page at `http://127.0.0.1:8080`: import logs, open saved cases |
| `./thorlens serve --case ./cases/investigation1` | Opens that case at once. For `serve`, `--case` is the case directory, not its name |
| `./thorlens serve --port 9090 --cases-dir ./investigations` | Another port and cases directory |
| `./thorlens info` | Prints the [start output](#start-output) again |

- **Loopback.** The web interface and MCP listen on `127.0.0.1` by default,
  because they read evidence and change annotations. From another system, use
  an [SSH tunnel](MCP.md#remote-access-through-ssh) or
  [`--bind-address` with the access token](#serving-on-a-network). The network
  receiver is a separate listener and opens neither.
- **Data directory.** Cases, scenarios and the agent configuration live below
  the working directory, or below `--data-dir`. `serve` names that directory
  at start ([Operations](operations.md#where-the-files-are)).
- **Environment.** Every option can also be set as `THORLENS_<OPTION>`, such
  as `THORLENS_PORT=9090` ([details](#container-image)).

## Start output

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
  Other clients  any client that speaks Streamable HTTP; see https://github.com/Nextron-Labs/thor-lens/blob/master/docs/MCP.md

--- Data ---------------------------------------------------------------------

  /home/analyst/thor-lens  (cases/, scenarios/, config/)

==============================================================================
```

| Part | When it appears |
|---|---|
| Load a THOR log | No case is open. The `Shell` line uploads a log, imports it and opens the case in one request; replace the case name and the file, and keep `case_name` before `file` |
| The case | `--case` is given. MCP is ready at once |
| Cases of another THOR Lens folder | A workstation has no cases, and a release folder next to its data directory has some, as after an [upgrade](../README.md#upgrade). It names the folder and the command that starts THOR Lens with it |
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

## Options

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

**Network receiver** ([details](network-ingestion.md))

| Option | Default | Description |
|---|---|---|
| `--ingest-listen` | Off | Turns the TCP/TLS receiver on at this address. Without `--case`, its destination case opens after the first queryable batch |
| `--ingest-sender-address` | The listen address | `host:port` that THOR senders reach, when it differs from the bind address: wildcard binds, containers, NAT |
| `--ingest-case` | Resumed, or `live-thor-network-YYYY-MM-DD` | Destination case. Without it, Lens resumes one unfinished automatically managed receive case or starts the daily name, with `-2`, `-3` and so on when needed. A new name follows the [case name rules](importing.md#case-names) |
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

## Serving on a network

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
| Start output | The start that writes a new token shows it; later starts show it only on a terminal (below) |

A later start whose output goes to a container log or a service journal names
the token file and the command that reads it, such as `docker exec 3f2a9c1b7d4e
cat /data/config/auth-token` (outside a container: `cat <file>`). A token from
`THORLENS_AUTH_TOKEN` is never shown.

```bash
curl -H "Authorization: Bearer $THORLENS_AUTH_TOKEN" http://lens.example.org:8080/api/app-state
```

> [!WARNING]
> The token is the only protection of the cases: whoever has it can read every
> case, change annotations and delete cases. Failed attempts are not counted
> or slowed down, so a supplied token must be long. **The connection is not
> encrypted.** On a network that is not trusted, keep the service on loopback
> behind a reverse proxy that terminates TLS, or use an
> [SSH tunnel](MCP.md#remote-access-through-ssh).

**`--no-auth`** is for a container whose port is published on the host's
loopback only (`docker run -p 127.0.0.1:8080:8080`). The service listens on
`0.0.0.0` inside the container but answers only requests addressed to
`127.0.0.1`, `localhost` or `[::1]`. That check is not authentication: never
combine `--no-auth` with a port that other systems can reach.

## Container image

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
| Restrict senders | Restrict the published port with the host's firewall, or use `THORLENS_INGEST_ALLOW_CIDR` where the container sees the senders' addresses (below) |
| Import files | Mount the logs and import them into the volume (below). The case appears under **Open a case** |
| AI workers | `thorlens-agents` and the built-in workers are in the image. Their configuration, `/data/config/agent_config.yaml`, is written by **Agents** in the web interface; the model runs elsewhere |
| Bind mount at `/data` | Must be writable by user `10001`. A named volume needs nothing |
| Encryption | Neither port is encrypted by default. Put a TLS reverse proxy in front of port 8080, and give the receiver `THORLENS_INGEST_TLS_CERT` and `THORLENS_INGEST_TLS_KEY` |
| Health | The image's health check asks `/healthz`, which needs no token |
| Version | `docker build --build-arg THORLENS_VERSION=0.13.0 -t thor-lens:0.13.0 .` sets the version the binaries and the web interface show. The build needs the Go module proxy and the npm registry |

With Docker Desktop and some network modes, the receiver sees Docker's gateway
address instead of the sender's, so `THORLENS_INGEST_ALLOW_CIDR` cannot tell
senders apart. Lens attributes records by the hostname and scan ID in them, not
by the sender's address.

To import files into the volume of a container:

```bash
docker run -d --name thor-lens -p 8080:8080 -v thor-lens-data:/data -v "$PWD/logs:/import:ro" thor-lens
docker exec thor-lens thorlens import --log /import/host1_thor_audit.jsonl.zst --case incident-1
```

## Monitoring the service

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
