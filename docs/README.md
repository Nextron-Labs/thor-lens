# THOR Lens Documentation

Start with the project's [README](../README.md): it covers the installation, a
first import and the connection of an AI client. The guides here have the
details, and they describe the current behavior of the application.

| Guide | Covers |
|---|---|
| [Importing logs](importing.md) | The `import` command and its options, case names, unusual input, timestamps and time zones, scores, event IDs, replacing a case |
| [Web interface](timeline-ui.md) | Browser imports, managing cases, every view, exports, the guided tours and the keyboard shortcuts |
| [Running the service](serving.md) | The two modes, the start output, every `serve` option, serving on a network, the container image, health checks |
| [Network ingestion](network-ingestion.md) | Receiving scans over TCP or TLS, their completeness, security, sealing and limits; THOR Thunderstorm |
| [MCP server](MCP.md) | Transports, the setup of local and remote AI clients, every tool, security |
| [Agent configuration](agents/config.md) | Model providers, choosing a model, reliability, limits, redaction and cloud safety |
| [Agent scenarios](agents/scenarios.md) | The scenario format, run limits, structured assessments, editing, running and evaluating |
| [Investigation trace](agents/trace.md) | What a run's trace records, reading, exporting and paging it, retention |
| [HTTP API](http-api.md) | Every route, parameter and status code, and the request checks |
| [Operations](operations.md) | Where the files are, the case layout, upgrade and downgrade, backup, durability, sizing, hardening |
| [Troubleshooting](troubleshooting.md) | Messages and symptoms with their cause and fix |
| [Demo and test logs](test-data.md) | The approved shared audit trail, fixtures, ground truth and raw-record compatibility |
| [Product vision](product-vision.md) | The investigative value of the complete audit timeline, score-guided triage and AI review |
| [Contributing](../CONTRIBUTING.md) | Building, testing and releasing THOR Lens |

The canonical scenario schema is in
[scenarios/README.md](../scenarios/README.md).

## Terms

| Term | Meaning |
|---|---|
| Case | The imported or received logs of one or more systems, with the work done on them. One folder below the cases directory |
| Record | One line of a THOR log |
| Event, timeline row | A record at one of its times. A record that names three times gives three rows |
| Audit trail | The THOR 11 log written with `--audit-trail`. It also holds objects that THOR looked at without a finding |
| Observation time | When THOR looked at an object, as opposed to when something happened to it |
| Score | THOR's rating of an object. A muted rule no longer counts towards it |
| Assessment, verdict | What an AI run (assessment) or an analyst (verdict) concluded about a record |
| Lane | One of the four lists of the Case view: Actionable, Needs review, AI-cleared, Dismissed |
| Receiver | The part of a service that takes scans from THOR over the network |
| Receive session | The records a receiver has taken for one case, stored before they are added to it |
| Projection | Adding received records to the case, so that they can be queried |
| Seal | End the receiving into a case. Its events stay, and no new record is added |
| Population, denominator | The scans that a comparison across hosts can count: complete ones, with a consistent number of records. "On 3 of 40 hosts" is only meaningful against such a number |
| Score shadow | Low-score events that belong to a high-score one and would be missed on their own |
| Case activation | The time from opening a case to closing it. An MCP session belongs to one |
| Scenario | A YAML file that describes an investigation for the built-in agents |

## Runtime components

`thorlens` is the main application. It provides:

- Browser and command-line case import
- Opening, closing, and deleting saved cases
- Web UI
- HTTP API
- MCP server
- Optional THOR JSON Log network receiver
- Agent Management, structured AI assessments, and in-process agent workers
- Four-lane Case review with human-disposition precedence

`thorlens-agents` is an optional standalone CLI for listing, validating, and
running scenarios against a running THOR Lens MCP server, and for evaluating an
attributed run against object-based ground truth. Build it for the current
platform with:

```bash
make build-agents
```

The Agent Management UI does not require the separate binary.
