// The hosts of one case often share their first words (winsrv-19-col-1 and
// winsrv-25-col-1, EC2AMAZ-DDK4Q1B and EC2AMAZ-DDX9P2C). Where the table has
// to shorten a host name, it shortens those shared words first and keeps the
// tail that tells the host apart.

const WORD_SEPARATORS = new Set(['-', '_', '.']);

function commonPrefixLength(left: string, right: string): number {
  let length = 0;
  while (length < left.length && length < right.length && left[length] === right[length]) length += 1;
  return length;
}

// Where the tail begins: after the last separator within the shared prefix,
// so that it starts with the word in which the names differ, and never empty.
function tailStart(hostname: string, sharedLength: number): number {
  for (let index = Math.min(sharedLength, hostname.length - 1); index > 0; index -= 1) {
    if (WORD_SEPARATORS.has(hostname[index - 1])) return index;
  }
  return 0;
}

// For each host name, where its distinguishing tail begins: 0 when its first
// word already differs from those of the other hosts. Names are compared
// without case, as the same host can be spelled both ways.
export function hostnameTailStarts(hostnames: readonly string[]): Map<string, number> {
  const sorted = [...new Set(hostnames)]
    .map((hostname) => ({ hostname, key: hostname.toLowerCase() }))
    .sort((left, right) => (left.key < right.key ? -1 : left.key > right.key ? 1 : 0));
  const starts = new Map<string, number>();
  sorted.forEach(({ hostname, key }, index) => {
    // In sorted order, the longest prefix a name shares with any other name
    // is the one it shares with its nearest different neighbour.
    let shared = 0;
    for (const step of [-1, 1]) {
      let neighbour = index + step;
      while (sorted[neighbour]?.key === key) neighbour += step;
      if (sorted[neighbour]) shared = Math.max(shared, commonPrefixLength(key, sorted[neighbour].key));
    }
    starts.set(hostname, tailStart(hostname, shared));
  });
  return starts;
}
