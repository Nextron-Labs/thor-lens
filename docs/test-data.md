# Test Data and Audit Fixtures

THOR Lens keeps local audit-trail fixtures under `testdata/audit/`, but does not
track the log files in this repository.

Shared gzip-compressed fixtures are maintained with Git LFS in the private
[`Nextron-Labs/thor-sample-reports`](https://github.com/Nextron-Labs/thor-sample-reports/tree/main/audit-trail-logs)
repository.

## Fetching the fixtures

```bash
git lfs install
git clone https://github.com/Nextron-Labs/thor-sample-reports.git

mkdir -p ./testdata/audit
cp ./thor-sample-reports/audit-trail-logs/*.jsonl.gz ./testdata/audit/
```

Both `demo-logs/` and local `testdata/audit/*.jsonl` or `*.jsonl.gz` files are
ignored by THOR Lens.

## Available fixtures

### Sanitized EC2 audit trail

```text
testdata/audit/EC2AMAZ-7OF8JSO_audit_2026-05-29_1439.jsonl.gz
```

- Compressed size: 14,292,745 bytes
- Uncompressed size: 193,406,301 bytes
- JSONL records: 180,013
- SHA-256:
  `c044e88c4fef57e2181192b7e997a34954916bc98bb8dbcf2393fa72b105f94f`

Import it with:

```bash
make build

./thorlens import \
  --log ./testdata/audit/EC2AMAZ-7OF8JSO_audit_2026-05-29_1439.jsonl.gz \
  --case audit-fixture
```

The expected import is 180,013 normalized lines and 286,840 timeline events
with no parse errors.

The fixture comes from a disposable EC2 test VM. Query-string credentials are
replaced with `<REDACTED_TOKEN>`, and its public source IP is mapped to the
reserved TEST-NET address `192.0.2.190`.

### Additional audit trail

```text
testdata/audit/audit_trail.jsonl.gz
```

- Compressed size: 138,254,890 bytes
- SHA-256:
  `31fc17704025e6c52aa5da4ebc36d8df6a9fe7fc9191dee66a96f84a5583f67f`

## Adding fixtures

Additional `.jsonl.gz` logs may be placed under `testdata/audit/` for local
testing. Add shared fixtures to the private sample-reports repository instead
of committing them to THOR Lens.

Before committing a new fixture:

1. Confirm that redistribution is permitted.
2. Review paths, hostnames, usernames, email addresses, IP addresses, SIDs, and
   command lines for sensitive data.
3. Check the compressed file size.
4. Document its origin, checksum, expected import counts, and intended tests.

GitHub rejects normal Git objects larger than 100 MB. The sample-reports
repository therefore stores audit-trail logs with Git LFS.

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
[`thor-sample-reports/audit-trail-logs/README.md`](https://github.com/Nextron-Labs/thor-sample-reports/blob/main/audit-trail-logs/README.md).
