# THOR Audit Trail Reference Library

This directory contains pre-computed statistics, schema analysis, and redacted
samples derived from THOR v11 audit trail logs produced on disposable EC2 test
VMs.

**Purpose**: Provide a compact reference for developing THOR Lens features without requiring access to raw logs.

## What Was Analyzed

| Property | Value |
|----------|-------|
| Source file | `./references/logs/EC2AMAZ-KD902D7_audit_2026-01-08_1915.json` |
| File size | ~309 MB |
| Total lines | 200,751 |
| Parse errors | 0 |
| Unique object types | 34 |
| Log format | THOR v11 Audit Trail (JSONL) |
| Detected OS | Windows |

**Note**: Raw log files are not committed to the repository. Only statistics and redacted samples are versioned.

## Directory Contents

```text
reference-library/
├── README.md                      # This file
├── schema_hint.md                 # Schema analysis and routing strategy
├── kinds.json                     # Object type counts and routing analysis
├── top_keys.json                  # Top-level key frequency
├── kind_key_frequency/            # Per-type key frequency (30 files)
│   ├── file.json
│   ├── process.json
│   └── ...
└── samples/                       # Redacted samples (30 files)
    ├── file.jsonl
    ├── process.jsonl
    └── ...
```

## How to Regenerate

### Prerequisites

- Python 3.8+
- `jq` (for shell script recon)
- A THOR audit trail JSONL file in `./references/logs/`

### Using the Shell Script

```bash
# Run quick recon + Python analyzer
./tools/explore.sh

# Or specify a different log file
./tools/explore.sh /path/to/your/log.json
```

### Using Python Directly

```bash
# Full analysis with default settings
python3 ./tools/explore.py \
    --log ./references/logs/EC2AMAZ-KD902D7_audit_2026-01-08_1915.json \
    --out ./references/reference-library

# Development mode (first 10k lines only)
python3 ./tools/explore.py \
    --log ./references/logs/sample.json \
    --out ./references/reference-library \
    --max-lines 10000

# Strict mode (abort on parse errors)
python3 ./tools/explore.py \
    --log ./references/logs/sample.json \
    --out ./references/reference-library \
    --strict
```

### CLI Options

| Option | Default | Description |
|--------|---------|-------------|
| `--log`, `-l` | (required) | Path to JSONL log file |
| `--out`, `-o` | `./references/reference-library` | Output directory |
| `--max-lines` | None | Stop after N lines (for development) |
| `--strict` | false | Abort on first parse error |
| `--sample-kinds` | 30 | Number of top object types to sample |
| `--samples-per-kind` | 8 | Number of samples per object type |

## Output Files

### `kinds.json`

Contains:

- Summary statistics (lines, bytes, parse results)
- Routing key analysis (coverage and cardinality for candidate keys)
- Object type counts sorted by frequency

### `top_keys.json`

Top-level key frequency across all records. Useful for understanding the envelope structure.

### `kind_key_frequency/<type>.json`

Per-object-type key frequency including nested keys up to depth 3. Shows which fields are common for each type.

### `samples/<type>.jsonl`

3-10 redacted representative samples per object type. Includes:

- First occurrence
- Random samples (reservoir sampling)
- Largest occurrence (if sizes vary)

**Redaction rules**:

- IP addresses → `<REDACTED_IP>`
- Windows/Unix paths → `<REDACTED_PATH>/basename`
- Hostnames → `<REDACTED_HOST>`
- DOMAIN\user → `<REDACTED_USER>`
- URL query credentials (`token`, `sig`, `jwt`, API keys, passwords) →
  `<REDACTED_TOKEN>`

Non-secret test identifiers such as Windows SIDs, timestamps, file hashes, and
disposable EC2 hostnames may remain when they are useful for schema and
correlation testing.

### `schema_hint.md`

Human-readable schema analysis including:

- Envelope structure and stability
- Routing key recommendation
- Dynamic/variable schema subtrees
- Timestamp field inventory
- OS detection hints
- Cross-reference with jsonlog-master library

## Using These References

For future development work:

1. **Start with `schema_hint.md`** - Understand the overall structure
2. **Check `kinds.json`** - Know what object types exist and their frequency
3. **Consult `kind_key_frequency/<type>.json`** - See what fields each type has
4. **Review `samples/<type>.jsonl`** - Examine real (redacted) examples

**Do not paste raw logs into prompts.** Use these reference files instead.

## Required Tools

| Tool | Purpose |
|------|---------|
| `python3` | Main analysis (`explore.py`) |
| `jq` | Quick shell recon (`explore.sh`) |

Both tools are used by `explore.sh`. Only Python is required for `explore.py`.
