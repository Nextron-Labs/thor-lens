import { useEffect, useRef, useState } from 'react';
import { rateFromSamples, type LiveHost, type RateSample } from '../utils/liveMap';

// How long samples are kept, and how many points of the total rate the
// sparkline shows.
const SAMPLE_KEEP_MS = 60_000;
const HISTORY_POINTS = 60;

export interface LiveRates {
  // Records a second of each host's shown scan, by the host's key.
  byHost: ReadonlyMap<string, number>;
  // Records a second of all hosts together.
  total: number;
  // The total rate at each of the last readings, the oldest first.
  history: readonly number[];
}

const NO_RATES: LiveRates = { byHost: new Map(), total: 0, history: [] };

/**
 * How many records a second each host sends, measured between the readings
 * of the receiver's status. The server reports counts, not rates: a rate is
 * the growth of a count from one reading to a later one, so the first reading
 * shows none. `readAt` is when the hosts were read; a reading at the same
 * time as the last one adds nothing.
 */
export function useLiveRates(hosts: readonly LiveHost[], readAt: number | undefined): LiveRates {
  const samplesRef = useRef(new Map<string, RateSample[]>());
  const totalsRef = useRef<RateSample[]>([]);
  const historyRef = useRef<number[]>([]);
  const lastReadRef = useRef<number | undefined>(undefined);
  const [rates, setRates] = useState<LiveRates>(NO_RATES);

  useEffect(() => {
    if (readAt === undefined || readAt === lastReadRef.current) return;
    lastReadRef.current = readAt;
    const keep = (samples: RateSample[]) => samples.filter((sample) => sample.t >= readAt - SAMPLE_KEEP_MS);
    const byHost = new Map<string, number>();
    const seen = new Set<string>();
    let records = 0;
    for (const host of hosts) {
      // A host's count follows the scan it shows, so another scan of the
      // host starts a new series.
      const key = `${host.key}\u0000${host.scan.scan_id ?? ''}`;
      seen.add(key);
      const previous = samplesRef.current.get(key) ?? [];
      // A count that fell is another scan under the same name.
      const samples = previous.length > 0 && previous[previous.length - 1].records > host.records
        ? []
        : keep(previous);
      samples.push({ t: readAt, records: host.records });
      samplesRef.current.set(key, samples);
      byHost.set(host.key, rateFromSamples(samples));
      records += host.scans.reduce((sum, scan) => sum + (scan.records ?? 0), 0);
    }
    for (const key of [...samplesRef.current.keys()]) {
      if (!seen.has(key)) samplesRef.current.delete(key);
    }
    const totals = keep(totalsRef.current);
    // A deleted scan lowers the total; start over rather than show a fall.
    if (totals.length > 0 && totals[totals.length - 1].records > records) totals.length = 0;
    totals.push({ t: readAt, records });
    totalsRef.current = totals;
    const total = rateFromSamples(totals);
    historyRef.current = [...historyRef.current, total].slice(-HISTORY_POINTS);
    setRates({ byHost, total, history: historyRef.current });
  }, [hosts, readAt]);

  return rates;
}
