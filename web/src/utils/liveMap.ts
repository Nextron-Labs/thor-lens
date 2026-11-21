import type { IngestScanSummary, IngestSourceSummary } from '../api/types';
import {
  scanIdentityKey,
  scanIsComplete,
  scanIsConnected,
  scanModuleProgress,
  type ScanModuleProgress,
} from './ingestScan';

// The live view of a receiver: the service in the middle and the hosts that
// send to it around it. This file holds what the view computes: the state of
// a host's link, the hosts of a set of scans, where each host stands, and how
// many records a second arrive.

/** A link counts as sending while its host sent a record in this time. */
export const LIVE_ACTIVE_WINDOW_MS = 5 * 60_000;

/**
 * The state of a host's link to the service:
 * - `sending`: a record of an unfinished scan arrived in the last 5 minutes.
 * - `quiet`: the connection is open, and no record arrived for 5 minutes.
 *   THOR sends nothing while a module finds nothing to report.
 * - `silent`: no connection and no record for 5 minutes, and THOR reported
 *   no end of the scan.
 * - `error`: as `silent`, and the scan's last message was an error.
 * - `complete`: THOR reported the end of the scan.
 */
export type LinkState = 'sending' | 'quiet' | 'silent' | 'error' | 'complete';

/** The order in which states lead a list: what happens now comes first. */
export const LINK_STATE_ORDER: readonly LinkState[] = ['sending', 'quiet', 'error', 'silent', 'complete'];

export const LINK_STATE_LABELS: Readonly<Record<LinkState, string>> = {
  sending: 'Sending',
  quiet: 'Connected, quiet',
  silent: 'No data',
  error: 'Error',
  complete: 'Complete',
};

function timeOf(value: string | undefined): number | undefined {
  const time = Date.parse(value ?? '');
  return Number.isFinite(time) ? time : undefined;
}

export function scanLinkState(scan: IngestScanSummary, nowMs: number): LinkState {
  if (scanIsComplete(scan)) return 'complete';
  const last = timeOf(scan.last_received_at);
  if (last !== undefined && nowMs - last <= LIVE_ACTIVE_WINDOW_MS) return 'sending';
  if (scanIsConnected(scan)) return 'quiet';
  return scan.last_error_message ? 'error' : 'silent';
}

// Whether records arrive, or can arrive at any moment, on a link.
function isLinkUp(state: LinkState): boolean {
  return state === 'sending' || state === 'quiet';
}

export type OSFamily = 'windows' | 'linux' | 'macos';

const OS_FAMILIES = new Set<string>(['windows', 'linux', 'macos']);

/** A host of the live view: the scans it sent, led by the one it shows. */
export interface LiveHost {
  // The host's name without case, which joins its scans.
  key: string;
  hostname: string;
  // The scan the host shows: the one that sends or is connected, else the
  // one that sent last.
  scan: IngestScanSummary;
  // Every scan of the host, the shown one first.
  scans: IngestScanSummary[];
  state: LinkState;
  // Of the shown scan.
  records: number;
  bytes?: number;
  alerts: number;
  warnings: number;
  notices: number;
  // How far the shown scan is, when THOR said which modules it runs.
  progress?: ScanModuleProgress;
  lastReceivedMs?: number;
  firstSeenMs: number;
  osFamily?: OSFamily;
  osName?: string;
  thorVersion?: string;
  // What a Thunderstorm service sent instead of the scan of a host.
  thunderstorm?: 'service' | 'collection';
}

function count(counts: Record<string, number> | undefined, level: string): number {
  const value = counts?.[level];
  return typeof value === 'number' && Number.isFinite(value) ? value : 0;
}

/**
 * The hosts of scans, in the order in which each first sent a record, so that
 * a host keeps its place while others appear.
 */
export function liveHosts(
  scans: readonly IngestScanSummary[],
  sources: readonly IngestSourceSummary[] | undefined,
  nowMs: number,
): LiveHost[] {
  const bytes = new Map<string, number>();
  for (const source of sources ?? []) {
    if (source.bytes !== undefined) bytes.set(scanIdentityKey(source.hostname, source.scan_id), source.bytes);
  }
  const groups = new Map<string, IngestScanSummary[]>();
  for (const scan of scans) {
    const hostname = scan.hostname?.trim() || 'Unknown host';
    const key = hostname.toLowerCase();
    const group = groups.get(key);
    if (group) group.push(scan);
    else groups.set(key, [scan]);
  }
  const hosts: LiveHost[] = [];
  for (const [key, group] of groups) {
    const ranked = group
      .map((scan) => ({
        scan,
        state: scanLinkState(scan, nowMs),
        last: timeOf(scan.last_received_at) ?? timeOf(scan.first_received_at) ?? 0,
      }))
      // The scan whose link is up leads; of the others the latest, so that a
      // finished scan leads over an earlier attempt that broke off.
      .sort((left, right) => (
        Number(isLinkUp(right.state)) - Number(isLinkUp(left.state))
        || LINK_STATE_ORDER.indexOf(isLinkUp(left.state) ? left.state : 'complete')
          - LINK_STATE_ORDER.indexOf(isLinkUp(right.state) ? right.state : 'complete')
        || right.last - left.last
        || (left.scan.scan_id ?? '').localeCompare(right.scan.scan_id ?? '')
      ));
    const { scan, state } = ranked[0];
    const firstSeen = group
      .map((entry) => timeOf(entry.first_received_at) ?? timeOf(entry.startup_observed_at))
      .filter((time): time is number => time !== undefined);
    // An earlier scan of the host may name the platform that this one has
    // not named yet.
    const described = ranked.find((entry) => entry.scan.os_family || entry.scan.os_name)?.scan;
    const family = described?.os_family?.toLowerCase();
    hosts.push({
      key,
      hostname: scan.hostname?.trim() || 'Unknown host',
      scan,
      scans: ranked.map((entry) => entry.scan),
      state,
      records: scan.records ?? 0,
      bytes: bytes.get(scanIdentityKey(scan.hostname, scan.scan_id)),
      alerts: count(scan.assessments, 'alerts'),
      warnings: count(scan.assessments, 'warnings'),
      notices: count(scan.assessments, 'notices'),
      progress: scanModuleProgress(scan),
      lastReceivedMs: timeOf(scan.last_received_at),
      firstSeenMs: firstSeen.length > 0 ? Math.min(...firstSeen) : Number.MAX_SAFE_INTEGER,
      osFamily: family && OS_FAMILIES.has(family) ? (family as OSFamily) : undefined,
      osName: described?.os_name?.trim() || undefined,
      thorVersion: scan.thor_version?.trim() || undefined,
      thunderstorm: scan.kind === 'thunderstorm_service'
        ? 'service'
        : scan.kind === 'thunderstorm_collection' ? 'collection' : undefined,
    });
  }
  return hosts.sort((left, right) => left.firstSeenMs - right.firstSeenMs || left.key.localeCompare(right.key));
}

/** How many hosts are in each state. */
export function countLinkStates(hosts: readonly LiveHost[]): Record<LinkState, number> {
  const counts: Record<LinkState, number> = { sending: 0, quiet: 0, silent: 0, error: 0, complete: 0 };
  for (const host of hosts) counts[host.state] += 1;
  return counts;
}

// --- Rates ---------------------------------------------------------------

export interface RateSample {
  // When the count was read, in milliseconds.
  t: number;
  records: number;
}

/** The window over which a rate is averaged. */
export const RATE_WINDOW_MS = 20_000;

/**
 * Records a second over the last RATE_WINDOW_MS of samples, which are in the
 * order in which they were read. One sample gives no rate. After a pause in
 * the readings the window holds only the last one; the rate is then the
 * average since the reading before it.
 */
export function rateFromSamples(samples: readonly RateSample[], windowMs = RATE_WINDOW_MS): number {
  if (samples.length < 2) return 0;
  const last = samples[samples.length - 1];
  const inWindow = samples.find((sample) => sample.t >= last.t - windowMs) ?? last;
  const first = inWindow === last ? samples[samples.length - 2] : inWindow;
  const elapsed = last.t - first.t;
  if (elapsed <= 0) return 0;
  return Math.max(0, ((last.records - first.records) / elapsed) * 1000);
}

/** How fast a link's flow moves, by its rate. */
export type FlowSpeed = 'none' | 'slow' | 'medium' | 'fast';

export function flowSpeed(recordsPerSecond: number): FlowSpeed {
  if (!(recordsPerSecond > 0)) return 'none';
  if (recordsPerSecond < 2) return 'slow';
  if (recordsPerSecond < 25) return 'medium';
  return 'fast';
}

/** "0.4/s", "12/s", "1.2k/s". */
export function formatRate(recordsPerSecond: number): string {
  if (!(recordsPerSecond > 0)) return '0/s';
  if (recordsPerSecond < 10) return `${recordsPerSecond.toFixed(1)}/s`;
  if (recordsPerSecond < 1000) return `${Math.round(recordsPerSecond)}/s`;
  return `${(recordsPerSecond / 1000).toFixed(1)}k/s`;
}

/** "12s", "4m", "2h", "3d": how long ago, or how long, without a suffix. */
export function formatSpan(milliseconds: number): string {
  const seconds = Math.max(0, Math.round(milliseconds / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h`;
  return `${Math.floor(hours / 24)}d`;
}

// --- Layout --------------------------------------------------------------

/**
 * How much a host shows: a card of facts, a compact card with its state, a
 * chip with its name, or a dot.
 */
export type LiveDensity = 'card' | 'compact' | 'chip' | 'dot';

interface DensitySpec {
  width: number;
  height: number;
  // The space between two hosts, and between the service and the first ring.
  gap: number;
  hubGap: number;
  maxRings: number;
}

export const LIVE_DENSITIES: Readonly<Record<LiveDensity, DensitySpec>> = {
  card: { width: 196, height: 90, gap: 12, hubGap: 40, maxRings: 2 },
  compact: { width: 184, height: 50, gap: 10, hubGap: 36, maxRings: 2 },
  chip: { width: 158, height: 30, gap: 10, hubGap: 34, maxRings: 4 },
  dot: { width: 16, height: 16, gap: 9, hubGap: 30, maxRings: 12 },
};

export interface LivePoint {
  x: number;
  y: number;
}

export interface LiveRing {
  rx: number;
  ry: number;
}

export interface LiveLayout {
  density: LiveDensity;
  // The centre of each host that is drawn, in the order of the hosts.
  points: LivePoint[];
  // The rings that carry hosts, the outermost first.
  rings: LiveRing[];
  // How many hosts the canvas holds at this density.
  capacity: number;
}

export interface LiveCanvas {
  width: number;
  height: number;
  hub: { width: number; height: number };
}

const RING_SAMPLES = 360;
// A ring is an ellipse pulled towards the corners of its box, so that hosts
// use the width of a wide window: 2 is an ellipse, more is squarer.
const RING_SQUARENESS = 2.8;
// Hosts stand a little further apart than the straight-line estimate asks
// for, because a ring bends between two of them.
const RING_SLACK = 1.08;
const CANVAS_PADDING = 10;
// A single ring is as large as it would be for this many times its hosts.
const RING_AIR = 1.6;

/**
 * Points along a ring around `centre`, from its left end clockwise and back
 * to it: `samples` + 1 points, the last being the first again.
 */
export function ringOutline(ring: LiveRing, centre: LivePoint, samples: number): LivePoint[] {
  const points: LivePoint[] = [];
  const power = 2 / RING_SQUARENESS;
  for (let index = 0; index <= samples; index += 1) {
    const angle = Math.PI + (index / samples) * 2 * Math.PI;
    const cos = Math.cos(angle);
    const sin = Math.sin(angle);
    points.push({
      x: centre.x + ring.rx * Math.sign(cos) * Math.abs(cos) ** power,
      y: centre.y + ring.ry * Math.sign(sin) * Math.abs(sin) ** power,
    });
  }
  return points;
}

interface RingSlots {
  capacity: number;
  place: (n: number) => LivePoint[];
}

// Where hosts of a size stand on a ring around the centre. Two boxes on a
// ring are apart when their centres differ by a box and a gap along either
// axis, so a ring holds more hosts where it runs vertically (they stack)
// than where it runs horizontally. The ring starts at the left and runs
// clockwise.
function ringSlots(ring: LiveRing, centre: LivePoint, spec: DensitySpec): RingSlots {
  const points = ringOutline(ring, centre, RING_SAMPLES);
  const cost = [0];
  for (let index = 1; index < points.length; index += 1) {
    const dx = Math.abs(points[index].x - points[index - 1].x);
    const dy = Math.abs(points[index].y - points[index - 1].y);
    const length = Math.hypot(dx, dy);
    // The distance two neighbours need along this piece of the ring.
    const needed = length === 0
      ? Infinity
      : Math.min(
        dx === 0 ? Infinity : ((spec.width + spec.gap) * length) / dx,
        dy === 0 ? Infinity : ((spec.height + spec.gap) * length) / dy,
      ) * RING_SLACK;
    cost.push(cost[index - 1] + (Number.isFinite(needed) && needed > 0 ? length / needed : 0));
  }
  const total = cost[cost.length - 1];
  return {
    capacity: Math.max(0, Math.floor(total + 1e-6)),
    place: (n) => {
      const placed: LivePoint[] = [];
      let sample = 1;
      for (let index = 0; index < n; index += 1) {
        const target = (index * total) / n;
        while (sample < cost.length - 1 && cost[sample] < target) sample += 1;
        const span = cost[sample] - cost[sample - 1];
        const share = span > 0 ? (target - cost[sample - 1]) / span : 0;
        placed.push({
          x: points[sample - 1].x + (points[sample].x - points[sample - 1].x) * share,
          y: points[sample - 1].y + (points[sample].y - points[sample - 1].y) * share,
        });
      }
      return placed;
    },
  };
}

interface DensityPlan {
  rings: Array<{ ring: LiveRing; slots: RingSlots }>;
  capacity: number;
}

// The rings of a density, the outermost first: the outermost fills the
// canvas, and each further one lies a host and a gap inside the one before,
// as long as it clears the service.
function densityPlan(canvas: LiveCanvas, spec: DensitySpec): DensityPlan {
  const centre = { x: canvas.width / 2, y: canvas.height / 2 };
  const maxRx = canvas.width / 2 - spec.width / 2 - CANVAS_PADDING;
  const maxRy = canvas.height / 2 - spec.height / 2 - CANVAS_PADDING;
  const minRx = canvas.hub.width / 2 + spec.hubGap + spec.width / 2;
  const minRy = canvas.hub.height / 2 + spec.hubGap + spec.height / 2;
  const rings: DensityPlan['rings'] = [];
  for (let index = 0; index < spec.maxRings; index += 1) {
    const ring = { rx: maxRx - index * (spec.width + spec.gap), ry: maxRy - index * (spec.height + spec.gap) };
    if (ring.rx < minRx || ring.ry < minRy) break;
    rings.push({ ring, slots: ringSlots(ring, centre, spec) });
  }
  return { rings, capacity: rings.reduce((sum, { slots }) => sum + slots.capacity, 0) };
}

// One ring for the hosts that fit on one: the smallest between the service
// and the edge of the canvas that leaves them air, so that the ring grows as
// hosts appear and fills the canvas before hosts stand side by side.
function snugRing(count: number, canvas: LiveCanvas, spec: DensitySpec): { ring: LiveRing; slots: RingSlots } | undefined {
  const centre = { x: canvas.width / 2, y: canvas.height / 2 };
  const maxRx = canvas.width / 2 - spec.width / 2 - CANVAS_PADDING;
  const maxRy = canvas.height / 2 - spec.height / 2 - CANVAS_PADDING;
  const minRx = canvas.hub.width / 2 + spec.hubGap + spec.width / 2;
  const minRy = canvas.hub.height / 2 + spec.hubGap + spec.height / 2;
  if (maxRx < minRx || maxRy < minRy) return undefined;
  const ringAt = (share: number) => {
    const ring = { rx: minRx + (maxRx - minRx) * share, ry: minRy + (maxRy - minRy) * share };
    return { ring, slots: ringSlots(ring, centre, spec) };
  };
  const widest = ringAt(1);
  if (widest.slots.capacity < count) return undefined;
  const wanted = Math.min(widest.slots.capacity, Math.ceil(count * RING_AIR));
  // A ring nearer than the first step leaves no room to see a link.
  for (let step = 8; step < 20; step += 1) {
    const candidate = ringAt(step / 20);
    if (candidate.slots.capacity >= wanted) return candidate;
  }
  return widest;
}

/**
 * Where `count` hosts stand around the service on a canvas. It takes the
 * first of `densities` that holds every host, and the last one otherwise;
 * then `points` holds fewer than `count`, and the caller says which hosts it
 * leaves out.
 */
export function layoutLiveMap(count: number, canvas: LiveCanvas, densities: readonly LiveDensity[]): LiveLayout {
  let fallback: LiveLayout = { density: densities[densities.length - 1] ?? 'dot', points: [], rings: [], capacity: 0 };
  for (const density of densities) {
    const spec = LIVE_DENSITIES[density];
    const snug = snugRing(count, canvas, spec);
    if (snug) {
      return { density, points: snug.slots.place(count), rings: [snug.ring], capacity: snug.slots.capacity };
    }
    const plan = densityPlan(canvas, spec);
    const drawn = Math.min(count, plan.capacity);
    // Fill the rings from the outside in, each by its share of the room.
    const points: LivePoint[] = [];
    const rings: LiveRing[] = [];
    let left = drawn;
    let room = plan.capacity;
    for (const { ring, slots } of plan.rings) {
      if (left <= 0) break;
      const share = Math.min(slots.capacity, Math.ceil((left * slots.capacity) / room));
      points.push(...slots.place(share));
      rings.push(ring);
      left -= share;
      room -= slots.capacity;
    }
    const layout: LiveLayout = { density, points, rings, capacity: plan.capacity };
    if (plan.capacity >= count) return layout;
    fallback = layout;
  }
  return fallback;
}

/**
 * Which hosts a canvas with room for `capacity` draws: all of them, or those
 * that send first and then the ones that sent last. The result keeps the
 * order of `hosts`.
 */
export function drawnHosts(hosts: readonly LiveHost[], capacity: number): LiveHost[] {
  if (hosts.length <= capacity) return [...hosts];
  const chosen = new Set(
    [...hosts]
      .sort((left, right) => (
        LINK_STATE_ORDER.indexOf(left.state) - LINK_STATE_ORDER.indexOf(right.state)
        || (right.lastReceivedMs ?? 0) - (left.lastReceivedMs ?? 0)
        || left.key.localeCompare(right.key)
      ))
      .slice(0, capacity)
      .map((host) => host.key),
  );
  return hosts.filter((host) => chosen.has(host.key));
}

/**
 * The part of the line from `from` to `to` that lies outside the box around
 * each end, so that a link ends at the edge of a card and not below it.
 */
export function clipLink(
  from: LivePoint,
  fromBox: { width: number; height: number },
  to: LivePoint,
  toBox: { width: number; height: number },
): { x1: number; y1: number; x2: number; y2: number } | undefined {
  const dx = to.x - from.x;
  const dy = to.y - from.y;
  const length = Math.hypot(dx, dy);
  if (length === 0) return undefined;
  // How far along the line the edge of a box around an end lies.
  const edge = (box: { width: number; height: number }) => Math.min(
    dx === 0 ? Infinity : (box.width / 2) / Math.abs(dx),
    dy === 0 ? Infinity : (box.height / 2) / Math.abs(dy),
  );
  const start = edge(fromBox);
  const end = 1 - edge(toBox);
  if (!(end > start)) return undefined;
  return {
    x1: from.x + dx * start,
    y1: from.y + dy * start,
    x2: from.x + dx * end,
    y2: from.y + dy * end,
  };
}
