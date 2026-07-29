# Test Data and Audit Fixtures

THOR Lens keeps shared audit-trail fixtures under `testdata/audit/`.

## Committed fixture

The repository includes:

```text
testdata/audit/EC2AMAZ-7OF8JSO_audit_2026-05-29_1439.jsonl.gz
```

It is a compressed THOR audit-trail log from an internal demo system:

- Compressed size: 14,260,956 bytes
- Uncompressed size: 193,406,313 bytes
- JSONL records: 180,013
- SHA-256:
  `214637a29de81cc198c30b0787d0d06d122303859f530b882a53b6ca5df3ce65`

Import it with:

```bash
make build

./thorlens import \
  --log ./testdata/audit/EC2AMAZ-7OF8JSO_audit_2026-05-29_1439.jsonl.gz \
  --case audit-fixture
```

The expected import is 180,013 normalized lines and 286,840 timeline events
with no parse errors.

## Local and large fixtures

Additional `.jsonl.gz` logs may be placed under `testdata/audit/` for local
testing, but they are not automatically shared with colleagues.

Before committing a new fixture:

1. Confirm that redistribution is permitted.
2. Review paths, hostnames, usernames, email addresses, IP addresses, SIDs, and
   command lines for sensitive data.
3. Check the compressed file size.
4. Document its origin, checksum, expected import counts, and intended tests.

GitHub rejects normal Git objects larger than 100 MB. Large fixtures should use
an approved external artifact store or Git LFS rather than regular Git history.

Do not make tests depend on a local-only fixture. Shared tests must either use a
committed fixture or generate their own data.

## Raw JSON and existing cases

THOR Lens v0.3 preserves the complete input record as `raw_record`, which powers
the **Raw JSON** detail tab.

Cases imported by older versions do not contain this field. Re-import the
original audit log with v0.3 or newer to make complete Raw JSON available.

## Integrity check

```bash
shasum -a 256 \
  ./testdata/audit/EC2AMAZ-7OF8JSO_audit_2026-05-29_1439.jsonl.gz
```

The per-fixture metadata is also available in
[`testdata/audit/README.md`](../testdata/audit/README.md).
