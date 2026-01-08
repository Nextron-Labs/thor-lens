#!/usr/bin/env bash
# THOR Audit Trail Log Explorer
# Quick recon script for analyzing THOR v11 audit trail JSONL files
#
# Usage: ./tools/explore.sh [LOG_PATH]
#
# Default LOG_PATH: ./references/logs/*.json (first match)

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(dirname "$SCRIPT_DIR")"

# Find log file
if [[ $# -ge 1 ]]; then
    LOG="$1"
else
    # Find the first .json file in references/logs/
    LOG=$(find "$PROJECT_ROOT/references/logs" -name "*.json" -type f 2>/dev/null | head -n 1)
    if [[ -z "$LOG" ]]; then
        echo "ERROR: No log file found in $PROJECT_ROOT/references/logs/"
        echo "Usage: $0 [LOG_PATH]"
        exit 1
    fi
fi

if [[ ! -f "$LOG" ]]; then
    echo "ERROR: Log file not found: $LOG"
    exit 1
fi

echo "=============================================="
echo "THOR Audit Trail Log Explorer"
echo "=============================================="
echo ""

# -----------------------------------------------------------------------------
# A) File Info
# -----------------------------------------------------------------------------
echo "=== File Info ==="
echo "Log file: $LOG"
ls -lh "$LOG"
echo ""

echo "=== Line Count ==="
LINE_COUNT=$(wc -l < "$LOG")
echo "Total lines: $LINE_COUNT"
echo ""

# -----------------------------------------------------------------------------
# B) First 2 lines (raw sample)
# -----------------------------------------------------------------------------
echo "=== First 2 Lines (raw) ==="
head -n 2 "$LOG"
echo ""
echo ""

# -----------------------------------------------------------------------------
# C) Top-level keys from first 2000 lines
# -----------------------------------------------------------------------------
echo "=== Top-Level Keys (first 2000 lines) ==="
head -n 2000 "$LOG" | jq -r 'keys[]' 2>/dev/null | sort | uniq -c | sort -rn || echo "(jq failed or no valid JSON)"
echo ""

# -----------------------------------------------------------------------------
# D) Routing key candidates
# -----------------------------------------------------------------------------
echo "=== Routing Key Candidates (first 2000 lines) ==="
echo "Checking: type, module, kind, event, category, object.type"
echo ""

echo "--- .type values ---"
head -n 2000 "$LOG" | jq -r '.type // empty' 2>/dev/null | sort | uniq -c | sort -rn | head -20 || echo "(none)"
echo ""

echo "--- .module values ---"
head -n 2000 "$LOG" | jq -r '.module // empty' 2>/dev/null | sort | uniq -c | sort -rn | head -20 || echo "(none)"
echo ""

echo "--- .kind values ---"
head -n 2000 "$LOG" | jq -r '.kind // empty' 2>/dev/null | sort | uniq -c | sort -rn | head -20 || echo "(none)"
echo ""

echo "--- .event values ---"
head -n 2000 "$LOG" | jq -r '.event // empty' 2>/dev/null | sort | uniq -c | sort -rn | head -20 || echo "(none)"
echo ""

echo "--- .category values ---"
head -n 2000 "$LOG" | jq -r '.category // empty' 2>/dev/null | sort | uniq -c | sort -rn | head -20 || echo "(none)"
echo ""

echo "--- .object.type values ---"
head -n 2000 "$LOG" | jq -r '.object.type // empty' 2>/dev/null | sort | uniq -c | sort -rn | head -20 || echo "(none)"
echo ""

# -----------------------------------------------------------------------------
# E) Save quick recon outputs
# -----------------------------------------------------------------------------
OUT_DIR="$PROJECT_ROOT/references/reference-library"
mkdir -p "$OUT_DIR"

echo "=== Saving Quick Recon to $OUT_DIR/top_keys.sample.txt ==="
head -n 2000 "$LOG" | jq -r 'keys[]' 2>/dev/null | sort | uniq -c | sort -rn > "$OUT_DIR/top_keys.sample.txt" || true
echo "Done."
echo ""

# -----------------------------------------------------------------------------
# F) Run Python analyzer if available
# -----------------------------------------------------------------------------
if command -v python3 &>/dev/null; then
    echo "=============================================="
    echo "Running Python Analyzer..."
    echo "=============================================="
    python3 "$SCRIPT_DIR/explore.py" --log "$LOG" --out "$OUT_DIR"
else
    echo "WARNING: python3 not found. Skipping Python analyzer."
    echo "Run manually: python3 $SCRIPT_DIR/explore.py --log $LOG --out $OUT_DIR"
fi

