# Demo and Test Logs

## Release demo logs

`demo-logs/` is reserved for a curated, realistic audit-trail report that can be
distributed with THOR Lens.

The previous constructed sample reports have been removed while a more
representative demo report is prepared. The directory remains ignored until
that replacement has been reviewed and approved for redistribution.

Before adding a release demo log:

1. Confirm that redistribution is permitted.
2. Review paths, hostnames, usernames, email addresses, IP addresses, SIDs,
   credentials, tokens, and command lines for sensitive data.
3. Prefer a gzip-compressed `.jsonl.gz` file.
4. Document its origin, checksum, expected import counts, and intended use.
5. Remove or narrow the `demo-logs/` ignore rule so only the approved fixture is
   tracked.

## Local audit fixtures

Developers can place local `.jsonl` and `.jsonl.gz` files under
`testdata/audit/`. These files are ignored and must not be treated as shared
fixtures.

Do not make automated tests depend on a local-only log. Shared tests must use an
approved committed fixture or generate their own data.

Import a local fixture with:

```bash
make build

./thorlens import \
  --log ./testdata/audit/<report>.jsonl.gz \
  --case audit-fixture
```

## Raw JSON and existing cases

THOR Lens v0.3 preserves the complete input record as `raw_record`, which powers
the **Raw JSON** detail tab.

Cases imported by older versions do not contain this field. Re-import the
original audit log with v0.3 or newer to make complete Raw JSON available.
