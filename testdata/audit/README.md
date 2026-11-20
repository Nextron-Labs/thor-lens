# Audit-trail test data

## The approved shared audit trail

`Win-2025-for-th_audit_2026-08-06_1558.jsonl.gz` is the one audit trail
committed here. It is a THOR v11 audit trail of a Windows Server 2025 test host
(`Win-2025-for-th`), written on 2026-08-06, and the maintainers approved it as
shared test data on 2026-11-16.

| | |
|---|---|
| Size | 67,971,041 bytes (Gzip); 618,004,998 bytes and 764,338 records uncompressed |
| SHA-256 | `44fce90a350f8515e6e6a29939de01e21b358d44da60d0e7e8ce62e4f64b6100` |
| Import with THOR Lens 0.7 | 764,338 records, no parse errors; 1,865,314 rows: 1,773,866 timeline points and 91,448 without a timeline time; a case of about 500 MB |

It may be used to:

- import a realistic case for development, manual tests, demonstrations and
  performance measurements;
- make the screenshots and examples in this repository's documentation (the
  README's timeline and Case review screenshots come from it);
- derive small committed fixtures: copy only the records a test needs and
  review them as [`docs/test-data.md`](../../docs/test-data.md) describes.

Committed tests do not read it. A test that did would decompress 618 MB on
every run and would fail in a checkout without the file. It is not a release
demo log either: release archives do not contain it, and `demo-logs/` keeps its
own review.

## Local audit logs

Every other audit-trail log placed in this directory is local development data.
Files matching `*.jsonl`, `*.jsonl.gz`, `*.jsonl.zst`, and `*.jsonl.zstd` are
ignored, except the approved file above, and are not shared fixtures. Do not
make committed tests depend on them.

Small reviewed YAML ground-truth files may be committed here because they
contain stable object expectations rather than raw evidence. The corresponding
audit log remains local. Release-quality redistributable logs belong under
`demo-logs/` only after privacy, licensing, and redistribution review.

See [`docs/test-data.md`](../../docs/test-data.md) for placement and import
guidance, and [`docs/agents/scenarios.md`](../../docs/agents/scenarios.md#evaluating-an-agent-run)
for the evaluator workflow.
