# THOR Lens

THOR Lens turns the logs of [THOR](https://www.nextron-systems.com/thor/), the
forensic scanner by Nextron Systems, into a timeline you can investigate.

You load the logs of one or more scanned systems into a **case**. THOR Lens
puts every timestamp in them on one timeline, keeps your tags, comments and
verdicts apart from the unchanged evidence, and lets AI clients work on the
same case. It runs on your own computer or as a service for a team.

| | |
|---|---|
| ![THOR Lens timeline explorer: the histogram of a case above its table of events](images/timeline-explorer.png) **Timeline** | ![THOR Lens Case review: events with an analyst's verdicts, comments and tags](images/case-review.png) **Case review** |

Both pictures show the [sample audit trail][sample] of a test system.

- [Quick Start](#quick-start)
- [Two Modes](#two-modes): on your computer, or as a service
- [Demo Video](#demo-video)
- [Install and Upgrade](#install-and-upgrade)
- [Supported Log Formats](#supported-log-formats)
- [Import Logs](#import-logs)
- [Receive Scans over the Network](#receive-scans-over-the-network)
- [Investigate](#investigate)
- [Connect AI](#connect-ai)
- [Common Problems](#common-problems)
- [Documentation](#documentation)

## Quick Start

1. **Download** the archive for your platform from the
   [releases](https://github.com/Nextron-Labs/thor-lens/releases) and unpack
   it: Linux amd64, Windows amd64 or macOS on Apple silicon. On macOS, first
   [allow the program](#install-a-release).
2. **Start** THOR Lens in the unpacked folder:

   ```bash
   ./thorlens serve --data-dir ~/thorlens-data
   ```

   On Windows, in PowerShell:

   ```powershell
   .\thorlens.exe serve --data-dir $HOME\thorlens-data
   ```

3. **Open** [http://127.0.0.1:8080](http://127.0.0.1:8080) and choose **Import
   logs**. Select one or more THOR logs, check the suggested case name and
   start the import. The timeline opens when it is done.

No THOR log at hand? Try the [sample audit trail][sample] of a Windows Server
test system (68 MB).

To continue later, start THOR Lens with the same `--data-dir` and choose
**Open case**. The menu on the case name closes or switches the case.

## Two Modes

THOR Lens is one program. The options of `thorlens serve` decide whether it
runs as a workstation or as a service.

![The two modes of THOR Lens: a workstation in blue, a service in green, on one shared core](images/modes.svg)

| You want to | Mode | Start |
|---|---|---|
| Examine THOR logs that you have as files | Workstation | `./thorlens serve`, then **Import logs** |
| Let an AI client on your computer work on a case | Workstation | `./thorlens serve`, then **Connect AI** |
| Collect the scans of many systems while THOR runs on them | Service | The [container](#run-it-as-a-container), or `--ingest-listen` |
| Give a team, or AI agents on other systems, access to a case | Service | The [container](#run-it-as-a-container), or `--bind-address` |

A workstation is reached from its own system only and has no login. A service
that other systems reach asks for an access token. More:
[Two modes in detail][modes].

## Demo Video

Both modes in 10:43 minutes, with captions and no sound, in THOR Lens 0.10.

https://github.com/user-attachments/assets/44ce648d-aab6-4c35-a3b7-8369417e502f

The first part shows a service that receives the scans of ten invented hosts.
The second part shows a workstation: an import, the Timeline and the System
view, muting a noisy rule, an AI investigation, the exports and the Case view.

## Install and Upgrade

### Install a release

1. **Download** the archive for your platform and `SHA256SUMS` from the
   [releases](https://github.com/Nextron-Labs/thor-lens/releases).
2. **Check** the archive (`shasum -a 256` instead of `sha256sum` on macOS):

   ```bash
   sha256sum --check --ignore-missing SHA256SUMS
   ```

   On Windows, compare the output of `Get-FileHash <archive>` with the file.
3. **Unpack** it. Each version gets a folder of its own, such as
   `thorlens_0.13.0_linux_amd64`.
4. **Allow** it on macOS, which blocks a downloaded program that is not signed
   and notarized. The release notes say whether the binaries are signed. If
   they are not:

   ```bash
   xattr -dr com.apple.quarantine thorlens_0.13.0_darwin_arm64
   ```

5. **Start** it with a data directory outside of its folder:

   ```bash
   ./thorlens serve --data-dir ~/thorlens-data
   ```

The data directory holds the cases, scenarios and AI settings. Without
`--data-dir` they go into the folder you start THOR Lens in, and the next
version, in its own folder, does not see them.

### Run it as a container

The image runs THOR Lens as a service. It is not in a registry yet, so build it
from a checkout:

```bash
git clone https://github.com/Nextron-Labs/thor-lens.git
cd thor-lens
docker build -t thor-lens .
docker run -d --name thor-lens -p 8080:8080 -p 9443:9443 -v thor-lens-data:/data thor-lens
docker logs thor-lens
```

The log shows the access token and the commands that send scans and connect AI
clients. Sign in at `http://<docker host>:8080` with the token. Port `9443`
receives the scans. Neither port is encrypted by default: see
[Container image][container] for TLS and all settings.

### Build from source

With Go 1.26, a C compiler and Node.js, `make build` in a checkout builds
`./thorlens`. [CONTRIBUTING.md][contributing] has the exact versions and the
setup for each platform.

### Upgrade

Read **Before upgrading** in the release notes, stop THOR Lens (`Ctrl+C`), and
[back up][backup] the cases that matter. Then:

| Installed as | Upgrade |
|---|---|
| Release, with `--data-dir` | Unpack the new version and start it with the same `--data-dir` |
| Release, without `--data-dir` | Unpack the new version and start it with `--data-dir <old folder>`, or move the data out first (below) |
| Checkout | `git pull`, `make build` and start again. The cases stay in `./cases` |
| Container | `git pull`, build the image, replace the container and keep the volume (below) |

A new version that has no cases, but finds some in a `thorlens_…` folder next
to its own, shows the command that opens them.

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
[Upgrade and downgrade][downgrade].

## Supported Log Formats

THOR Lens reads the JSON logs of THOR, one record per line, plain or compressed
with Gzip or Zstandard. It detects the format from the content.

| Format | How THOR writes it | Import a file | Receive over the network |
|---|---|---|---|
| THOR 11 audit trail | With `--audit-trail`, as `<hostname>_thor_audit_<time>.jsonl.zst` | **Yes**, the fullest timeline | No, THOR writes it to a file only |
| THOR 11 JSON log (v3) | By default, as `<hostname>_thor_<time>.jsonl` | **Yes** | **Yes** |
| THOR 10 JSON log v2 | With `--jsonfile --jsonv2` | **Yes**, [with limits][thor10] | **Yes**, with the same limits |
| THOR 10 JSON log v1 | With `--jsonfile` alone | No | No |
| THOR 10 audit trail | With `--audit-trail` (experimental) | No | No |
| Text log | THOR 10 by default; THOR 11 with `--text` | No | No |
| Syslog as `DEFAULT`, `CEF` or `SYSLOGKV`, or over UDP | With `--syslog` or `--remote-log` | Not a file | No |
| HTML report, hash list, statistics CSV | Next to the logs | No | No |

- **Best choice.** With THOR 11, add `--audit-trail`: it also records what THOR
  looked at without a finding. The default JSON log holds the findings and
  THOR's messages.
- **THOR 10.** Every record of a v2 log is one event at the time THOR logged
  it, not at the times of the file or process it is about.
- **THOR Thunderstorm.** The receiver also takes the log of a
  [Thunderstorm service][thunderstorm].

## Import Logs

In the browser, choose **Import logs** on the start page. All files of one
import form one case, so you can review several hosts together.

On the command line:

```bash
# One log
./thorlens import --log host1.jsonl --case incident-1 --cases-dir ~/thorlens-data/cases

# Several hosts in one case
./thorlens import --log host1.jsonl --log host2.jsonl --case incident-1 --cases-dir ~/thorlens-data/cases

# Every log in a folder
./thorlens import --log-dir ./scan-outputs --case incident-1 --cases-dir ~/thorlens-data/cases

# Open the case
./thorlens serve --data-dir ~/thorlens-data --case ~/thorlens-data/cases/incident-1
```

A case name that exists is refused. `--replace` imports the case again and
keeps the old one in a hidden folder, with its tags and comments; the new case
starts without them.

[Importing logs][importing] covers all options, timestamps and time zones,
scores, unusual files, and how to carry notes over to a replaced case.

## Receive Scans over the Network

As a service, THOR Lens takes scans directly from THOR while they run. You can
query the case within seconds, before the scans finish.

1. Start the receiver on an address the scanned systems reach:

   ```bash
   ./thorlens serve --data-dir ~/thorlens-data --ingest-listen 192.168.178.36:9443
   ```

2. Point THOR 11 at it, on Linux for example:

   ```bash
   sudo ./thor-linux-64 --remote-log 192.168.178.36:9443:JSON:TCP
   ```

   With THOR 10, use `--syslog 192.168.178.36:9443:JSON:TCP --jsonv2`.
3. Follow the scans in **Operations**. When all are complete, **Stop receiving
   and seal case** closes the case to new records.

> [!WARNING]
> By default every system that reaches the receiver can send records, without
> encryption. On a network you do not trust, use TLS and restrict the senders
> with `--ingest-allow-cidr`; see [Network ingestion][ingestion].

| | |
|---|---|
| ![THOR Lens service start page: the mode, the open case, and where THOR and AI clients connect](images/service-start.png) **Service start page** | ![THOR Lens network receiver: received scans with their module progress, among them a complete scan, running scans and a Thunderstorm service with a collection](images/network-receiver.png) **Network receiver** |
| ![THOR Lens scan details: below the row of a received scan, the system it ran on and how THOR was started](images/scan-details.png) **System and scan details** | ![THOR Lens live view: the service in the middle and the hosts that send scans around it, sending, quiet, without data, stopped after an error and complete](images/live-view.png) **Live view** |

The hosts in these pictures, their systems and findings are invented.

The web interface stays on `127.0.0.1` unless `--bind-address` opens it to
other systems, which then need the access token. See
[Serving on a network][network].

## Investigate

| View | What it is for |
|---|---|
| **Timeline** | See what happened when: a histogram, filters, search and every event in order |
| **Case** | Review findings: what needs a decision, what AI cleared, what you dismissed. Exports to CSV and HTML |
| **System** | Look at one system: its process tree, files and registry as far as the log names them, services, tasks, connections, users and more |
| **Rules** | See which THOR rules matched most, and mute a noisy one in the whole case or on one host |
| **Agents** | Run AI investigations, follow them and undo their changes |
| **Operations** | Check the case, the receiver and the AI connections |

A short tour explains each view the first time you open it; **Tour** in the
status bar shows it again. The [web interface guide][ui] describes every view
and all [keyboard shortcuts][keys].

## Connect AI

There are two ways to let AI work on a case. Both can add tags and comments,
and neither changes the evidence.

> [!IMPORTANT]
> Either way, evidence from the case goes to the AI model you use. If it is a
> cloud model, check the provider's retention terms and your rules for handling
> case data first. The built-in agents can mask host names, user names, paths
> and IP addresses.

### Your own AI client

AI clients such as Claude Code and Codex connect through the Model Context
Protocol (MCP). Open a case, then run one of these:

```bash
claude mcp add --transport http --scope project thor-lens http://127.0.0.1:8080/mcp
codex mcp add thor-lens --url http://127.0.0.1:8080/mcp
```

**Connect AI** on the start page shows the setup for other clients, for a
client on another system, and for a service with an access token. More: the
[MCP guide][mcp], and [shorter tool lists][catalogues] for a model with a small
context window.

### Built-in agents

**Agents** in the web interface runs prepared investigations, for example a
search for persistence mechanisms, and stores a verdict with its reasons for
each event it assessed. Set up a model under **Agents → Configure LLM**: OpenAI,
Anthropic, OpenRouter, Ollama, or a local server that speaks the OpenAI chat
API. More: [models and data handling][agent-config] and
[investigation scenarios][scenarios].

## Common Problems

| Problem | Fix |
|---|---|
| Port 8080 is already in use | Start with another port, such as `--port 9000` |
| My cases are gone after an upgrade | Start with the old folder as `--data-dir`; see [Upgrade](#upgrade) |
| `no THOR records found` | The file is a text log, HTML report or CSV. Import THOR's JSON log |
| `THOR JSON log v1 is not supported` | Scan again with `--jsonfile --jsonv2`, or with THOR 11 |
| The browser shows an older interface | Restart THOR Lens and reload the page |
| An AI client cannot connect | Open a case first. From another system, use an [SSH tunnel][tunnel] |

All messages and their fixes are in [Troubleshooting][trouble].

## Documentation

| Guide | Read it to |
|---|---|
| [Importing logs][importing] | Import from the command line, and understand times and scores |
| [Web interface][ui] | Use each view, the filters, the exports and the shortcuts |
| [Running the service][serving] | Look up `serve` options, open it to a network, run the container |
| [Network ingestion][ingestion] | Receive scans from THOR and THOR Thunderstorm |
| [MCP server][mcp] | Connect AI clients, and look up every tool |
| [Agent configuration][agent-config], [scenarios][scenarios], [traces][trace] | Set up models, write investigations, and follow what a run did |
| [HTTP API][api] | Write scripts against THOR Lens |
| [Operations][operations] | Back up, upgrade, size and harden an installation |
| [Troubleshooting][trouble] | Find the fix for a message |
| [Contributing][contributing] | Build, test and release THOR Lens |

The [documentation index][index] lists everything and explains the
[terms][terms] the guides use.

## License

See [LICENSE](LICENSE) for details.

<!-- Full addresses, because a release archive holds this file without docs/. -->

[agent-config]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/agents/config.md
[api]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/http-api.md
[backup]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/operations.md#backup-and-restore
[catalogues]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/MCP.md#shorter-catalogues
[container]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/serving.md#container-image
[contributing]: https://github.com/Nextron-Labs/thor-lens/blob/master/CONTRIBUTING.md
[downgrade]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/operations.md#upgrade-and-downgrade
[importing]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/importing.md
[index]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/README.md
[ingestion]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/network-ingestion.md
[keys]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/timeline-ui.md#keyboard-shortcuts
[mcp]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/MCP.md
[modes]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/serving.md#two-modes
[network]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/serving.md#serving-on-a-network
[operations]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/operations.md
[sample]: https://github.com/Nextron-Labs/thor-lens/blob/master/testdata/audit/README.md#the-approved-shared-audit-trail
[scenarios]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/agents/scenarios.md
[serving]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/serving.md
[terms]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/README.md#terms
[thor10]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/importing.md#thor-10-logs
[thunderstorm]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/network-ingestion.md#thor-thunderstorm
[trace]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/agents/trace.md
[trouble]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/troubleshooting.md
[tunnel]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/MCP.md#remote-access-through-ssh
[ui]: https://github.com/Nextron-Labs/thor-lens/blob/master/docs/timeline-ui.md
