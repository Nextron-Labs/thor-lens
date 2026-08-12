# THOR Lens Documentation

These documents describe the current THOR Lens v0.4 behavior.

- [Product vision](product-vision.md): the investigative value of the complete
  audit timeline, score-guided triage, and high- and low-score AI review
- [MCP server](MCP.md): transports, tools, resources, and client setup
- [Timeline interface](timeline-ui.md): filters, histogram controls, and event
  details
- [Agent configuration](agents/config.md): providers, default selection,
  reliability controls, limits, and cloud safety
- [Agent scenarios](agents/scenarios.md): mission-based scenario format,
  editor workflow, validation, and execution
- [Demo and test logs](test-data.md): release-log curation, local fixtures,
  importing, and Raw JSON compatibility

## Runtime components

`thorlens` is the main application. It provides:

- Case import
- Web UI
- HTTP API
- MCP server
- Agent Management and in-process agent workers

`thorlens-agents` is an optional standalone CLI for listing, validating, and
running scenarios against a running THOR Lens MCP server. Build it for the
current platform with:

```bash
make build-agents
```

The Agent Management UI does not require the separate binary.
