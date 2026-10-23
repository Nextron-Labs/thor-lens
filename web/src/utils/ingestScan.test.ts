import { describe, expect, it } from 'vitest';
import type { IngestScanSummary } from '../api/types';
import {
  scanCompletion,
  scanIsComplete,
  scanIsConnected,
  scanRowKey,
  scanState,
  scanStatus,
  stableScanOrder,
} from './ingestScan';

describe('scanIsConnected', () => {
  it.each<[IngestScanSummary, boolean]>([
    [{}, false],
    [{ connected: true }, true],
    [{ connected: false, active_connections: 0 }, false],
    [{ connected: false, active_connections: 2 }, true],
  ])('%j -> %s', (scan, expected) => {
    expect(scanIsConnected(scan)).toBe(expected);
  });
});

describe('scanIsComplete', () => {
  it.each<[IngestScanSummary, boolean]>([
    [{}, false],
    [{ state: 'complete' }, true],
    [{ scan_state: 'complete' }, true],
    // `state` wins over `scan_state`.
    [{ state: 'partial', scan_state: 'complete' }, false],
    [{ state: 'partial', finish_observed: true }, true],
    [{ completion_evidence: 'reported_complete' }, true],
    [{ source_status: 'reported_complete' }, true],
    [{ completion_evidence: 'partial_unknown', source_status: 'completion_not_observed' }, false],
  ])('%j -> %s', (scan, expected) => {
    expect(scanIsComplete(scan)).toBe(expected);
  });
});

describe('scanState', () => {
  it.each<[IngestScanSummary, string | undefined, string]>([
    // A reported state wins over the lifecycle and the completion marker.
    [{ state: 'partial', finish_observed: true }, 'open', 'partial'],
    [{ scan_state: 'receiving' }, 'published', 'receiving'],
    [{ state: 'complete', scan_state: 'partial' }, undefined, 'complete'],
    // Without one, the completion marker and then the lifecycle decide.
    [{ finish_observed: true }, 'open', 'complete'],
    [{}, 'open', 'receiving'],
    [{}, 'finalizing', 'partial'],
    [{}, 'published', 'partial'],
    [{}, 'sealed', 'unknown'],
    [{}, undefined, 'unknown'],
  ])('%j in lifecycle %s -> %s', (scan, lifecycle, expected) => {
    expect(scanState(scan, lifecycle)).toBe(expected);
  });
});

describe('scanCompletion and scanStatus', () => {
  it.each<[IngestScanSummary, string, string]>([
    [{ connected: true, finish_observed: true }, 'blue', 'Receiving'],
    [{ finish_observed: true }, 'green', 'Complete'],
    [{ state: 'partial' }, 'orange', 'Incomplete'],
    [{ state: 'receiving' }, 'orange', 'Completion not observed'],
    [{}, 'gray', 'Completion not observed'],
  ])('%j -> %s %j', (scan, color, label) => {
    expect(scanCompletion(scan)).toEqual({ color, label });
    expect(scanStatus(scan)).toEqual({ color, label });
  });

  it('reads an unfinished, disconnected scan with an error as Error', () => {
    expect(scanStatus({ state: 'partial', last_error_message: 'connection reset' }))
      .toEqual({ color: 'red', label: 'Error' });
    expect(scanCompletion({ state: 'partial', last_error_message: 'connection reset' }))
      .toEqual({ color: 'orange', label: 'Incomplete' });
  });

  it('keeps the completion badge for a connected or complete scan with an error', () => {
    expect(scanStatus({ connected: true, last_error_message: 'x' }))
      .toEqual({ color: 'blue', label: 'Receiving' });
    expect(scanStatus({ finish_observed: true, last_error_message: 'x' }))
      .toEqual({ color: 'green', label: 'Complete' });
  });
});

describe('scanRowKey', () => {
  it('uses the scan reference when there is one', () => {
    expect(scanRowKey({ scan_ref: 'ref-1', hostname: 'ws01', scan_id: 's1' }, 3)).toBe('ref-1');
  });

  it('falls back to host, scan ID and first receive time, then to placeholders and the index', () => {
    expect(scanRowKey({ hostname: 'ws01', scan_id: 's1', first_received_at: '2026-10-01T00:00:00Z' }, 3))
      .toBe('ws01\u0000s1\u00002026-10-01T00:00:00Z');
    expect(scanRowKey({}, 3)).toBe('unknown\u0000unknown\u00003');
  });
});

describe('stableScanOrder', () => {
  const ids = (scans: IngestScanSummary[]) =>
    [...scans].sort(stableScanOrder).map((scan) => scan.scan_id);

  it('orders by first receive time, else startup time, and puts scans without either last', () => {
    expect(ids([
      { scan_id: 'none' },
      { scan_id: 'late', first_received_at: '2026-10-02T00:00:00Z' },
      { scan_id: 'startup', startup_observed_at: '2026-10-01T12:00:00Z' },
      { scan_id: 'early', first_received_at: '2026-10-01T00:00:00Z' },
    ])).toEqual(['early', 'startup', 'late', 'none']);
  });

  it('breaks ties by scan reference, else by host and scan ID', () => {
    const at = '2026-10-01T00:00:00Z';
    expect(ids([
      { scan_id: 'b', hostname: 'ws01', first_received_at: at },
      { scan_id: 'a', hostname: 'ws02', first_received_at: at },
      { scan_id: 'c', hostname: 'ws01', first_received_at: at },
    ])).toEqual(['b', 'c', 'a']);
    expect(ids([
      { scan_id: 'y', scan_ref: 'ref-2' },
      { scan_id: 'x', scan_ref: 'ref-1' },
    ])).toEqual(['x', 'y']);
  });
});
