// Coverage figures shared by the scope bar, the case summary, the case list,
// the import summary and the Operations view, so they read the same
// everywhere.

export interface TimelineRowCounts {
  timeline_timed_rows?: number;
}

/**
 * The timestamped timeline points. The case metadata and the import counts
 * always carry them: for metadata written before the importer counted them,
 * the server derives them from the expanded and the untimed rows.
 */
export function timelinePointCount(counts: TimelineRowCounts): number {
  return counts.timeline_timed_rows ?? 0;
}

/**
 * The share of assessments with a timeline time, to one decimal and rounded
 * down: 9,999 of 10,000 reads 99.9, and only full coverage reads 100.0.
 */
export function timedAssessmentPercent(timed: number, total: number): string {
  if (!(total > 0)) return '0.0';
  return (Math.floor((timed * 1000) / total) / 10).toFixed(1);
}
