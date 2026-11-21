import { describe, expect, it } from 'vitest';
import type { IngestScanSummary } from '../api/types';
import {
  LIVE_ACTIVE_WINDOW_MS,
  LIVE_DENSITIES,
  clipLink,
  countLinkStates,
  drawnHosts,
  flowSpeed,
  formatRate,
  formatSpan,
  layoutLiveMap,
  liveHosts,
  rateFromSamples,
  scanLinkState,
  type LiveDensity,
} from './liveMap';

const NOW = Date.parse('2026-08-24T12:00:00.000Z');
const ago = (seconds: number) => new Date(NOW - seconds * 1000).toISOString();

describe('scanLinkState', () => {
  it('is sending while a record arrived in the last five minutes', () => {
    expect(scanLinkState({ last_received_at: ago(10) }, NOW)).toBe('sending');
    expect(scanLinkState({ last_received_at: ago(LIVE_ACTIVE_WINDOW_MS / 1000) }, NOW)).toBe('sending');
    // Whether the connection is still open does not matter then.
    expect(scanLinkState({ last_received_at: ago(10), connected: false }, NOW)).toBe('sending');
  });

  it('is quiet when the connection is open and nothing arrived for five minutes', () => {
    expect(scanLinkState({ last_received_at: ago(301), connected: true }, NOW)).toBe('quiet');
    expect(scanLinkState({ last_received_at: ago(3600), active_connections: 1 }, NOW)).toBe('quiet');
  });

  it('is silent, or an error, without a connection and without a record for five minutes', () => {
    expect(scanLinkState({ last_received_at: ago(301) }, NOW)).toBe('silent');
    expect(scanLinkState({}, NOW)).toBe('silent');
    expect(scanLinkState({ last_received_at: ago(301), last_error_message: 'out of memory' }, NOW)).toBe('error');
  });

  it('is complete once THOR reported the end, whatever arrived since', () => {
    expect(scanLinkState({ finish_observed: true, last_received_at: ago(1), connected: true }, NOW)).toBe('complete');
    expect(scanLinkState({ finish_observed: true, last_error_message: 'late' }, NOW)).toBe('complete');
  });

  it('keeps an error of a scan that still sends from stopping it', () => {
    // THOR reports errors and goes on, such as a file it could not open.
    expect(scanLinkState({ last_received_at: ago(5), last_error_message: 'could not open' }, NOW)).toBe('sending');
  });
});

describe('liveHosts', () => {
  const scans: IngestScanSummary[] = [
    {
      scan_ref: 'b-old', hostname: 'HOST-B', scan_id: 'old', records: 900, finish_observed: true,
      first_received_at: ago(7200), last_received_at: ago(7000), os_family: 'windows', os_name: 'Windows Server 2025',
      active_modules: ['Autoruns', 'Filescan'], finished_modules: ['Autoruns', 'Filescan'],
    },
    {
      scan_ref: 'a', hostname: 'host-a', scan_id: 'a', records: 40, first_received_at: ago(600),
      last_received_at: ago(20), os_family: 'Linux', os_name: 'Ubuntu 24.04',
      thor_version: ' 11.0.0 ', assessments: { alerts: 1, warnings: 2, notices: 3, infos: 9 },
    },
    {
      scan_ref: 'b-new', hostname: 'host-b', scan_id: 'new', records: 12, first_received_at: ago(300),
      last_received_at: ago(4), last_module: 'WER', active_modules: ['Autoruns', 'Filescan'],
      finished_modules: ['Autoruns'], running_modules: ['Filescan'],
    },
    { scan_ref: 'x', records: 3, first_received_at: ago(100), kind: 'thunderstorm_service' },
  ];

  it('groups the scans of a host, whatever the case of its name, and shows the one that sends', () => {
    const hosts = liveHosts(scans, [{ hostname: 'host-b', scan_id: 'new', bytes: 2048 }], NOW);
    expect(hosts.map((host) => [host.key, host.hostname, host.scan.scan_id, host.state, host.scans.length])).toEqual([
      // In the order in which each host first sent a record.
      ['host-b', 'host-b', 'new', 'sending', 2],
      ['host-a', 'host-a', 'a', 'sending', 1],
      // A scan that names no time of a record sends nothing.
      ['unknown host', 'Unknown host', undefined, 'silent', 1],
    ]);
    expect(hosts[0]).toMatchObject({
      records: 12,
      bytes: 2048,
      progress: { finished: 1, total: 2, running: ['Filescan'] },
      // The scan that sends has not named its platform yet; an earlier scan did.
      osFamily: 'windows',
      osName: 'Windows Server 2025',
    });
    expect(hosts[1]).toMatchObject({
      alerts: 1, warnings: 2, notices: 3, osFamily: 'linux', osName: 'Ubuntu 24.04', thorVersion: '11.0.0', bytes: undefined,
    });
    expect(hosts[2].thunderstorm).toBe('service');
    expect(countLinkStates(hosts)).toEqual({ sending: 2, quiet: 0, silent: 1, error: 0, complete: 0 });
  });

  it('shows the latest scan of a host that sends no more', () => {
    const hosts = liveHosts(scans.slice(0, 1), undefined, NOW);
    expect(hosts.map((host) => [host.scan.scan_id, host.state])).toEqual([['old', 'complete']]);
  });

  it('shows a finished scan over an earlier attempt of the host that broke off', () => {
    const hosts = liveHosts([
      { hostname: 'h', scan_id: 'broken', records: 900, first_received_at: ago(9000), last_received_at: ago(8000) },
      { hostname: 'h', scan_id: 'done', records: 5000, finish_observed: true, first_received_at: ago(7000), last_received_at: ago(6000) },
    ], undefined, NOW);
    expect(hosts.map((host) => [host.scan.scan_id, host.state, host.records, host.scans.map((scan) => scan.scan_id)]))
      .toEqual([['done', 'complete', 5000, ['done', 'broken']]]);
    // An attempt that is connected again leads over the finished scan.
    const again = liveHosts([
      { hostname: 'h', scan_id: 'retry', connected: true, first_received_at: ago(9000), last_received_at: ago(8000) },
      { hostname: 'h', scan_id: 'done', finish_observed: true, first_received_at: ago(7000), last_received_at: ago(6000) },
    ], undefined, NOW);
    expect(again.map((host) => [host.scan.scan_id, host.state])).toEqual([['retry', 'quiet']]);
  });

  it('has no progress for a scan that named no modules, or a list of another shape', () => {
    const broken = { hostname: 'h', active_modules: 'Filescan' } as unknown as IngestScanSummary;
    expect(liveHosts([broken], undefined, NOW)[0].progress).toBeUndefined();
    expect(liveHosts([{ hostname: 'h' }], undefined, NOW)[0].progress).toBeUndefined();
  });
});

describe('rates', () => {
  it('measures the records a second between the readings of the last 20 seconds', () => {
    expect(rateFromSamples([])).toBe(0);
    expect(rateFromSamples([{ t: 0, records: 10 }])).toBe(0);
    expect(rateFromSamples([{ t: 0, records: 10 }, { t: 5_000, records: 60 }])).toBe(10);
    // The reading from a minute ago does not count.
    expect(rateFromSamples([
      { t: 0, records: 0 },
      { t: 60_000, records: 6_000 },
      { t: 70_000, records: 6_020 },
    ])).toBe(2);
    // After a pause in the readings: the average since the reading before.
    expect(rateFromSamples([{ t: 0, records: 0 }, { t: 60_000, records: 120 }])).toBe(2);
    // A count never falls; if it does, there is no rate to show.
    expect(rateFromSamples([{ t: 0, records: 50 }, { t: 5_000, records: 10 }])).toBe(0);
  });

  it('names the speed of a flow and formats a rate and a span', () => {
    expect([0, 0.4, 2, 24.9, 25, 4000].map(flowSpeed)).toEqual(['none', 'slow', 'medium', 'medium', 'fast', 'fast']);
    expect([0, 0.44, 9.96, 12.4, 999.4, 1250].map(formatRate)).toEqual(['0/s', '0.4/s', '10.0/s', '12/s', '999/s', '1.3k/s']);
    expect([0, 59_400, 60_000, 3_599_000, 3_600_000, 90_000_000].map(formatSpan)).toEqual(['0s', '59s', '1m', '59m', '1h', '1d']);
  });
});

describe('layoutLiveMap', () => {
  const canvas = { width: 1150, height: 580, hub: { width: 276, height: 184 } };
  const all: LiveDensity[] = ['card', 'compact', 'chip', 'dot'];

  // Whether two boxes of a density whose centres are these points overlap.
  function overlaps(density: LiveDensity, left: { x: number; y: number }, right: { x: number; y: number }): boolean {
    const { width, height } = LIVE_DENSITIES[density];
    return Math.abs(left.x - right.x) < width && Math.abs(left.y - right.y) < height;
  }

  it.each([1, 2, 5, 11, 12, 20, 30, 60, 150, 400])('places %i hosts apart from each other and from the service', (count) => {
    const layout = layoutLiveMap(count, canvas, all);
    const { width, height } = LIVE_DENSITIES[layout.density];
    expect(layout.points).toHaveLength(Math.min(count, layout.capacity));
    for (const [index, point] of layout.points.entries()) {
      // On the canvas.
      expect(point.x - width / 2).toBeGreaterThanOrEqual(0);
      expect(point.x + width / 2).toBeLessThanOrEqual(canvas.width);
      expect(point.y - height / 2).toBeGreaterThanOrEqual(0);
      expect(point.y + height / 2).toBeLessThanOrEqual(canvas.height);
      // Clear of the service in the middle.
      const clearOfHub = Math.abs(point.x - canvas.width / 2) >= (canvas.hub.width + width) / 2
        || Math.abs(point.y - canvas.height / 2) >= (canvas.hub.height + height) / 2;
      expect(clearOfHub).toBe(true);
      for (const other of layout.points.slice(index + 1)) {
        expect(overlaps(layout.density, point, other)).toBe(false);
      }
    }
  });

  it('shows less of each host as more hosts appear', () => {
    const densities = [1, 12, 13, 30, 31, 100, 101, 300].map((count) => layoutLiveMap(count, canvas, all).density);
    // Each density holds no fewer hosts than the one before it.
    const order = densities.map((density) => all.indexOf(density));
    expect([...order].sort((left, right) => left - right)).toEqual(order);
    expect(densities[0]).toBe('card');
    expect(densities[densities.length - 1]).toBe('dot');
  });

  it('starts with names when details are off', () => {
    expect(layoutLiveMap(3, canvas, ['chip', 'dot']).density).toBe('chip');
  });

  it('lets one ring grow with its hosts', () => {
    const few = layoutLiveMap(2, canvas, all);
    const more = layoutLiveMap(10, canvas, all);
    expect([few.density, more.density, few.rings.length, more.rings.length]).toEqual(['card', 'card', 1, 1]);
    expect(few.rings[0].rx).toBeLessThan(more.rings[0].rx);
  });

  it('draws as many hosts as the canvas holds and says how many that is', () => {
    const layout = layoutLiveMap(5000, canvas, all);
    expect(layout.density).toBe('dot');
    expect(layout.capacity).toBeGreaterThan(200);
    expect(layout.points).toHaveLength(layout.capacity);
    expect(layout.rings.length).toBeGreaterThan(1);
  });

  it('places nothing on a canvas too small for a host', () => {
    const layout = layoutLiveMap(3, { width: 200, height: 150, hub: canvas.hub }, all);
    expect([layout.points.length, layout.capacity]).toEqual([0, 0]);
  });
});

describe('drawnHosts', () => {
  const scans: IngestScanSummary[] = [
    { hostname: 'done-old', finish_observed: true, first_received_at: ago(900), last_received_at: ago(800) },
    { hostname: 'sending', first_received_at: ago(700), last_received_at: ago(5) },
    { hostname: 'done-new', finish_observed: true, first_received_at: ago(600), last_received_at: ago(400) },
    { hostname: 'silent', first_received_at: ago(500), last_received_at: ago(450) },
  ];
  const hosts = liveHosts(scans, undefined, NOW);

  it('draws all hosts while there is room', () => {
    expect(drawnHosts(hosts, 4).map((host) => host.key)).toEqual(['done-old', 'sending', 'done-new', 'silent']);
  });

  it('draws the hosts that send first, then those that sent last, in their order', () => {
    expect(drawnHosts(hosts, 3).map((host) => host.key)).toEqual(['sending', 'done-new', 'silent']);
    expect(drawnHosts(hosts, 1).map((host) => host.key)).toEqual(['sending']);
  });
});

describe('clipLink', () => {
  it('ends a link at the edge of the box around each end', () => {
    expect(clipLink({ x: 0, y: 100 }, { width: 40, height: 20 }, { x: 200, y: 100 }, { width: 100, height: 60 }))
      .toEqual({ x1: 20, y1: 100, x2: 150, y2: 100 });
    expect(clipLink({ x: 100, y: 0 }, { width: 40, height: 20 }, { x: 100, y: 200 }, { width: 100, height: 60 }))
      .toEqual({ x1: 100, y1: 10, x2: 100, y2: 170 });
  });

  it('draws no link between boxes that touch', () => {
    expect(clipLink({ x: 0, y: 0 }, { width: 40, height: 20 }, { x: 30, y: 0 }, { width: 40, height: 20 })).toBeUndefined();
    expect(clipLink({ x: 5, y: 5 }, { width: 40, height: 20 }, { x: 5, y: 5 }, { width: 40, height: 20 })).toBeUndefined();
  });
});
