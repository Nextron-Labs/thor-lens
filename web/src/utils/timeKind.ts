// A time kind names the timestamp that placed a row on the timeline, as THOR
// wrote it: IMAGE_ACCESSED, EVENT_TIME_NATIVE. Rows keep it as stored, since
// it is part of their event ID and the API and MCP filter on it. The UI names
// it by a label and treats the spellings of one time as one time kind.

// Other spellings of a time, by the one the UI keeps. A scheduled task's last
// run is LASTRUN when THOR reads the task and LAST_RUN when it reads the
// task's registry entry.
const TIME_KIND_SPELLINGS: Record<string, string> = {
  LASTRUN: 'LAST_RUN',
};

// The labels that reading the identifier word by word would get wrong.
const TIME_KIND_LABELS: Record<string, string> = {
  DATE_ACCESS: 'Date accessed',
  EVENT_TIME_NATIVE: 'Event time (native)',
  EXECUTION_TIMES: 'Execution time',
  INVALID_OUT_OF_RANGE: 'Out-of-range timestamp',
  LOG_TIME_EXTRACTED: 'Log time (extracted)',
  NEXTRUN: 'Next run',
  START_TIMES: 'Start time',
};

const ABBREVIATIONS = new Set(['MFT', 'OS', 'PE', 'USN']);
const IDENTIFIER = /^[A-Z0-9]+(?:_[A-Z0-9]+)*$/;

// The spelling the UI keeps for a time kind.
export function canonicalTimeKind(kind: string): string {
  return TIME_KIND_SPELLINGS[kind] ?? kind;
}

// "Image accessed" for IMAGE_ACCESSED. A value that is not an upper-case
// identifier, such as the facet's "(empty)", reads as stored.
export function timeKindLabel(kind: string): string {
  const canonical = canonicalTimeKind(kind);
  const label = TIME_KIND_LABELS[canonical];
  if (label) return label;
  if (!IDENTIFIER.test(canonical)) return canonical;
  const words = canonical
    .split('_')
    .map((word) => (ABBREVIATIONS.has(word) ? word : word.toLowerCase()))
    .join(' ');
  return words.charAt(0).toUpperCase() + words.slice(1);
}

// The stored values a time kind stands for, the kept spelling first.
export function timeKindRawValues(kind: string): string[] {
  const canonical = canonicalTimeKind(kind);
  return [
    canonical,
    ...Object.keys(TIME_KIND_SPELLINGS).filter((spelling) => TIME_KIND_SPELLINGS[spelling] === canonical),
  ];
}

// The facet counts of the server, one entry per time kind: the counts of its
// spellings added up.
export function mergeTimeKindCounts(counts: Record<string, number>): Record<string, number> {
  const merged: Record<string, number> = {};
  for (const [kind, count] of Object.entries(counts)) {
    const canonical = canonicalTimeKind(kind);
    merged[canonical] = (merged[canonical] ?? 0) + count;
  }
  return merged;
}

// The stored values a selection of time kinds filters on.
export function expandTimeKinds(kinds: string[]): string[] {
  return [...new Set(kinds.flatMap(timeKindRawValues))];
}
