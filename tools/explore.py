#!/usr/bin/env python3
"""
THOR Audit Trail JSONL Analyzer

Streaming analyzer for THOR v11 audit trail logs. Generates statistics,
key frequencies, and redacted samples without loading the full log into memory.

Usage:
    python3 explore.py --log ./references/logs/sample.json --out ./references/reference-library

Output files:
    - kinds.json: Counts by routing key (object.type)
    - top_keys.json: Top-level key frequency across all records
    - kind_key_frequency/<kind>.json: Per-kind key frequency
    - samples/<kind>.jsonl: Redacted samples per kind
    - errors.json: Parse error summary (if any)
"""

import argparse
import json
import os
import random
import re
import sys
from collections import defaultdict
from pathlib import Path
from typing import Any, Optional, List, Dict, Tuple, Set


# =============================================================================
# Configuration
# =============================================================================

MAX_KEYS_PER_KIND = 1000          # Cap unique keys tracked per kind
MAX_NESTED_KEYS_PER_SUBTREE = 1000  # Cap nested keys per subtree
MAX_ARRAY_SAMPLE = 10             # Sample first N array items for key discovery
MAX_KEY_DEPTH = 3                 # Max nesting depth for key discovery
MAX_ERRORS_SAMPLED = 20           # Max parse errors to sample


# =============================================================================
# Redaction Patterns
# =============================================================================

# IP address patterns (IPv4 and IPv6)
IP_V4_PATTERN = re.compile(
    r'\b(?:(?:25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.){3}'
    r'(?:25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\b'
)
IP_V6_PATTERN = re.compile(
    r'\b(?:[0-9a-fA-F]{1,4}:){7}[0-9a-fA-F]{1,4}\b|'
    r'\b(?:[0-9a-fA-F]{1,4}:){1,7}:\b|'
    r'\b(?:[0-9a-fA-F]{1,4}:){1,6}:[0-9a-fA-F]{1,4}\b'
)

# Windows path pattern (C:\..., \\server\share, etc.)
WINDOWS_PATH_PATTERN = re.compile(
    r'(?:[A-Za-z]:\\[^"\'<>|\r\n]+)|'
    r'(?:\\\\[^\\"\'\s<>|]+(?:\\[^\\"\'\s<>|]+)+)'
)

# Unix absolute path pattern
UNIX_PATH_PATTERN = re.compile(r'(?:/[^/\s"\'<>|]+)+')

# Domain/hostname patterns (simplified)
HOSTNAME_PATTERN = re.compile(
    r'\b(?:EC2AMAZ-[A-Z0-9]+|'
    r'[A-Za-z][A-Za-z0-9-]*(?:\.[A-Za-z][A-Za-z0-9-]*)+)\b'
)

# Username patterns (DOMAIN\user, user@domain)
USER_DOMAIN_PATTERN = re.compile(
    r'\b(?:[A-Z][A-Z0-9 _-]*\\[A-Za-z][A-Za-z0-9._-]*)\b'
)

# Credentials embedded in URLs. Redact these before path and hostname
# normalization so query-string secrets cannot survive sample generation.
QUERY_CREDENTIAL_PATTERN = re.compile(
    r'(?i)([?&](?:sig|signature|jwt|token|access_token|api_key|key|'
    r'password|passwd|pwd)=)([^&#\s"\'<>]+)'
)


def redact_value(value: Any) -> Any:
    """Redact sensitive values while preserving structure."""
    if isinstance(value, str):
        result = value

        # Redact download/API credentials embedded in query strings.
        result = QUERY_CREDENTIAL_PATTERN.sub(
            lambda match: f'{match.group(1)}<REDACTED_TOKEN>',
            result,
        )
        
        # Redact IPs
        result = IP_V4_PATTERN.sub('<REDACTED_IP>', result)
        result = IP_V6_PATTERN.sub('<REDACTED_IP>', result)
        
        # Redact Windows paths (keep basename)
        def redact_win_path(m):
            path = m.group(0)
            basename = path.rsplit('\\', 1)[-1] if '\\' in path else path
            return f'<REDACTED_PATH>\\{basename}'
        result = WINDOWS_PATH_PATTERN.sub(redact_win_path, result)
        
        # Redact Unix paths (keep basename)
        def redact_unix_path(m):
            path = m.group(0)
            basename = path.rsplit('/', 1)[-1] if '/' in path else path
            return f'<REDACTED_PATH>/{basename}'
        result = UNIX_PATH_PATTERN.sub(redact_unix_path, result)
        
        # Redact hostnames
        result = HOSTNAME_PATTERN.sub('<REDACTED_HOST>', result)
        
        # Redact DOMAIN\user patterns
        result = USER_DOMAIN_PATTERN.sub('<REDACTED_USER>', result)
        
        return result
    elif isinstance(value, dict):
        return {k: redact_value(v) for k, v in value.items()}
    elif isinstance(value, list):
        return [redact_value(item) for item in value]
    else:
        return value


# =============================================================================
# Key Frequency Tracking
# =============================================================================

def collect_keys(obj: Any, prefix: str = "", depth: int = 0, max_depth: int = MAX_KEY_DEPTH) -> List[str]:
    """
    Collect keys from a nested structure up to max_depth.
    Returns list of dot-notation keys.
    """
    keys = []
    
    if depth > max_depth:
        return keys
    
    if isinstance(obj, dict):
        for key, value in list(obj.items())[:MAX_NESTED_KEYS_PER_SUBTREE]:
            full_key = f"{prefix}.{key}" if prefix else key
            keys.append(full_key)
            keys.extend(collect_keys(value, full_key, depth + 1, max_depth))
    elif isinstance(obj, list) and obj:
        # Sample first N items from arrays
        for item in obj[:MAX_ARRAY_SAMPLE]:
            keys.extend(collect_keys(item, prefix, depth, max_depth))
    
    return keys


class KeyFrequencyTracker:
    """Track key frequencies with a cap on unique keys."""
    
    def __init__(self, max_keys: int = MAX_KEYS_PER_KIND):
        self.counts: Dict[str, int] = defaultdict(int)
        self.max_keys = max_keys
        self.capped = False
    
    def add(self, key: str):
        if len(self.counts) >= self.max_keys and key not in self.counts:
            self.capped = True
            return
        self.counts[key] += 1
    
    def add_all(self, keys: List[str]):
        for key in keys:
            self.add(key)
    
    def to_dict(self) -> dict:
        return {
            "keys": dict(sorted(self.counts.items(), key=lambda x: -x[1])),
            "capped": self.capped
        }


# =============================================================================
# Reservoir Sampling
# =============================================================================

class ReservoirSampler:
    """Reservoir sampling for collecting representative samples."""
    
    def __init__(self, capacity: int):
        self.capacity = capacity
        self.samples: List[Tuple[int, Any, int]] = []  # (line_num, record, size)
        self.count = 0
        self.first_occurrence: Optional[Tuple[int, Any, int]] = None
        self.largest: Optional[Tuple[int, Any, int]] = None
    
    def add(self, line_num: int, record: Any, size: int):
        self.count += 1
        
        # Track first occurrence
        if self.first_occurrence is None:
            self.first_occurrence = (line_num, record, size)
        
        # Track largest
        if self.largest is None or size > self.largest[2]:
            self.largest = (line_num, record, size)
        
        # Reservoir sampling for random samples
        if len(self.samples) < self.capacity:
            self.samples.append((line_num, record, size))
        else:
            # Replace with decreasing probability
            j = random.randint(0, self.count - 1)
            if j < self.capacity:
                self.samples[j] = (line_num, record, size)
    
    def get_samples(self) -> List[Tuple[int, Any]]:
        """Return deduplicated samples: first, some random, and largest."""
        result = []
        seen_lines = set()
        
        # First occurrence
        if self.first_occurrence:
            result.append((self.first_occurrence[0], self.first_occurrence[1]))
            seen_lines.add(self.first_occurrence[0])
        
        # Random samples
        for line_num, record, _ in self.samples:
            if line_num not in seen_lines:
                result.append((line_num, record))
                seen_lines.add(line_num)
        
        # Largest (if different)
        if self.largest and self.largest[0] not in seen_lines:
            result.append((self.largest[0], self.largest[1]))
        
        return result


# =============================================================================
# Main Analyzer
# =============================================================================

class ThorLogAnalyzer:
    """Streaming analyzer for THOR audit trail logs."""
    
    def __init__(
        self,
        log_path: str,
        out_dir: str,
        max_lines: Optional[int] = None,
        strict: bool = False,
        sample_kinds: int = 30,
        samples_per_kind: int = 8
    ):
        self.log_path = Path(log_path)
        self.out_dir = Path(out_dir)
        self.max_lines = max_lines
        self.strict = strict
        self.sample_kinds = sample_kinds
        self.samples_per_kind = samples_per_kind
        
        # Statistics
        self.total_lines = 0
        self.total_bytes = 0
        self.parse_ok = 0
        self.parse_failed = 0
        self.errors: List[dict] = []
        
        # Key frequencies
        self.top_level_keys = KeyFrequencyTracker()
        
        # Routing key candidates
        self.routing_candidates = {
            "type": defaultdict(int),
            "module": defaultdict(int),
            "kind": defaultdict(int),
            "event": defaultdict(int),
            "category": defaultdict(int),
            "object.type": defaultdict(int),
        }
        
        # Per-kind tracking
        self.kind_counts: Dict[str, int] = defaultdict(int)
        self.kind_key_freq: Dict[str, KeyFrequencyTracker] = {}
        self.kind_samplers: Dict[str, ReservoirSampler] = {}
        
        # Timestamp field discovery
        self.timestamp_fields: Set[str] = set()
        
        # OS hints
        self.os_hints = {
            "windows_indicators": 0,
            "linux_indicators": 0,
        }
    
    def _get_routing_key(self, record: dict) -> str:
        """Extract the routing key (object.type) from a record."""
        obj = record.get("object", {})
        if isinstance(obj, dict):
            return obj.get("type", "<unknown>")
        return "<unknown>"
    
    def _detect_timestamps(self, keys: List[str]):
        """Detect timestamp-like field names."""
        timestamp_hints = ["time", "date", "timestamp", "created", "modified", "accessed", "when"]
        for key in keys:
            key_lower = key.lower()
            for hint in timestamp_hints:
                if hint in key_lower:
                    self.timestamp_fields.add(key)
                    break
    
    def _detect_os(self, record: dict):
        """Detect OS hints from record content."""
        text = json.dumps(record).lower()
        
        # Windows indicators
        if any(x in text for x in ["windows", "c:\\", "ntfs", "registry", "hklm", "hkcu", ".exe", ".dll"]):
            self.os_hints["windows_indicators"] += 1
        
        # Linux indicators
        if any(x in text for x in ["/etc/", "/var/", "/usr/", "/home/", "crontab", "systemd", ".so"]):
            self.os_hints["linux_indicators"] += 1
    
    def _process_record(self, line_num: int, line: str, record: dict):
        """Process a single parsed record."""
        self.parse_ok += 1
        
        # Top-level keys
        top_keys = list(record.keys())
        for key in top_keys:
            self.top_level_keys.add(key)
        
        # Routing candidates
        for candidate in self.routing_candidates:
            if "." in candidate:
                # Nested key (object.type)
                parts = candidate.split(".")
                val = record
                for p in parts:
                    if isinstance(val, dict):
                        val = val.get(p)
                    else:
                        val = None
                        break
                if val is not None:
                    self.routing_candidates[candidate][str(val)] += 1
            else:
                val = record.get(candidate)
                if val is not None:
                    self.routing_candidates[candidate][str(val)] += 1
        
        # Get kind (routing key)
        kind = self._get_routing_key(record)
        self.kind_counts[kind] += 1
        
        # Per-kind key frequency
        if kind not in self.kind_key_freq:
            self.kind_key_freq[kind] = KeyFrequencyTracker()
        all_keys = collect_keys(record)
        self.kind_key_freq[kind].add_all(all_keys)
        
        # Timestamp detection
        self._detect_timestamps(all_keys)
        
        # OS detection (sample to avoid overhead)
        if self.total_lines % 100 == 0:
            self._detect_os(record)
        
        # Sampling
        if kind not in self.kind_samplers:
            self.kind_samplers[kind] = ReservoirSampler(self.samples_per_kind)
        self.kind_samplers[kind].add(line_num, record, len(line))
    
    def analyze(self):
        """Run the streaming analysis."""
        print(f"Analyzing: {self.log_path}")
        print(f"Output dir: {self.out_dir}")
        print()
        
        with open(self.log_path, 'r', encoding='utf-8', errors='replace') as f:
            for line_num, line in enumerate(f, 1):
                self.total_lines += 1
                self.total_bytes += len(line.encode('utf-8'))
                
                if self.max_lines and self.total_lines > self.max_lines:
                    print(f"Stopping at {self.max_lines} lines (--max-lines)")
                    break
                
                # Progress
                if self.total_lines % 50000 == 0:
                    print(f"  Processed {self.total_lines:,} lines...")
                
                line = line.strip()
                if not line:
                    continue
                
                try:
                    record = json.loads(line)
                    self._process_record(line_num, line, record)
                except json.JSONDecodeError as e:
                    self.parse_failed += 1
                    if len(self.errors) < MAX_ERRORS_SAMPLED:
                        self.errors.append({
                            "line_num": line_num,
                            "error": str(e),
                            "excerpt": line[:200] + ("..." if len(line) > 200 else "")
                        })
                    if self.strict:
                        raise RuntimeError(f"Parse error at line {line_num}: {e}")
        
        print(f"\nAnalysis complete:")
        print(f"  Total lines: {self.total_lines:,}")
        print(f"  Total bytes: {self.total_bytes:,}")
        print(f"  Parse OK: {self.parse_ok:,}")
        print(f"  Parse failed: {self.parse_failed:,}")
        print(f"  Unique kinds: {len(self.kind_counts)}")
        print()
    
    def write_outputs(self):
        """Write all output files."""
        self.out_dir.mkdir(parents=True, exist_ok=True)
        
        # 1. kinds.json
        self._write_kinds()
        
        # 2. top_keys.json
        self._write_top_keys()
        
        # 3. kind_key_frequency/
        self._write_kind_key_frequency()
        
        # 4. samples/
        self._write_samples()
        
        # 5. errors.json
        self._write_errors()
        
        print("All outputs written.")
    
    def _write_kinds(self):
        """Write kinds.json with routing key analysis."""
        # Analyze routing candidates
        routing_analysis = {}
        for candidate, values in self.routing_candidates.items():
            total = sum(values.values())
            coverage = total / self.parse_ok if self.parse_ok > 0 else 0
            cardinality = len(values)
            routing_analysis[candidate] = {
                "coverage": round(coverage * 100, 2),
                "cardinality": cardinality,
                "sample_values": list(values.keys())[:10]
            }
        
        # Determine best routing key
        best_key = "object.type"
        best_score = 0
        for candidate, analysis in routing_analysis.items():
            # Score: high coverage + reasonable cardinality (not too low, not too high)
            coverage = analysis["coverage"]
            cardinality = analysis["cardinality"]
            if cardinality > 0 and coverage > 50:
                score = coverage * min(cardinality, 100) / 100
                if score > best_score:
                    best_score = score
                    best_key = candidate
        
        output = {
            "summary": {
                "total_lines": self.total_lines,
                "total_bytes": self.total_bytes,
                "parse_ok": self.parse_ok,
                "parse_failed": self.parse_failed,
                "unique_kinds": len(self.kind_counts),
            },
            "routing_key_analysis": routing_analysis,
            "selected_routing_key": best_key,
            "routing_key_explanation": (
                f"'{best_key}' was selected because it has {routing_analysis[best_key]['coverage']}% coverage "
                f"and {routing_analysis[best_key]['cardinality']} unique values, providing meaningful categorization."
            ),
            "kinds": dict(sorted(self.kind_counts.items(), key=lambda x: -x[1])),
        }
        
        out_path = self.out_dir / "kinds.json"
        with open(out_path, 'w') as f:
            json.dump(output, f, indent=2)
        print(f"Wrote: {out_path}")
    
    def _write_top_keys(self):
        """Write top_keys.json."""
        output = self.top_level_keys.to_dict()
        out_path = self.out_dir / "top_keys.json"
        with open(out_path, 'w') as f:
            json.dump(output, f, indent=2)
        print(f"Wrote: {out_path}")
    
    def _write_kind_key_frequency(self):
        """Write per-kind key frequency files."""
        freq_dir = self.out_dir / "kind_key_frequency"
        freq_dir.mkdir(exist_ok=True)
        
        # Get top N kinds
        top_kinds = sorted(self.kind_counts.items(), key=lambda x: -x[1])[:self.sample_kinds]
        
        for kind, count in top_kinds:
            # Sanitize filename
            safe_name = re.sub(r'[^\w\s-]', '_', kind).strip().replace(' ', '_')
            if not safe_name:
                safe_name = "_unknown_"
            
            tracker = self.kind_key_freq.get(kind)
            if tracker:
                output = {
                    "kind": kind,
                    "count": count,
                    "key_frequency": tracker.to_dict()
                }
                out_path = freq_dir / f"{safe_name}.json"
                with open(out_path, 'w') as f:
                    json.dump(output, f, indent=2)
        
        print(f"Wrote: {freq_dir}/ ({len(top_kinds)} files)")
    
    def _write_samples(self):
        """Write redacted samples per kind."""
        samples_dir = self.out_dir / "samples"
        samples_dir.mkdir(exist_ok=True)
        
        # Get top N kinds
        top_kinds = sorted(self.kind_counts.items(), key=lambda x: -x[1])[:self.sample_kinds]
        
        for kind, count in top_kinds:
            # Sanitize filename
            safe_name = re.sub(r'[^\w\s-]', '_', kind).strip().replace(' ', '_')
            if not safe_name:
                safe_name = "_unknown_"
            
            sampler = self.kind_samplers.get(kind)
            if sampler:
                samples = sampler.get_samples()
                out_path = samples_dir / f"{safe_name}.jsonl"
                with open(out_path, 'w') as f:
                    for line_num, record in samples:
                        redacted = redact_value(record)
                        f.write(json.dumps(redacted, separators=(',', ':')) + '\n')
        
        print(f"Wrote: {samples_dir}/ ({len(top_kinds)} files)")
    
    def _write_errors(self):
        """Write errors.json if there are any."""
        if self.errors or self.parse_failed > 0:
            output = {
                "total_failures": self.parse_failed,
                "sampled_errors": self.errors
            }
            out_path = self.out_dir / "errors.json"
            with open(out_path, 'w') as f:
                json.dump(output, f, indent=2)
            print(f"Wrote: {out_path}")
    
    def get_schema_hints(self) -> dict:
        """Return schema hints for schema_hint.md generation."""
        # Determine OS
        os_hint = "unknown"
        if self.os_hints["windows_indicators"] > self.os_hints["linux_indicators"] * 2:
            os_hint = "Windows"
        elif self.os_hints["linux_indicators"] > self.os_hints["windows_indicators"] * 2:
            os_hint = "Linux"
        elif self.os_hints["windows_indicators"] > 0 or self.os_hints["linux_indicators"] > 0:
            os_hint = "mixed (Windows + Linux)"
        
        # Stable envelope fields
        envelope_fields = list(self.top_level_keys.counts.keys())
        
        # Timestamp fields
        timestamp_fields = sorted(self.timestamp_fields)
        
        return {
            "envelope_fields": envelope_fields,
            "routing_key": "object.type",
            "timestamp_fields": timestamp_fields,
            "os_hint": os_hint,
            "os_indicators": self.os_hints,
            "kind_count": len(self.kind_counts),
            "top_kinds": sorted(self.kind_counts.items(), key=lambda x: -x[1])[:20],
        }


# =============================================================================
# CLI
# =============================================================================

def main():
    parser = argparse.ArgumentParser(
        description="THOR Audit Trail JSONL Analyzer",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=__doc__
    )
    parser.add_argument(
        "--log", "-l",
        required=True,
        help="Path to JSONL log file"
    )
    parser.add_argument(
        "--out", "-o",
        default="./references/reference-library",
        help="Output directory (default: ./references/reference-library)"
    )
    parser.add_argument(
        "--max-lines",
        type=int,
        default=None,
        help="Stop after N lines (for development)"
    )
    parser.add_argument(
        "--strict",
        action="store_true",
        help="Abort on first parse error"
    )
    parser.add_argument(
        "--sample-kinds",
        type=int,
        default=30,
        help="Number of top kinds to sample (default: 30)"
    )
    parser.add_argument(
        "--samples-per-kind",
        type=int,
        default=8,
        help="Number of samples per kind (default: 8)"
    )
    
    args = parser.parse_args()
    
    if not os.path.exists(args.log):
        print(f"ERROR: Log file not found: {args.log}", file=sys.stderr)
        sys.exit(1)
    
    analyzer = ThorLogAnalyzer(
        log_path=args.log,
        out_dir=args.out,
        max_lines=args.max_lines,
        strict=args.strict,
        sample_kinds=args.sample_kinds,
        samples_per_kind=args.samples_per_kind
    )
    
    analyzer.analyze()
    analyzer.write_outputs()
    
    # Return schema hints for external use (e.g., schema_hint.md generation)
    return analyzer.get_schema_hints()


if __name__ == "__main__":
    schema_hints = main()
    
    # Print schema hints summary
    print("\n" + "=" * 50)
    print("SCHEMA HINTS SUMMARY")
    print("=" * 50)
    print(f"Envelope fields: {schema_hints['envelope_fields']}")
    print(f"Routing key: {schema_hints['routing_key']}")
    print(f"OS detected: {schema_hints['os_hint']}")
    print(f"Timestamp fields found: {len(schema_hints['timestamp_fields'])}")
    print(f"Unique kinds: {schema_hints['kind_count']}")
