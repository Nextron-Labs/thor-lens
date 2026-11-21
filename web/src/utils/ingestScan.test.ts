import { describe, expect, it } from 'vitest';
import type { IngestScanSummary } from '../api/types';
import {
  formatModuleProgress,
  formatScanRuntime,
  scanCompletion,
  scanCurrentModule,
  scanEndedAt,
  scanIdentityKey,
  scanIsComplete,
  scanIsConnected,
  scanKindDescription,
  scanKindLabel,
  scanModuleProgress,
  scanRowKey,
  scanRuntime,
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
    [{ finish_observed: false }, false],
    [{ finish_observed: true }, true],
  ])('%j -> %s', (scan, expected) => {
    expect(scanIsComplete(scan)).toBe(expected);
  });
});

describe('scanState', () => {
  it.each<[IngestScanSummary, string | undefined, string]>([
    // The completion marker and then the lifecycle decide.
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
    [{}, 'gray', 'Completion not observed'],
  ])('%j -> %s %j', (scan, color, label) => {
    expect(scanCompletion(scan)).toEqual({ color, label });
    expect(scanStatus(scan)).toEqual({ color, label });
  });

  it('reads an unfinished, disconnected scan with an error as Error', () => {
    expect(scanStatus({ last_error_message: 'connection reset' }))
      .toEqual({ color: 'red', label: 'Error' });
    expect(scanCompletion({ last_error_message: 'connection reset' }))
      .toEqual({ color: 'gray', label: 'Completion not observed' });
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

describe('Thunderstorm kinds', () => {
  const collection: IngestScanSummary = { hostname: 'web-01', kind: 'thunderstorm_collection', service_hostname: 'storm' };
  const service: IngestScanSummary = { hostname: 'storm', kind: 'thunderstorm_service' };

  it('labels what a Thunderstorm service sent and nothing else', () => {
    expect(scanKindLabel(collection)).toBe('Thunderstorm collection');
    expect(scanKindLabel(service)).toBe('Thunderstorm service');
    expect(scanKindLabel({ hostname: 'ws01' })).toBeUndefined();
    expect(scanKindLabel({ hostname: 'ws01', kind: 'something-newer' })).toBeUndefined();
    expect(scanKindDescription(collection)).toContain('Thunderstorm service storm');
    expect(scanKindDescription({ hostname: 'ws01' })).toBeUndefined();
  });

  it('does not promise a completion that a Thunderstorm stream never reports', () => {
    expect(scanCompletion(collection).label).toBe('End not observable');
    expect(scanCompletion(service).label).toBe('End not observable');
    expect(scanCompletion({ ...collection, connected: true }).label).toBe('Receiving');
    expect(scanCompletion({ hostname: 'ws01' }).label).toBe('Completion not observed');
  });
});

describe('scan times', () => {
  const started = '2026-08-24T12:00:00.000Z';

  it('ends a scan only with THOR\'s completion record', () => {
    expect(scanEndedAt({ startup_observed_at: started, last_received_at: '2026-08-24T12:10:00.000Z' })).toBeUndefined();
    expect(scanEndedAt({ finish_observed: true, finish_end_time: '2026-08-24T12:30:00.000Z', finish_observed_at: '2026-08-24T12:30:02.000Z' }))
      .toBe('2026-08-24T12:30:00.000Z');
    // A completion record without an end time ended when it was received.
    expect(scanEndedAt({ finish_observed: true, finish_observed_at: '2026-08-24T12:30:02.000Z' })).toBe('2026-08-24T12:30:02.000Z');
  });

  it('measures the runtime from the start to the end, or to the last record while the scan runs', () => {
    expect(scanRuntime({ startup_observed_at: started, finish_observed: true, finish_end_time: '2026-08-24T14:14:20.000Z' }))
      .toEqual({ milliseconds: 8_060_000, running: false });
    expect(scanRuntime({ first_received_at: started, last_received_at: '2026-08-24T12:00:45.000Z' }))
      .toEqual({ milliseconds: 45_000, running: true });
    // Without a start, or with an end before it, there is no runtime to show.
    expect(scanRuntime({ last_received_at: '2026-08-24T12:00:45.000Z' })).toBeUndefined();
    expect(scanRuntime({ startup_observed_at: started, finish_observed: true, finish_end_time: '2026-08-24T11:00:00.000Z' })).toBeUndefined();
    expect(scanRuntime({ startup_observed_at: started, last_received_at: 'not a time' })).toBeUndefined();
  });

  it('formats a runtime in its two largest units', () => {
    expect([45_000, 843_000, 8_060_000, 0].map(formatScanRuntime)).toEqual(['45s', '14m 03s', '2h 14m', '0s']);
  });

  it('names the module of a running scan only', () => {
    expect(scanCurrentModule({ last_module: ' Filescan ' })).toBe('Filescan');
    expect(scanCurrentModule({ last_module: 'Report', finish_observed: true })).toBeUndefined();
    expect(scanCurrentModule({})).toBeUndefined();
    // The module that runs, not the feature that sent the last record.
    expect(scanCurrentModule({ last_module: 'WER', running_modules: ['Filescan'] })).toBe('Filescan');
    expect(scanCurrentModule({ last_module: 'WER', running_modules: ['Filescan'], finished_modules: ['Filescan'] })).toBe('WER');
  });

  it('says how far a scan is by the modules THOR said it runs', () => {
    const progress = scanModuleProgress({
      active_modules: ['Autoruns', 'ProcessCheck', ' Filescan ', 'Users', 'Autoruns'],
      finished_modules: ['Autoruns', 'ProcessCheck'],
      running_modules: ['Filescan'],
    });
    expect(progress).toEqual({
      modules: [
        { name: 'Autoruns', state: 'finished' },
        { name: 'ProcessCheck', state: 'finished' },
        { name: 'Filescan', state: 'running' },
        { name: 'Users', state: 'pending' },
      ],
      finished: 2,
      running: ['Filescan'],
      total: 4,
    });
    expect(formatModuleProgress(progress!)).toBe('2 of 4');
  });

  it('counts a module THOR did not announce, and knows no total without an announcement', () => {
    // A module that ran without being announced follows the announced ones.
    expect(scanModuleProgress({ active_modules: ['Autoruns'], finished_modules: ['Autoruns', 'Extra'] }))
      .toMatchObject({ total: 2, finished: 2, modules: [{ name: 'Autoruns', state: 'finished' }, { name: 'Extra', state: 'finished' }] });
    // THOR 10 writes when a module starts and ends, and names no list.
    const unannounced = scanModuleProgress({ finished_modules: ['Autoruns'], running_modules: ['Filescan'] });
    expect(unannounced).toMatchObject({ total: undefined, finished: 1, running: ['Filescan'] });
    expect(formatModuleProgress(unannounced!)).toBe('1 finished');
    expect(scanModuleProgress({})).toBeUndefined();
    expect(scanModuleProgress({ active_modules: 'Filescan' } as unknown as IngestScanSummary)).toBeUndefined();
  });

  it('joins a scan with its source and its log by host and scan ID', () => {
    expect(scanIdentityKey('HOST-A', 'S-1')).toBe(scanIdentityKey('HOST-A', 'S-1'));
    expect(scanIdentityKey('HOST-A', 'S-1')).not.toBe(scanIdentityKey('HOST-AS', '-1'));
  });
});
