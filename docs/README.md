# THOR Lens Documentation

These documents describe the current application behavior. The project-level
[`README.md`](../README.md) is the best starting point for installation, import,
and day-to-day use; the pages here cover individual subsystems in more detail.
Its [Supported log formats](../README.md#supported-log-formats) table names
every THOR output and whether THOR Lens reads it as a file or over the network,
and [Two modes](../README.md#two-modes) compares the workstation and the
service mode.

- [Product vision](product-vision.md): the investigative value of the complete
  audit timeline, score-guided triage, structured verdicts, and high- and
  low-score AI review
- [MCP server](MCP.md): transports, local and SSH-tunneled remote client setup,
  tools, resources, and security considerations
- [HTTP API](http-api.md): every route, parameter and status code of the
  local HTTP API, and the request checks
- [Network ingestion](network-ingestion.md): direct THOR TCP/TLS reception,
  completeness semantics, security, finalization, and operational limits
- [Timeline interface](timeline-ui.md): the guided tours for new users,
  filters, histogram controls, and event inspection, assessment-aware Case
  lanes, exports, and keyboard controls
- [Agent configuration](agents/config.md): providers, default selection,
  reliability controls, limits, and cloud safety
- [Agent scenarios](agents/scenarios.md): mission-based scenario format,
  structured assessment and deduplication behavior, editor workflow,
  execution, and run evaluation
- [Investigation trace](agents/trace.md): what a run's trace records, reading
  and exporting it, retention, and paging it over the HTTP API
- [Demo and test logs](test-data.md): the approved shared audit trail,
  release-log curation, local fixtures, importing, ground truth, and raw-record
  compatibility
- [Operations](operations.md): the data directory, upgrade and downgrade,
  backup, durability, sizing, and hardening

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
