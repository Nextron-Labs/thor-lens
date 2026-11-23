import { ActionIcon, Box, Button, Group, SegmentedControl, Text } from '@mantine/core';
import {
  IconBrandApple,
  IconBrandDebian,
  IconBrandRedhat,
  IconBrandUbuntu,
  IconBrandWindows,
  IconCloudComputing,
  IconDeviceDesktop,
  IconDownload,
  IconListDetails,
  IconSend,
  IconTerminal2,
  IconX,
} from '@tabler/icons-react';
import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from 'react';
import { receivedLogURL } from '../api/client';
import type { IngestScanSummary, IngestSourceSummary, ReceivedLogsResponse } from '../api/types';
import { useLiveRates } from '../hooks/useLiveRates';
import { formatAbsoluteTime, formatBytes, formatCount } from '../utils/format';
import {
  formatModuleProgress,
  formatScanRuntime,
  scanCurrentModule,
  scanIdentityKey,
  scanRuntime,
  scanStartedAt,
  type ScanModuleProgress,
} from '../utils/ingestScan';
import {
  LINK_STATE_LABELS,
  LINK_STATE_ORDER,
  LIVE_DENSITIES,
  clipLink,
  countLinkStates,
  drawnHosts,
  flowSpeed,
  formatRate,
  formatSpan,
  layoutLiveMap,
  liveHosts,
  ringOutline,
  scanLinkState,
  type LinkState,
  type LiveDensity,
  type LiveHost,
} from '../utils/liveMap';
import { Disclosure } from './Disclosure';
import { ScanInitDetails } from './ScanInitDetails';
import { StateDot } from './WindowFrame';
import './ReceiverLiveView.css';
import { tourAnchor } from '../tour/tours';

// The live view of a receiver: THOR Lens in the middle, the hosts that send
// scans to it around it, and on each link whether records arrive right now.
// It draws what the receiver's status says; it asks the server for nothing.

const HUB_SIZE = { width: 276, height: 184 };
// The canvas before its size is measured, and where it cannot be (tests).
const DEFAULT_CANVAS = { width: 1100, height: 620 };
const DETAILS_STORAGE_KEY = 'thorlens.liveView.detail';
const MAX_MODULE_SEGMENTS = 48;

type Detail = 'details' | 'names';

function storedDetail(): Detail {
  try {
    return window.localStorage.getItem(DETAILS_STORAGE_KEY) === 'names' ? 'names' : 'details';
  } catch {
    return 'details';
  }
}

export interface LiveReceiverFacts {
  // The receiver's state, as the Operations overview reports it.
  status: { label: string; color: string };
  // Where THOR sends scans to, while the receiver takes scans for this case.
  address?: string;
  records?: number;
  bytes?: number;
}

export interface LiveMCPFacts {
  status: { label: string; color: string };
  activeRequests?: number;
  agentRuns?: number;
}

export interface ReceiverLiveViewProps {
  caseName: string;
  scans: IngestScanSummary[];
  sources?: IngestSourceSummary[];
  // The logs the case was received as, for a host's download.
  logs?: ReceivedLogsResponse | null;
  receiver: LiveReceiverFacts;
  mcp: LiveMCPFacts;
  // When the scans were last read from the service. Rates are measured from
  // one reading to the next.
  readAt?: Date | null;
  onShowScans?: () => void;
  // Opens the sender instructions, while the receiver takes scans.
  onShowSenders?: () => void;
}

function useCanvasSize(ref: RefObject<HTMLDivElement | null>): { width: number; height: number } {
  const [size, setSize] = useState(DEFAULT_CANVAS);
  useLayoutEffect(() => {
    const element = ref.current;
    if (!element) return undefined;
    const read = () => {
      const width = Math.round(element.clientWidth);
      const height = Math.round(element.clientHeight);
      if (width <= 0 || height <= 0) return;
      setSize((previous) => (previous.width === width && previous.height === height ? previous : { width, height }));
    };
    read();
    if (typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(read);
    observer.observe(element);
    return () => observer.disconnect();
  }, [ref]);
  return size;
}

// The time, read again every few seconds: a link turns quiet by the clock,
// not by a new status.
function useNow(intervalMs: number): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), intervalMs);
    return () => window.clearInterval(timer);
  }, [intervalMs]);
  return now;
}

function HostIcon({ host, size }: { host: LiveHost; size: number }) {
  const name = host.osName?.toLowerCase() ?? '';
  if (host.thunderstorm === 'service') return <IconCloudComputing size={size} />;
  if (host.osFamily === 'windows') return <IconBrandWindows size={size} />;
  if (host.osFamily === 'macos') return <IconBrandApple size={size} />;
  if (name.includes('ubuntu')) return <IconBrandUbuntu size={size} />;
  if (name.includes('debian')) return <IconBrandDebian size={size} />;
  if (name.includes('red hat') || name.includes('rhel')) return <IconBrandRedhat size={size} />;
  if (host.osFamily === 'linux') return <IconTerminal2 size={size} />;
  return <IconDeviceDesktop size={size} />;
}

function platformLabel(host: LiveHost): string | undefined {
  if (host.thunderstorm === 'service') return 'Thunderstorm service';
  if (host.osName) return host.osName;
  if (host.osFamily === 'windows') return 'Windows';
  if (host.osFamily === 'macos') return 'macOS';
  if (host.osFamily === 'linux') return 'Linux';
  return undefined;
}

// What a host does, in a few words: its state and where its scan is.
function stateLine(host: LiveHost, nowMs: number): { state: string; detail?: string } {
  const sinceLast = host.lastReceivedMs !== undefined ? formatSpan(nowMs - host.lastReceivedMs) : undefined;
  const module = scanCurrentModule(host.scan);
  switch (host.state) {
    case 'sending':
      return { state: 'Sending', detail: module };
    case 'quiet':
      return { state: sinceLast ? `Quiet for ${sinceLast}` : 'Connected, quiet', detail: module };
    case 'error':
      return { state: 'Error', detail: sinceLast ? `no data for ${sinceLast}` : undefined };
    case 'silent':
      return { state: sinceLast ? `No data for ${sinceLast}` : 'No data' };
    case 'complete': {
      const runtime = scanRuntime(host.scan);
      return { state: 'Complete', detail: runtime ? `ran ${formatScanRuntime(runtime.milliseconds)}` : undefined };
    }
  }
}

function hostSummary(host: LiveHost, nowMs: number, rate: number): string {
  const line = stateLine(host, nowMs);
  return [
    host.hostname,
    platformLabel(host),
    [line.state, line.detail].filter(Boolean).join(', '),
    `${formatCount(host.records)} records`,
    host.bytes !== undefined ? formatBytes(host.bytes) : '',
    rate > 0 ? formatRate(rate) : '',
    host.scans.length > 1 ? `${host.scans.length} scans` : '',
  ].filter(Boolean).join(' · ');
}

function Findings({ host }: { host: LiveHost }) {
  const levels = [
    { level: 'alert', count: host.alerts, name: 'alerts' },
    { level: 'warning', count: host.warnings, name: 'warnings' },
    { level: 'notice', count: host.notices, name: 'notices' },
  ].filter(({ count }) => count > 0);
  if (levels.length === 0) return null;
  return (
    <span className="lens-live-findings">
      {levels.map(({ level, count, name }) => (
        <span key={level} data-level={level} title={`${formatCount(count)} ${name}`}>
          <i aria-hidden="true" />
          {formatCount(count)}
        </span>
      ))}
    </span>
  );
}

// How far a scan is: one segment for each module THOR said it runs, filled
// for a finished one and marked for the one that runs.
function ModuleBar({ progress }: { progress?: ScanModuleProgress }) {
  if (!progress) return <span className="lens-live-modules" />;
  return (
    <span className="lens-live-modules" aria-hidden="true">
      {progress.modules.slice(0, MAX_MODULE_SEGMENTS).map(({ name, state }) => (
        <span key={name} data-module={state} />
      ))}
    </span>
  );
}

function moduleNote(progress: ScanModuleProgress | undefined): string {
  if (!progress) {
    return 'THOR named no modules for this scan: it sent no "Scan Information" record, '
      + 'or the scan was received before THOR Lens kept its modules.';
  }
  const running = progress.running.length > 0 ? `; ${progress.running.join(', ')} ${progress.running.length === 1 ? 'runs' : 'run'} now` : '';
  const counted = progress.total !== undefined
    ? `${progress.finished} of ${progress.total} modules finished`
    : `${progress.finished} ${progress.finished === 1 ? 'module' : 'modules'} finished`;
  return `${counted}${running}. THOR runs its modules one after another; the count says how many are done, `
    + 'not how long the others take.';
}

// The total rate at each of the last readings, as a line.
function Sparkline({ values }: { values: readonly number[] }) {
  const width = 100;
  const height = 22;
  const peak = Math.max(1, ...values);
  const points = values.length < 2
    ? ''
    : values
      .map((value, index) => `${((index / (values.length - 1)) * width).toFixed(1)},${(height - 1 - (value / peak) * (height - 3)).toFixed(1)}`)
      .join(' ');
  return (
    <svg className="lens-live-spark" viewBox={`0 0 ${width} ${height}`} preserveAspectRatio="none" aria-hidden="true">
      <line x1="0" y1={height - 0.5} x2={width} y2={height - 0.5} />
      {points ? <polyline points={points} /> : null}
    </svg>
  );
}

function LegendLine({ state, flow }: { state: LinkState; flow?: boolean }) {
  return (
    <svg width="26" height="8" aria-hidden="true">
      <line className="lens-live-link" data-state={state} x1="1" y1="4" x2="25" y2="4" />
      {flow ? <line className="lens-live-flow" data-speed="medium" x1="1" y1="4" x2="25" y2="4" /> : null}
    </svg>
  );
}

const MODULE_STATE_LABELS = { finished: 'Finished', running: 'Runs now', pending: 'Not started yet' } as const;

const LEGEND: ReadonlyArray<{ state: LinkState; text: string }> = [
  { state: 'sending', text: 'Sending: a record in the last 5 minutes; dots run while records arrive' },
  { state: 'quiet', text: 'Connected, quiet' },
  { state: 'silent', text: 'No data, end not reported' },
  { state: 'error', text: 'Stopped after an error' },
  { state: 'complete', text: 'Complete' },
];

function HostInspector({
  host,
  nowMs,
  rate,
  logs,
  side,
  onClose,
  onShowScans,
}: {
  host: LiveHost;
  nowMs: number;
  rate: number;
  logs?: ReceivedLogsResponse | null;
  // The side of the canvas the panel floats on: the one its host is not on.
  side: 'left' | 'right';
  onClose: () => void;
  onShowScans?: () => void;
}) {
  const headingId = useId();
  const { scan } = host;
  const line = stateLine(host, nowMs);
  const runtime = scanRuntime(scan);
  const started = scanStartedAt(scan);
  const log = logs?.logs.find((entry) => (
    entry.scan_ref && scanIdentityKey(entry.hostname, entry.scan_id) === scanIdentityKey(scan.hostname, scan.scan_id)
  ));
  const findings = [
    host.alerts > 0 ? `${formatCount(host.alerts)} alerts` : '',
    host.warnings > 0 ? `${formatCount(host.warnings)} warnings` : '',
    host.notices > 0 ? `${formatCount(host.notices)} notices` : '',
  ].filter(Boolean).join(' · ');
  const facts: Array<[string, React.ReactNode]> = [
    ['State', (
      <span data-state={host.state} style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
        <span className="lens-live-dot" aria-hidden="true" />
        {[line.state, line.detail].filter(Boolean).join(' · ')}
      </span>
    )],
    ['System', platformLabel(host) ?? 'Not reported'],
    ['THOR', host.thorVersion ?? 'Not reported'],
    ['Sender', scan.first_peer ? (scan.several_peers ? `${scan.first_peer} and others` : scan.first_peer) : '—'],
    ['Scan ID', scan.scan_id || 'Not identified'],
    ['Started', started ? formatAbsoluteTime(started) : '—'],
    ['Last record', scan.last_received_at
      ? `${formatAbsoluteTime(scan.last_received_at)}${host.lastReceivedMs !== undefined ? ` (${formatSpan(nowMs - host.lastReceivedMs)} ago)` : ''}`
      : '—'],
    ['Runtime', runtime
      ? `${formatScanRuntime(runtime.milliseconds)}${runtime.running ? ' to the last record' : ''}`
      : '—'],
    ['Records', `${formatCount(host.records)}${rate > 0 ? ` · ${formatRate(rate)}` : ''}`],
    ['Log size', formatBytes(host.bytes)],
    ['Findings', findings || 'None so far'],
  ];
  return (
    <aside className="lens-live-inspector" data-side={side} aria-labelledby={headingId}>
      <Group justify="space-between" gap="xs" wrap="nowrap" mb={10}>
        <Group gap={7} wrap="nowrap" style={{ minWidth: 0 }}>
          <span className="lens-live-icon"><HostIcon host={host} size={16} /></span>
          <h3 id={headingId} title={host.hostname}>{host.hostname}</h3>
        </Group>
        <ActionIcon size="sm" variant="subtle" color="gray" onClick={onClose} aria-label="Close the host details">
          <IconX size={14} />
        </ActionIcon>
      </Group>
      <dl className="lens-live-facts">
        {facts.map(([label, value]) => (
          <Box key={label} style={{ display: 'contents' }}>
            <dt>{label}</dt>
            <dd>{value}</dd>
          </Box>
        ))}
      </dl>
      {scan.last_error_message ? (
        <Text size="xs" c="red.3" mt="xs" style={{ overflowWrap: 'anywhere' }}>
          Last error: {scan.last_error_message}
        </Text>
      ) : null}

      <h4>Modules{host.progress ? ` · ${formatModuleProgress(host.progress)}` : ''}</h4>
      {host.progress ? (
        <ol className="lens-live-trail" aria-label="The modules of the scan in THOR's order">
          {host.progress.modules.map(({ name, state }) => (
            <li key={name} data-module={state} title={MODULE_STATE_LABELS[state]}>{name}</li>
          ))}
        </ol>
      ) : null}
      <Text size="xs" c="dimmed" mt={host.progress ? 7 : 0}>{moduleNote(host.progress)}</Text>

      {log && logs ? (
        <>
          <h4>System and scan</h4>
          <Disclosure label="Show what the scan said at its start">
            <ScanInitDetails caseName={logs.case_name} fileName={log.file_name} />
          </Disclosure>
        </>
      ) : null}

      {host.scans.length > 1 ? (
        <>
          <h4>Other scans of this host</h4>
          <dl className="lens-live-facts">
            {host.scans.slice(1, 9).map((other) => (
              <Box key={other.scan_ref || other.scan_id} style={{ display: 'contents' }}>
                <dt style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }} title={other.scan_id}>
                  {other.scan_id || 'No scan ID'}
                </dt>
                <dd>
                  {LINK_STATE_LABELS[scanLinkState(other, nowMs)]} · {formatCount(other.records)} records
                </dd>
              </Box>
            ))}
          </dl>
          {host.scans.length > 9 ? (
            <Text size="xs" c="dimmed" mt={5}>and {formatCount(host.scans.length - 9)} more</Text>
          ) : null}
        </>
      ) : null}

      <Group gap="xs" mt="md" wrap="wrap">
        {log && logs ? (
          <Button
            component="a"
            href={receivedLogURL(logs.case_name, log.file_name)}
            download
            size="xs"
            variant="default"
            leftSection={<IconDownload size={14} />}
          >
            Download log
          </Button>
        ) : null}
        {onShowScans ? (
          <Button size="xs" variant="subtle" color="gray" leftSection={<IconListDetails size={14} />} onClick={onShowScans}>
            Received scans
          </Button>
        ) : null}
      </Group>
    </aside>
  );
}

export function ReceiverLiveView({
  caseName,
  scans,
  sources,
  logs,
  receiver,
  mcp,
  readAt,
  onShowScans,
  onShowSenders,
}: ReceiverLiveViewProps) {
  const headingId = useId();
  const canvasRef = useRef<HTMLDivElement>(null);
  const canvas = useCanvasSize(canvasRef);
  const [detail, setDetail] = useState<Detail>(storedDetail);
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const tick = useNow(5_000);
  const readAtMs = readAt?.getTime();
  // A browser clock that runs behind must not turn a record of just now into
  // one from the future.
  const nowMs = useMemo(() => {
    let now = Math.max(tick, readAtMs ?? 0);
    for (const scan of scans) {
      const last = Date.parse(scan.last_received_at ?? '');
      if (Number.isFinite(last) && last > now) now = last;
    }
    return now;
  }, [tick, readAtMs, scans]);

  const hosts = useMemo(() => liveHosts(scans, sources, nowMs), [scans, sources, nowMs]);
  const rates = useLiveRates(hosts, readAtMs);
  const states = useMemo(() => countLinkStates(hosts), [hosts]);

  const layout = useMemo(() => {
    const densities: LiveDensity[] = detail === 'details' ? ['card', 'compact', 'chip', 'dot'] : ['chip', 'dot'];
    return layoutLiveMap(hosts.length, { ...canvas, hub: HUB_SIZE }, densities);
  }, [hosts.length, canvas, detail]);
  const drawn = useMemo(() => drawnHosts(hosts, layout.points.length), [hosts, layout.points.length]);
  const hidden = hosts.length - drawn.length;
  const selected = hosts.find((host) => host.key === selectedKey) ?? null;
  // The details float over the half of the canvas their host is not in.
  const selectedIndex = selected ? drawn.indexOf(selected) : -1;
  const selectedSide = selectedIndex >= 0 && layout.points[selectedIndex].x > canvas.width / 2 ? 'left' : 'right';
  const spec = LIVE_DENSITIES[layout.density];
  const centre = { x: canvas.width / 2, y: canvas.height / 2 };

  const selectDetail = useCallback((value: string) => {
    const next: Detail = value === 'names' ? 'names' : 'details';
    setDetail(next);
    try {
      window.localStorage.setItem(DETAILS_STORAGE_KEY, next);
    } catch {
      // The choice then lasts as long as the page.
    }
  }, []);

  useEffect(() => {
    if (!selected) return undefined;
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setSelectedKey(null);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [selected]);

  const stateCounts = LINK_STATE_ORDER
    .filter((state) => states[state] > 0)
    .map((state) => ({ state, text: `${formatCount(states[state])} ${LINK_STATE_LABELS[state].toLowerCase()}` }));
  const densityNote = hosts.length === 0
    ? ''
    : layout.density === 'dot'
      ? 'Each dot is a host. Point at one for its name, select it for its details.'
      : detail === 'details' && layout.density !== 'card'
        ? `${formatCount(hosts.length)} hosts do not fit as full cards in this window, so each shows ${layout.density === 'compact' ? 'its state' : 'its name'}. Select a host for its details.`
        : '';

  return (
    <Box component="section" className="lens-live-view" aria-labelledby={headingId}>
      <Group justify="space-between" align="flex-start" gap="md" wrap="wrap" mb="sm">
        <Box style={{ minWidth: 0 }}>
          <Text id={headingId} fw={600}>Live view</Text>
          <Text size="xs" c="dimmed">
            The hosts that send THOR scans to this service, and whether records arrive from each right now.
          </Text>
        </Box>
        <SegmentedControl
          size="xs"
          value={detail}
          onChange={selectDetail}
          aria-label="What each host shows"
          {...tourAnchor('live-detail')}
          data={[
            { value: 'details', label: 'Details' },
            { value: 'names', label: 'Names only' },
          ]}
        />
      </Group>

      <div className="lens-live" {...tourAnchor('live-map')}>
        <div
          ref={canvasRef}
          className="lens-live-canvas"
          role="group"
          aria-label={`${formatCount(hosts.length)} ${hosts.length === 1 ? 'host' : 'hosts'} around the THOR Lens service`}
        >
          <svg
            className="lens-live-links"
            width={canvas.width}
            height={canvas.height}
            viewBox={`0 0 ${canvas.width} ${canvas.height}`}
            aria-hidden="true"
            focusable="false"
          >
            {layout.rings.map((ring) => (
              <polygon
                key={`${ring.rx}:${ring.ry}`}
                className="lens-live-orbit"
                points={ringOutline(ring, centre, 96)
                  .slice(1)
                  .map((point) => `${point.x.toFixed(1)},${point.y.toFixed(1)}`)
                  .join(' ')}
              />
            ))}
            {drawn.map((host, index) => {
              const link = clipLink(layout.points[index], spec, centre, HUB_SIZE);
              if (!link) return null;
              // Dots run only while records arrive, and only on a link that sends.
              const speed = host.state === 'sending' ? flowSpeed(rates.byHost.get(host.key) ?? 0) : 'none';
              return (
                <g key={host.key}>
                  <line
                    className="lens-live-link"
                    data-state={host.state}
                    data-selected={host.key === selectedKey ? '' : undefined}
                    {...link}
                  />
                  {speed !== 'none' ? <line className="lens-live-flow" data-speed={speed} {...link} /> : null}
                </g>
              );
            })}
          </svg>

          <div
            className="lens-live-hub"
            style={{
              left: centre.x - HUB_SIZE.width / 2,
              top: centre.y - HUB_SIZE.height / 2,
              width: HUB_SIZE.width,
              height: HUB_SIZE.height,
            }}
          >
            <div className="lens-live-hub-head">
              <span className="lens-live-hub-name">THOR Lens</span>
              <span className="lens-state"><StateDot color={receiver.status.color} />{receiver.status.label}</span>
            </div>
            <div className="lens-live-hub-case" title={caseName}>{caseName}</div>
            <div className="lens-live-hub-figures">
              <strong>{formatCount(receiver.records)}</strong>
              <span>records · {formatBytes(receiver.bytes)}</span>
            </div>
            <div className="lens-live-hub-rate">
              <Sparkline values={rates.history} />
              <span title="Records a second over the last 20 seconds, measured while this view is open">
                {formatRate(rates.total)}
              </span>
            </div>
            <div className="lens-live-hub-states">
              {stateCounts.length > 0
                ? stateCounts.map(({ state, text }) => (
                  <span key={state} data-state={state}><span className="lens-live-dot" aria-hidden="true" />{text}</span>
                ))
                : <span>No host yet</span>}
            </div>
            <div className="lens-live-hub-address" title={receiver.address ? `THOR sends scans to ${receiver.address}` : undefined}>
              {receiver.address ?? 'Takes no scans for this case'}
            </div>
            <div className="lens-live-hub-states">
              <span className="lens-state">
                <StateDot color={mcp.status.color} />
                MCP {mcp.status.label.toLowerCase()}
                {(mcp.activeRequests ?? 0) > 0 ? ` · ${formatCount(mcp.activeRequests)} active` : ''}
              </span>
              {(mcp.agentRuns ?? 0) > 0 ? (
                <span>{formatCount(mcp.agentRuns)} AI {mcp.agentRuns === 1 ? 'worker' : 'workers'}</span>
              ) : null}
            </div>
          </div>

          {drawn.map((host, index) => {
            const point = layout.points[index];
            const rate = rates.byHost.get(host.key) ?? 0;
            const line = stateLine(host, nowMs);
            const summary = hostSummary(host, nowMs, rate);
            const isSelected = host.key === selectedKey;
            return (
              <button
                key={host.key}
                type="button"
                className="lens-live-node"
                data-density={layout.density}
                data-state={host.state}
                data-selected={isSelected ? '' : undefined}
                aria-pressed={isSelected}
                aria-label={summary}
                title={layout.density === 'card' ? undefined : summary}
                style={{
                  left: point.x - spec.width / 2,
                  top: point.y - spec.height / 2,
                  width: spec.width,
                  height: spec.height,
                }}
                onClick={() => setSelectedKey(isSelected ? null : host.key)}
              >
                {layout.density === 'dot' ? null : (
                  <span className="lens-live-node-head">
                    <span className="lens-live-icon" title={platformLabel(host)}>
                      <HostIcon host={host} size={layout.density === 'chip' ? 14 : 15} />
                    </span>
                    <span className="lens-live-host">{host.hostname}</span>
                    {host.scans.length > 1 ? (
                      <span className="lens-live-more" title={`${host.scans.length} scans of this host`}>
                        +{host.scans.length - 1}
                      </span>
                    ) : null}
                    <span className="lens-live-dot" aria-hidden="true" />
                  </span>
                )}
                {layout.density === 'compact' ? (
                  <span className="lens-live-foot">
                    <span className="lens-live-line" style={{ flex: 1 }}>
                      <strong>{line.state}</strong>{line.detail ? ` · ${line.detail}` : ''}
                    </span>
                    <span className="lens-live-count">{formatCount(host.records)}</span>
                  </span>
                ) : null}
                {layout.density === 'card' ? (
                  <>
                    <span className="lens-live-line">
                      <strong>{line.state}</strong>{line.detail ? ` · ${line.detail}` : ''}
                    </span>
                    <span className="lens-live-line">
                      {formatCount(host.records)} records
                      {host.bytes !== undefined ? ` · ${formatBytes(host.bytes)}` : ''}
                      {rate > 0 ? ` · ${formatRate(rate)}` : ''}
                    </span>
                    <span
                      className="lens-live-foot"
                      title={moduleNote(host.progress)}
                    >
                      <ModuleBar progress={host.progress} />
                      {host.progress ? (
                        <span className="lens-live-count">{formatModuleProgress(host.progress).replace(' of ', '/')}</span>
                      ) : null}
                      <Findings host={host} />
                    </span>
                  </>
                ) : null}
              </button>
            );
          })}

          {selected ? (
            <HostInspector
              host={selected}
              nowMs={nowMs}
              rate={rates.byHost.get(selected.key) ?? 0}
              logs={logs}
              side={selectedSide}
              onClose={() => setSelectedKey(null)}
              onShowScans={onShowScans}
            />
          ) : null}

          {hosts.length === 0 ? (
            <div className="lens-live-empty" style={{ top: centre.y + HUB_SIZE.height / 2 + 22 }}>
              <div>No host has sent a scan yet. A host appears here with its first record.</div>
              {onShowSenders ? (
                <Button
                  size="xs"
                  variant="light"
                  mt="sm"
                  leftSection={<IconSend size={14} />}
                  onClick={onShowSenders}
                >
                  THOR sender command
                </Button>
              ) : null}
            </div>
          ) : null}
        </div>

      </div>

      <div className="lens-live-legend" aria-label="What the links mean" {...tourAnchor('live-legend')}>
        {LEGEND.map(({ state, text }) => (
          <span key={state} data-state={state}>
            <LegendLine state={state} flow={state === 'sending'} />
            <span className="lens-live-dot" aria-hidden="true" />
            {text}
          </span>
        ))}
      </div>
      {hidden > 0 ? (
        <Text size="xs" c="orange.3" mt={6} role="status">
          {formatCount(hidden)} more {hidden === 1 ? 'host is' : 'hosts are'} not drawn: this window has room
          for {formatCount(drawn.length)}. The hosts that send are drawn first; Received scans lists all.
        </Text>
      ) : null}
      {densityNote ? <Text size="xs" c="dimmed" mt={6}>{densityNote}</Text> : null}
    </Box>
  );
}
