# Local audit-trail test data

Audit-trail logs placed in this directory are local development data. Files
matching `*.jsonl`, `*.jsonl.gz`, `*.jsonl.zst`, and `*.jsonl.zstd` are ignored
and are not shared fixtures.
Do not make committed tests depend on them.

Small reviewed YAML ground-truth files may be committed here because they
contain stable object expectations rather than raw evidence. The corresponding
audit log remains local. Release-quality redistributable logs belong under
`demo-logs/` only after privacy, licensing, and redistribution review.

See [`docs/test-data.md`](../../docs/test-data.md) for placement and import
guidance, and [`docs/agents/scenarios.md`](../../docs/agents/scenarios.md#evaluating-an-agent-run)
for the evaluator workflow.
