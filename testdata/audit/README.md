# Audit trail test fixture

`EC2AMAZ-7OF8JSO_audit_2026-05-29_1439.jsonl.gz` is the compressed
THOR audit-trail fixture used by the `v0-3-test-drive` case.

- Compressed size: 14,260,956 bytes
- Uncompressed size: 193,406,313 bytes
- JSONL records: 180,013
- SHA-256: `214637a29de81cc198c30b0787d0d06d122303859f530b882a53b6ca5df3ce65`

Build THOR Lens and import the fixture with:

```bash
make build
./thorlens import \
  --log ./testdata/audit/EC2AMAZ-7OF8JSO_audit_2026-05-29_1439.jsonl.gz \
  --case audit-fixture
```

The fixture comes from an internal demo system. It contains system paths,
private IP addresses, email-shaped values, and Windows SIDs. Keep it within
the private repository and do not redistribute it as a public sample.
