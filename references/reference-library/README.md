# THOR Audit Trail Reference Library

This directory contains precomputed statistics, schema analysis, and redacted
samples derived from THOR v11 audit trail logs produced on disposable EC2 test
VMs.

Its purpose is to support parser, schema, and UI development without requiring
contributors to possess the source audit trail.

## What Was Analyzed

| Property | Value |
|----------|-------|
| Source file | `./references/logs/EC2AMAZ-KD902D7_audit_2026-01-08_1915.json` |
| File size | 324,421,834 bytes (~309 MiB) |
| Total lines | 200,751 |
| Parse errors | 0 |
| Unique object types | 34 |
| Log format | THOR v11 Audit Trail (JSONL) |
| Detected OS | Windows |

The source path identifies the local file used to generate this snapshot. Files
under `references/logs/` are ignored and are not part of the repository. Only
the derived statistics and redacted samples below are versioned.

## Directory Contents

```text
reference-library/
├── README.md                      # This file
├── schema_hint.md                 # Schema analysis and routing strategy
├── kinds.json                     # Object type counts and routing analysis
├── top_keys.json                  # Top-level key frequency
├── errors.json                    # Present only when parse errors are sampled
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

### Using the shell script

```bash
# Run quick recon + Python analyzer
./tools/explore.sh

# Or specify a different log file
./tools/explore.sh /path/to/your/log.json
```

The shell helper requires an uncompressed file, prints the first two raw lines
to the terminal, writes an ignored `top_keys.sample.txt`, and then runs the full
Python analyzer. Do not use it where terminal output is being shared or
recorded unless displaying those raw lines is acceptable.

### Using Python directly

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

The analyzer replaces generated files in the output directory. Regenerate into
a temporary directory first when you want to compare a new corpus without
overwriting this reference snapshot.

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

Up to 10 redacted representative samples per object type (first, reservoir
samples, and largest, deduplicated by source line). Includes:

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

Redaction is pattern-based and cannot prove that a sample contains no sensitive
data. Review every generated sample and the Git diff before committing a
regenerated library.

### `schema_hint.md`

Human-readable schema analysis including:

- Envelope structure and stability
- Routing key recommendation
- Dynamic/variable schema subtrees
- Timestamp field inventory
- OS detection hints
- Cross-reference with jsonlog-master library

## Using These References

For development work:

1. Start with [`schema_hint.md`](schema_hint.md) for the overall structure.
2. Check `kinds.json` for object types and frequency.
3. Consult `kind_key_frequency/<type>.json` for observed per-type fields.
4. Review `samples/<type>.jsonl` for redacted examples.

Do not paste raw logs into prompts. Use the reviewed reference files instead.

## Required Tools

| Tool | Purpose |
|------|---------|
| `python3` | Main analysis (`explore.py`) |
| `jq` | Quick shell recon (`explore.sh`) |

Both tools are used by `explore.sh`. Only Python is required for `explore.py`.
