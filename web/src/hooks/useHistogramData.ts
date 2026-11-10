import { useCallback, useEffect, useRef, useState } from 'react';
import * as api from '../api/client';
import type { EventsFilter, ScoreBucket, TimeBucket } from '../api/types';
import { isAbortError } from '../utils/abort';
import { fitHistogramRange } from '../utils/histogramFit';
import type { HistogramFit, HistogramQuery, TimelineFilters } from './useTimelineFilters';

export type HistogramData = ReturnType<typeof useHistogramData>;

// The histogram's bars and their unfiltered baseline, in both modes, and the
// load that fills them. A load of the whole date window that finds a shorter
// axis reports it instead of drawing: the query for that axis follows.
export function useHistogramData({
  histogramRangeKey,
  onHistogramFit,
}: Pick<TimelineFilters, 'histogramRangeKey'> & { onHistogramFit: (fit: HistogramFit) => void }) {
  const [buckets, setBuckets] = useState<TimeBucket[]>([]);
  const [scoreBuckets, setScoreBuckets] = useState<ScoreBucket[]>([]);
  const [baselineBuckets, setBaselineBuckets] = useState<TimeBucket[]>([]);
  const [baselineScoreBuckets, setBaselineScoreBuckets] = useState<ScoreBucket[]>([]);
  const [histogramLoadError, setHistogramLoadError] = useState<string | null>(null);
  const [loadedHistogramRangeKey, setLoadedHistogramRangeKey] = useState<string | null>(null);
  // The first histogram waits for the case load, which sizes its bars.
  const [histogramLoading, setHistogramLoading] = useState(true);
  const histogramAbortController = useRef<AbortController | null>(null);

  useEffect(() => () => {
    histogramAbortController.current?.abort();
    histogramAbortController.current = null;
  }, []);

  const histogramRangeReady = loadedHistogramRangeKey === histogramRangeKey;

  // Loads the histogram of the query's mode, with the unfiltered baseline while
  // filters are active. preserveExisting keeps the current bars on screen until
  // the new ones arrive (live refresh).
  const loadHistogram = useCallback((query: HistogramQuery, preserveExisting = false) => {
    const load = async <T extends { bucket: string }>(source: {
      fetch: (filter: EventsFilter, bucket: string, minDate: string, signal: AbortSignal) => Promise<T[]>;
      points: (bar: T) => number;
      setData: (data: T[]) => void;
      setBaseline: (data: T[]) => void;
      failureLog: string;
      // Shown when the failure carries no message.
      failure: string;
    }) => {
      histogramAbortController.current?.abort();
      const controller = new AbortController();
      histogramAbortController.current = controller;
      setHistogramLoading(true);
      setHistogramLoadError(null);
      if (!preserveExisting) {
        source.setData([]);
        source.setBaseline([]);
      }
      let awaitsFittedQuery = false;
      try {
        const [data, baseline] = await Promise.all([
          source.fetch(query.filter, query.bucketSize, query.minDate, controller.signal),
          query.baseline
            ? source.fetch(query.baseline, query.bucketSize, query.minDate, controller.signal)
            : Promise.resolve([]),
        ]);
        if (controller.signal.aborted) return;
        if (query.fitKey) {
          const sumPoints = (bars: T[]) => bars.reduce((sum, bar) => sum + source.points(bar), 0);
          const drawn = baseline?.length ? baseline : data || [];
          const range = fitHistogramRange(
            (data || []).map((bar) => ({ bucket: bar.bucket, points: source.points(bar) })),
            drawn,
            query.bucketSize,
          );
          if (range) {
            awaitsFittedQuery = true;
            onHistogramFit({
              ...range,
              key: query.fitKey,
              selectedPoints: sumPoints(data || []),
              windowPoints: sumPoints(drawn),
            });
            return;
          }
        }
        source.setData(data || []);
        source.setBaseline(baseline || []);
        setLoadedHistogramRangeKey(query.rangeKey);
      } catch (err) {
        if (isAbortError(err)) return;
        if (histogramAbortController.current !== controller) return;
        console.error(source.failureLog, err);
        if (!preserveExisting) {
          source.setData([]);
          source.setBaseline([]);
          setLoadedHistogramRangeKey(null);
        }
        setHistogramLoadError(err instanceof Error ? err.message : source.failure);
      } finally {
        if (histogramAbortController.current === controller && !awaitsFittedQuery) {
          setHistogramLoading(false);
        }
      }
    };
    return query.mode === 'count'
      ? load({
          fetch: api.getBucketsByType,
          points: (bar) => bar.total || 0,
          setData: setBuckets,
          setBaseline: setBaselineBuckets,
          failureLog: 'Failed to load buckets:',
          failure: 'Timeline counts could not be loaded.',
        })
      : load({
          fetch: api.getBucketsByScore,
          points: (bar) => bar.count || 0,
          setData: setScoreBuckets,
          setBaseline: setBaselineScoreBuckets,
          failureLog: 'Failed to load score buckets:',
          failure: 'Timeline scores could not be loaded.',
        });
  }, [onHistogramFit]);

  return {
    buckets,
    scoreBuckets,
    baselineBuckets,
    baselineScoreBuckets,
    histogramLoading,
    histogramLoadError,
    histogramRangeReady,
    loadHistogram,
  };
}
