# Local audit-trail test data

Audit-trail logs are not tracked in the THOR Lens repository. The shared
gzip-compressed fixtures are maintained with Git LFS in the private
[`Nextron-Labs/thor-sample-reports`](https://github.com/Nextron-Labs/thor-sample-reports/tree/main/audit-trail-logs)
repository.

Copy fixtures from that repository into this directory for local testing.
Files matching `*.jsonl` and `*.jsonl.gz` remain ignored here.

See [`docs/test-data.md`](../../docs/test-data.md) for setup, integrity
information, and import commands.
