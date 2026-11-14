# Demo, reference, and test data

Forensic logs can contain credentials, internal paths, identities, network
addresses, and customer data. Raw evidence is local by default; do not add it to
Git merely because it is useful during development.

## Local audit logs

Place local audit-trail inputs under `testdata/audit/` or
`references/logs/`. The repository ignores JSON/JSONL audit logs in those
locations, including Gzip (`.gz`) and Zstandard (`.zst`, `.zstd`) compressed copies.

Import a local fixture with:

```bash
make build

./thorlens import \
  --log ./testdata/audit/<report>.jsonl.zst \
  --case audit-fixture
```

Do not make a shared automated test depend on an ignored file. Unit and
integration tests should generate minimal evidence at runtime or use an
explicitly reviewed, committed fixture.

`testdata/standard-log-seeds.jsonl` is such a fixture: nine records copied
unchanged from the two local THOR JSON log v3 test scans of throwaway cloud test
hosts, chosen to hold no SIDs, IP addresses, credentials or personal names. The
fuzz targets of the receiver and the normaliser start from them.

## Ground truth

Small YAML files may be committed when they contain reviewable object-based
expectations but no raw evidence. For example,
[`../testdata/audit/arnim-laptop-score-shadow-ground-truth.yaml`](../testdata/audit/arnim-laptop-score-shadow-ground-truth.yaml)
describes seed objects, allowed supporting objects, target groups, and success
criteria for the optional agent-run evaluator. The corresponding raw audit log
remains local.

See [Agent scenarios](agents/scenarios.md#evaluating-an-agent-run) for the
evaluation command and ground-truth contract.

## Reference library

`references/reference-library/` contains committed aggregate statistics,
schema observations, and redacted samples generated from a local audit trail.
The source log under `references/logs/` is ignored. Regeneration and redaction
details are documented in
[`../references/reference-library/README.md`](../references/reference-library/README.md).

Generated samples are development aids, not a substitute for a disclosure and
redistribution review. Recheck them before publishing because pattern-based
redaction cannot guarantee that every sensitive value was recognized.

## Release demo logs

`demo-logs/` is reserved for a curated report that is safe and permitted to
redistribute. No release demo is currently tracked.

Before adding one:

1. Confirm redistribution rights and the intended audience.
2. Review paths, hostnames, usernames, email addresses, IP addresses, SIDs,
   credentials, tokens, URLs, and command lines.
3. Prefer a Zstandard-compressed JSONL file; Gzip is also supported.
4. Record its origin, checksum, expected import counts, and intended use.
5. Narrow the `/demo-logs/` ignore rule to the exact approved artifact.

## Raw-record compatibility

Current imports preserve the complete source line as `raw_record`, which powers
the **Raw JSON** event-detail tab. Older cases without that Parquet column still
open, but complete Raw JSON cannot be reconstructed from the normalized fields.
Re-import the original source log with the current version when that view is
required. `thorlens import --replace` keeps the previous case, with its notes, in
a hidden directory; see [Replacing a case](../README.md#replacing-a-case).
