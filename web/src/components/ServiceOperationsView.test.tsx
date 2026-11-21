// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type {
  CaseMeta,
  IngestScanSummary,
  MCPInfo,
  NetworkIngestResponse,
  NetworkIngestSnapshot,
  OperationsResponse,
} from '../api/types';
import { getHostnameColor, theme } from '../theme';
import { formatAbsoluteTime } from '../utils/format';
import type { OperatingMode } from '../utils/operatingMode';
import { OperatingModeContext } from '../utils/operatingModeContext';
import { ServiceOperationsView } from './ServiceOperationsView';

// Each scan row paints the color swatch of its host once per render, so the
// calls count the rows that rendered.
vi.mock('../theme', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../theme')>();
  return { ...actual, getHostnameColor: vi.fn(actual.getHostnameColor) };
});

// The view polls a fake server: every fetch goes to a route the test defines.
// Timers are faked, so a poll runs only when a test advances the clock.

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  });
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  Element.prototype.scrollTo = () => {};
  Element.prototype.scrollIntoView = () => {};
});

// A handler answers with a body or a Response; one that throws is a network
// error.
type Handler = () => unknown;

let routes = new Map<string, Handler>();
let requests: string[] = [];
let unrouted: string[] = [];

function route(key: string, handler: Handler) {
  routes.set(key, handler);
}

function requestsTo(key: string): number {
  return requests.filter((request) => request === key).length;
}

function json(body: unknown, status = 200, statusText = 'OK'): Response {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

function abortError(): DOMException {
  return new DOMException('The operation was aborted.', 'AbortError');
}

// Like the browser's fetch, an aborted request rejects at once.
async function fakeFetch(input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> {
  const url = new URL(String(input), window.location.href);
  const key = `${(init.method ?? 'GET').toUpperCase()} ${url.pathname}`;
  requests.push(key);
  const { signal } = init;
  if (signal?.aborted) throw abortError();
  const handler = routes.get(key);
  if (!handler) {
    unrouted.push(key);
    return json({ error: `no test route for ${key}` }, 404, 'Not Found');
  }
  const body = handler();
  const reply = Promise.resolve(body instanceof Response ? body : json(body));
  if (!signal) return reply;
  return new Promise((resolve, reject) => {
    signal.addEventListener('abort', () => reject(abortError()), { once: true });
    reply.then(resolve, reject);
  });
}

const meta: CaseMeta = {
  case_name: 'case-a',
  source_file: 'case-a.jsonl',
  import_time: '2026-06-01T00:00:00Z',
  tool_version: 'test',
  input_lines: 10,
  parse_errors: 0,
  timeline_rows: 10,
  min_ts: '2026-05-01T00:00:00Z',
  max_ts: '2026-05-31T00:00:00Z',
  object_type_counts: {},
};

const operations: OperationsResponse = {
  case_name: 'case-a',
  case_storage_bytes: 2048,
  input_bytes: 1024,
  measured_at: '2026-06-01T00:00:00Z',
};

const receiver: NetworkIngestResponse = { enabled: false };

function serverError(): Response {
  return json({ error: 'service unavailable' }, 503, 'Service Unavailable');
}

function renderView(mcpInfo?: MCPInfo, mode: OperatingMode = 'workstation') {
  render(
    <MantineProvider theme={theme} env="test">
      <OperatingModeContext.Provider value={mode}>
        <ServiceOperationsView meta={meta} mcpInfo={mcpInfo} />
      </OperatingModeContext.Provider>
    </MantineProvider>,
  );
}

const NOW = Date.parse('2026-08-24T12:00:00.000Z');

// Opens a section of the view by the name of its tab.
async function openSection(name: RegExp) {
  fireEvent.click(screen.getByRole('tab', { name }));
  await settle();
}

function ago(seconds: number): string {
  return new Date(NOW - seconds * 1_000).toISOString();
}

// GET /api/ingest of an open receive session that writes to the active case.
function receiving(
  scans: IngestScanSummary[],
  session: Partial<NetworkIngestSnapshot> = {},
): NetworkIngestResponse {
  return {
    enabled: true,
    accepting: true,
    case_name: 'case-a',
    session: { case_name: 'case-a', lifecycle: 'open', active_connections: 0, scans, ...session },
  };
}

// The same receive session writing to another case than the open one.
function feeding(caseName: string, response: NetworkIngestResponse): NetworkIngestResponse {
  return { ...response, case_name: caseName, session: { ...response.session, case_name: caseName } };
}

// The metadata of a case a receive session filled and sealed earlier: the
// receiver feeds no case or another one, so the scans come from the case.
function receivedCase(scans: IngestScanSummary[], ingestion: CaseMeta['ingestion'] = {}): CaseMeta {
  return {
    ...meta,
    ingestion: { network_received: true, identified_scans: scans.length, scans, ...ingestion },
  };
}

function renderCase(caseMeta: CaseMeta) {
  return render(
    <MantineProvider theme={theme} env="test">
      <ServiceOperationsView meta={caseMeta} />
    </MantineProvider>,
  );
}

// The value and detail lines below a figure's label.
function figure(label: string, container: HTMLElement = document.body): string[] {
  return [...within(container).getByText(label).parentElement!.children]
    .slice(1)
    .map((line) => line.textContent ?? '');
}

// A badge's text and the color it is drawn in.
function badge(element: Element): [string, string | undefined] {
  const root = element.closest('.mantine-Badge-root') ?? element;
  const color = /--badge-color:\s*var\(--mantine-color-([a-zA-Z]+)/.exec(root.getAttribute('style') ?? '');
  return [root.textContent ?? '', color?.[1]];
}

function cells(table: HTMLElement): string[][] {
  return within(table).getAllByRole('row').slice(1)
    .map((row) => [...row.querySelectorAll('td')].map((cell) => cell.textContent ?? ''));
}

function renderedHosts(): string[] {
  return vi.mocked(getHostnameColor).mock.calls.map(([hostname]) => hostname).sort();
}

// Lets pending fetches, their JSON bodies and the state updates they cause
// finish.
async function settle() {
  for (let round = 0; round < 3; round += 1) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0);
    });
  }
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
  await settle();
}

let pageHidden = false;

function setPageHidden(hidden: boolean) {
  pageHidden = hidden;
  act(() => {
    document.dispatchEvent(new Event('visibilitychange'));
  });
}

beforeEach(() => {
  routes = new Map();
  requests = [];
  unrouted = [];
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] });
  vi.stubGlobal('fetch', fakeFetch);
  pageHidden = false;
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => pageHidden });
  Object.defineProperty(document, 'visibilityState', {
    configurable: true,
    get: () => (pageHidden ? 'hidden' : 'visible'),
  });
  route('GET /api/operations', () => operations);
  route('GET /api/ingest', () => receiver);
  // A case without a receive session has no received logs to download.
  route('GET /api/cases/case-a/received-logs', () => json({ error: 'no receive session' }, 404, 'Not Found'));
  vi.mocked(getHostnameColor).mockClear();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  expect(unrouted).toEqual([]);
});

describe('ServiceOperationsView case figures', () => {
  it('shows the timed rows the case reports as timeline points', async () => {
    render(
      <MantineProvider theme={theme} env="test">
        <ServiceOperationsView meta={{ ...meta, timeline_timed_rows: 7, untimed_rows: 2 }} />
      </MantineProvider>,
    );
    await settle();
    expect(screen.getByText('Timeline points').nextElementSibling?.textContent).toBe('7');
  });
});

describe('ServiceOperationsView poll', () => {
  it('polls once per interval after the page is hidden and shown while a request waits', async () => {
    renderView();
    await settle();
    expect(requestsTo('GET /api/operations')).toBe(1);

    // The next poll meets a network error, which the client retries after
    // 150 ms. The page is hidden and shown again before the retry.
    let networkErrors = 1;
    route('GET /api/operations', () => {
      if (networkErrors > 0) {
        networkErrors -= 1;
        throw new TypeError('Failed to fetch');
      }
      return operations;
    });
    await advance(5000);
    expect(requestsTo('GET /api/operations')).toBe(2);
    setPageHidden(true);
    await settle();
    setPageHidden(false);
    await settle();
    await advance(150);

    const polls = requestsTo('GET /api/operations');
    await advance(5000);
    expect(requestsTo('GET /api/operations') - polls).toBe(1);
    await advance(5000);
    expect(requestsTo('GET /api/operations') - polls).toBe(2);
  });

  it('backs off while no dashboard request is answered', async () => {
    route('GET /api/operations', () => serverError());
    route('GET /api/ingest', () => serverError());
    renderView();
    await settle();
    expect(requestsTo('GET /api/operations')).toBe(1);

    // After the first failure the poll waits 5 s, then 10, 20 and at most
    // 30 s.
    await advance(5000);
    expect(requestsTo('GET /api/operations')).toBe(2);
    await advance(9999);
    expect(requestsTo('GET /api/operations')).toBe(2);
    await advance(1);
    expect(requestsTo('GET /api/operations')).toBe(3);
    await advance(20_000);
    expect(requestsTo('GET /api/operations')).toBe(4);
    await advance(29_999);
    expect(requestsTo('GET /api/operations')).toBe(4);
    await advance(1);
    expect(requestsTo('GET /api/operations')).toBe(5);

    // An answer ends the back-off.
    route('GET /api/operations', () => operations);
    route('GET /api/ingest', () => receiver);
    await advance(30_000);
    expect(requestsTo('GET /api/operations')).toBe(6);
    await advance(5000);
    expect(requestsTo('GET /api/operations')).toBe(7);
  });
});

describe('ServiceOperationsView receiver status', () => {
  it('labels a receive failure Receiving stopped instead of Not accepting', async () => {
    route('GET /api/ingest', () => ({
      enabled: true,
      accepting: false,
      case_name: 'live',
      session: { case_name: 'live', lifecycle: 'receive_failed', active_connections: 0 },
    } satisfies NetworkIngestResponse));
    const view = render(
      <MantineProvider theme={theme} env="test">
        <ServiceOperationsView meta={meta} />
      </MantineProvider>,
    );
    await settle();

    const section = view.getByRole('region', { name: 'Network receiver' });
    expect(section.textContent).toContain('Receiving stopped');
    expect(section.textContent).not.toContain('Not accepting');
  });
});

// The receiver's own controls, as on the start page's Network receiver tab:
// its status, the received scans with deletion, the seal and the sender
// instructions.
describe('ServiceOperationsView receiver controls', () => {
  const scans: IngestScanSummary[] = [
    { scan_ref: 'scan-a', hostname: 'HOST-A', scan_id: 'scan-a', records: 4, finish_observed: true },
    { scan_ref: 'scan-b', hostname: 'HOST-B', scan_id: 'scan-b', records: 6 },
  ];

  function receiverFeeding(caseName: string): NetworkIngestResponse {
    return {
      ...receiving(scans, {
        case_name: caseName,
        records: 10,
        materialized_records: 10,
        identified_scans: 2,
        reported_complete_scans: 1,
      }),
      case_name: caseName,
      transport: 'tcp',
      listen_address: '127.0.0.1:9514',
      display_address: 'tcp://127.0.0.1:9514',
    };
  }

  it('shows them when the open case is the receiver destination', async () => {
    route('GET /api/ingest', () => receiverFeeding('case-a'));
    renderView();
    await settle();

    // The overview names the receiver and leads to its two sections.
    const summary = screen.getByRole('region', { name: 'Network receiver' });
    expect({
      description: within(summary).getByText('Scans sent to this service are added to this case.').tagName,
      tabs: screen.getAllByRole('tab').map((tab) => tab.textContent),
      // The controls are not on the overview.
      seal: screen.queryByRole('button', { name: /seal/i }),
      sender: screen.queryByText(/ --remote-log /),
    }).toEqual({
      description: 'P',
      tabs: ['Overview', 'Live view', 'Received scans2', 'Send scans', 'Connect AIStatus unknown'],
      seal: null,
      sender: null,
    });

    fireEvent.click(within(summary).getByRole('button', { name: 'THOR sender command' }));
    await settle();
    expect(screen.getByText(/ --remote-log /).textContent)
      .toBe('sudo ./thor-linux-64 --remote-log 127.0.0.1:9514:JSON:TCP');
    expect(screen.queryByRole('button', { name: /seal/i })).toBeNull();

    await openSection(/^Received scans/);
    const received = screen.getByRole('region', { name: 'Received scans' });
    expect({
      seal: screen.getByRole<HTMLButtonElement>('button', { name: 'Stop receiving and seal case case-a' }).disabled,
      deletes: within(received).getAllByRole('button', { name: /^Delete scan / })
        .map((element) => element.getAttribute('aria-label')),
      // The sender instructions have their own section.
      sender: screen.queryByText(/ --remote-log /),
      readOnly: screen.queryByRole('region', { name: 'Scans in this case' }),
    }).toEqual({
      seal: false,
      deletes: ['Delete scan scan-a from HOST-A', 'Delete scan scan-b from HOST-B'],
      sender: null,
      readOnly: null,
    });

    // The seal asks first.
    fireEvent.click(screen.getByRole('button', { name: 'Stop receiving and seal case case-a' }));
    await settle();
    expect(screen.getByRole('dialog', { name: 'Review scan attempts before sealing' })).toBeTruthy();
    expect(requestsTo('POST /api/ingest/finalize')).toBe(0);
  });

  it('shows only the receiver status when the receiver feeds another case', async () => {
    route('GET /api/ingest', () => receiverFeeding('live'));
    renderView();
    await settle();

    const section = screen.getByRole('region', { name: 'Network receiver' });
    expect({
      description: within(section).getByText(/^Service receiver destination/).textContent,
      where: within(section).getByText(/^The receiver's controls/).textContent,
      seal: screen.queryByRole('button', { name: /seal/i }),
      received: screen.queryByRole('region', { name: 'Received scans' }),
      sender: screen.queryByText(/ --remote-log /),
      // No section for scans this case does not hold, nor for its senders.
      tabs: screen.getAllByRole('tab').map((tab) => tab.textContent),
    }).toEqual({
      description: 'Service receiver destination · live (not this case)',
      where: "The receiver's controls (seal, scan deletion, sender instructions) are in Operations "
        + "while live is open, and on the start page's Network receiver tab while no case is open.",
      seal: null,
      received: null,
      sender: null,
      tabs: ['Overview', 'Connect AIStatus unknown'],
    });
  });
});

describe('ServiceOperationsView scans table', () => {
  const scans: IngestScanSummary[] = [
    {
      scan_ref: 'scan-b',
      hostname: 'HOST-B',
      scan_id: 'scan-b',
      records: 1200,
      startup_observed_at: ago(5 * 3600),
      startup_time_basis: 'thor_startup_record_meta_time',
      finish_observed: true,
      finish_end_time: ago(3 * 3600 + 60),
      coverage: 'count_consistent',
      last_received_at: ago(3 * 3600),
    },
    {
      scan_ref: 'scan-c',
      hostname: 'HOST-C',
      scan_id: 'scan-c',
      records: 5,
      last_error_message: 'disk full',
      last_received_at: ago(90),
    },
    {
      scan_ref: 'scan-a',
      hostname: ' host-a ',
      scan_id: 'scan-a',
      records: 30,
      connected: true,
      last_received_at: ago(2 * 3600),
    },
    { scan_ref: 'scan-x', finish_observed: true, conflicting_finish: true, coverage: 'count_consistent' },
  ];

  it('lists connected scans first, then the most recently received', async () => {
    vi.setSystemTime(NOW);
    renderCase(receivedCase(scans, {
      sources: [{ hostname: 'HOST-B', scan_id: 'scan-b', records: 1200, bytes: 5 * 1024 * 1024 }],
    }));
    await settle();
    await openSection(/^Received scans/);

    const section = screen.getByRole('region', { name: 'Scans in this case' });
    const table = within(section).getByRole('table');
    const rows = within(table).getAllByRole('row').slice(1);
    expect({
      description: within(section).getByText('Receiver progress by source host and THOR scan.').tagName,
      count: badge(within(section).getByText('4 scans')),
      scrollLabel: section.querySelectorAll('[aria-label="Received scans in this case"]').length,
      // The column headers stay in view while the rows scroll, as in the Receiver.
      sticky: table.querySelector('thead')?.hasAttribute('data-sticky'),
      headers: within(table).getAllByRole('columnheader').map((header) => header.textContent),
      cells: cells(table),
      badges: rows.map((row) => [...row.querySelectorAll('.mantine-Badge-root')].map(badge)),
      healthNames: rows.map((row) => row.querySelectorAll('.mantine-Badge-root')[1].getAttribute('aria-label')),
      // The time in the Last received column.
      times: rows.map((row) => row.querySelectorAll('td')[4].querySelector('time')?.getAttribute('datetime') ?? null),
    }).toEqual({
      description: 'P',
      count: ['4 scans', 'gray'],
      scrollLabel: 1,
      sticky: true,
      headers: [
        'Details', 'Host', 'Scan ID', 'Scan started', 'Last received', 'Runtime', 'Module', 'Records', 'Size',
        'Completion / health', 'Log',
      ],
      cells: [
        // How long ago the last record arrived, above its time of day.
        ['', 'host-a', 'scan-a', '—', '2h ago10:00:00 UTC', '—', '—', '30', '—', 'ReceivingNot reported', ''],
        ['', 'HOST-C', 'scan-c', '—', '1m ago11:58:30 UTC', '—', '—', '5', '—', 'Completion not observedError', ''],
        // THOR's startup and completion records give the start and the runtime.
        [
          '', 'HOST-B', 'scan-b', '2026-08-2407:00:00 UTCTHOR startup record', '3h ago09:00:00 UTC', '1h 59m', '—',
          '1,200', '5.0 MiB', 'CompleteHealthy', '',
        ],
        ['', 'Unknown host', 'Not identified', '—', '—', '—', '—', '—', '—', 'CompleteNeeds review', ''],
      ],
      badges: [
        [['Receiving', 'blue'], ['Not reported', 'gray']],
        [['Completion not observed', 'gray'], ['Error', 'red']],
        [['Complete', 'green'], ['Healthy', 'green']],
        [['Complete', 'green'], ['Needs review', 'orange']],
      ],
      healthNames: ['Not reported', 'Error: disk full', 'Healthy', 'Needs review'],
      times: [ago(2 * 3600), ago(90), ago(3 * 3600), null],
    });
  });

  it('draws the hosts of the case around the service in the live view', async () => {
    vi.setSystemTime(NOW);
    renderCase(receivedCase(scans));
    await settle();
    await openSection(/^Live view/);

    const canvas = screen.getByRole('group', { name: '4 hosts around the THOR Lens service' });
    expect([...canvas.querySelectorAll('.lens-live-node')].map((node) => [
      node.querySelector('.lens-live-host')?.textContent,
      node.getAttribute('data-state'),
    ]).sort()).toEqual([
      // A record 90 seconds ago; a connection that is open and quiet; two finished scans.
      ['HOST-B', 'complete'],
      ['HOST-C', 'sending'],
      ['Unknown host', 'complete'],
      ['host-a', 'quiet'],
    ]);
    // No receiver writes to this case any more.
    expect(canvas.querySelector('.lens-live-hub-address')?.textContent).toBe('Takes no scans for this case');
  });

  it('shows how far a scan is and, below its row, what it said about its system', async () => {
    vi.setSystemTime(NOW);
    route('GET /api/cases/case-a/received-logs', () => ({
      case_name: 'case-a',
      location: '.incoming/case-a/sources',
      records: 30,
      bytes: 1024,
      logs: [{ file_name: 'host-a_scan-a.jsonl', hostname: ' host-a ', scan_id: 'scan-a', scan_ref: 'scan-a', records: 30, bytes: 1024 }],
    }));
    route('GET /api/cases/case-a/received-logs/files/host-a_scan-a.jsonl/init', () => ({
      file_name: 'host-a_scan-a.jsonl',
      system: { hostname: 'host-a', memory: 8 * 1024 ** 3 },
      scan: { user: 'jdoe', elevated: false },
      messages: [],
    }));
    const running: IngestScanSummary[] = [
      {
        ...scans[2],
        last_module: 'WER',
        active_modules: ['Autoruns', 'ProcessCheck', 'Filescan'],
        finished_modules: ['Autoruns'],
        running_modules: ['ProcessCheck'],
      },
      scans[1],
    ];
    renderCase(receivedCase(running));
    await settle();
    await openSection(/^Received scans/);

    const section = screen.getByRole('region', { name: 'Scans in this case' });
    const table = within(section).getByRole('table');
    // The module that runs and how many are done; a scan that named none has neither.
    expect(cells(table).map((row) => row[6])).toEqual(['ProcessCheck1 of 3 modules', '—']);

    const details = within(table).getAllByRole('button', { name: /^System and scan details of scan/ }) as HTMLButtonElement[];
    expect(details.map((button) => [button.getAttribute('aria-label'), button.disabled, button.getAttribute('aria-expanded')])).toEqual([
      ['System and scan details of scan scan-a from host-a', false, 'false'],
      // The receiver has stored no log of this scan yet.
      ['System and scan details of scan scan-c from HOST-C', true, 'false'],
    ]);

    fireEvent.click(details[0]);
    await settle();
    const opened = within(table).getByRole('region', { name: 'System and scan details of scan scan-a from host-a' });
    expect({
      expanded: details[0].getAttribute('aria-expanded'),
      requests: requestsTo('GET /api/cases/case-a/received-logs/files/host-a_scan-a.jsonl/init'),
      memory: within(opened).getByText('8.0 GiB').tagName,
      elevated: within(opened).getByText('No').getAttribute('data-value'),
      // The details are a row of their own, below the scan's.
      rows: within(table).getAllByRole('row').length,
    }).toEqual({ expanded: 'true', requests: 1, memory: 'DD', elevated: 'No', rows: 4 });

    fireEvent.click(details[0]);
    await settle();
    expect(within(table).queryByRole('region')).toBeNull();
  });

  it('offers the log of each scan and of all scans for download', async () => {
    vi.setSystemTime(NOW);
    route('GET /api/cases/case-a/received-logs', () => ({
      case_name: 'case-a',
      location: '.incoming/case-a/sources',
      records: 1205,
      bytes: 6 * 1024 * 1024,
      logs: [
        { file_name: 'HOST-B_scan-b.jsonl', hostname: 'HOST-B', scan_id: 'scan-b', scan_ref: 'scan-b', records: 1200, bytes: 5 * 1024 * 1024 },
        { file_name: 'HOST-C_scan-c.jsonl', hostname: 'HOST-C', scan_id: 'scan-c', scan_ref: 'scan-c', records: 5, bytes: 1024 * 1024 },
      ],
    }));
    renderCase(receivedCase(scans.slice(0, 2)));
    await settle();

    // The overview lists the scans with their logs, and so does the section.
    for (const name of ['Scans by host', 'Scans in this case']) {
      if (name === 'Scans in this case') await openSection(/^Received scans/);
      const section = screen.getByRole('region', { name });
      expect({
        all: within(section).getByRole('link', { name: 'Download all logs' }).getAttribute('href'),
        scans: within(section).getAllByRole('link', { name: /^Download the THOR log of scan/ })
          .map((link) => [link.getAttribute('aria-label'), link.getAttribute('href'), link.hasAttribute('download')]),
        // Without a source in the case metadata, the size is that of the log.
        sizes: cells(within(section).getByRole('table')).map((row) => row.find((cell) => cell.endsWith('MiB'))),
        location: within(section).getByText('.incoming/case-a/sources').tagName,
        command: within(section).getByText(/thorlens export-logs --case case-a --out <folder>/).tagName,
      }).toEqual({
        all: '/api/cases/case-a/received-logs/archive',
        scans: [
          ['Download the THOR log of scan scan-c from HOST-C', '/api/cases/case-a/received-logs/files/HOST-C_scan-c.jsonl', true],
          ['Download the THOR log of scan scan-b from HOST-B', '/api/cases/case-a/received-logs/files/HOST-B_scan-b.jsonl', true],
        ],
        sizes: ['1.0 MiB', '5.0 MiB'],
        location: 'CODE',
        command: 'CODE',
      });
    }
  });

  it('says when no scan is identified yet', async () => {
    renderCase(receivedCase([]));
    await settle();
    await openSection(/^Received scans/);

    const section = screen.getByRole('region', { name: 'Scans in this case' });
    expect({
      table: within(section).queryByRole('table'),
      count: within(section).getByText('0 scans').tagName,
      title: within(section).getByText('No identified scan yet').tagName,
      // The Receiver's words for when a row appears.
      caption: within(section).getByText('Scan rows appear as soon as THOR Lens can identify a hostname and scan ID.').tagName,
    }).toEqual({ table: null, count: 'SPAN', title: 'P', caption: 'P' });
  });

  it('renders only the rows whose scan or relative time changed', async () => {
    vi.setSystemTime(NOW);
    const steady: IngestScanSummary[] = [
      { scan_ref: 'scan-a', hostname: 'HOST-A', scan_id: 'scan-a', records: 10, last_received_at: ago(2 * 3600) },
      { scan_ref: 'scan-b', hostname: 'HOST-B', scan_id: 'scan-b', records: 20, last_received_at: ago(3 * 3600) },
      { scan_ref: 'scan-c', hostname: 'HOST-C', scan_id: 'scan-c', records: 30, last_received_at: ago(50) },
    ];
    const view = renderCase(receivedCase(steady));
    await settle();
    // The overview lists the scans too; count the rows of the section.
    vi.mocked(getHostnameColor).mockClear();
    await openSection(/^Received scans/);
    expect(renderedHosts()).toEqual(['HOST-A', 'HOST-B', 'HOST-C']);

    // Five seconds later only the time of HOST-C reads differently.
    vi.mocked(getHostnameColor).mockClear();
    await advance(5_000);
    expect(renderedHosts()).toEqual(['HOST-C']);
    expect(cells(screen.getByRole('table'))[0]).toEqual([
      '', 'HOST-C', 'scan-c', '—', '55s ago11:59:10 UTC', '—', '—', '30', '—', 'Completion not observedNot reported', '',
    ]);

    // The record count of HOST-B changes, and HOST-C now reads "1m ago".
    vi.mocked(getHostnameColor).mockClear();
    const changed = steady.map((scan) => (scan.scan_ref === 'scan-b' ? { ...scan, records: 21 } : scan));
    vi.setSystemTime(NOW + 10_000);
    view.rerender(
      <MantineProvider theme={theme} env="test">
        <ServiceOperationsView meta={receivedCase(changed)} />
      </MantineProvider>,
    );
    await settle();
    expect(renderedHosts()).toEqual(['HOST-B', 'HOST-C']);

    // Nothing that is shown changes.
    vi.mocked(getHostnameColor).mockClear();
    await advance(5_000);
    expect(renderedHosts()).toEqual([]);
  });
});

describe('ServiceOperationsView figures', () => {
  it('shows the case, volume and receiver figures', async () => {
    vi.setSystemTime(NOW);
    route('GET /api/operations', () => ({
      ...operations,
      case_storage_bytes: 3 * 1024 * 1024,
      input_bytes: 1024 * 1024,
      observed_host_count: 2,
      storage_volume: { total_bytes: 100 * 1024 ** 3, free_bytes: 30 * 1024 ** 3, available_bytes: 25 * 1024 ** 3 },
    } satisfies OperationsResponse));
    // The receiver feeds another case; this one was received earlier.
    route('GET /api/ingest', () => feeding('live', receiving(
      [{ scan_ref: 'scan-l', hostname: 'HOST-L', scan_id: 'scan-l', records: 1234 }],
      {
        identified_scans: 1,
        active_connections: 1,
        records: 1234,
        bytes: 1536,
        transport_errors: 1,
        rejected: 2,
        last_received_at: ago(120),
      },
    )));
    renderCase({
      ...receivedCase([{ scan_ref: 'scan-a', hostname: 'HOST-A', scan_id: 'scan-a', records: 4 }]),
      source_records: 12_000,
      timeline_timed_rows: 7,
    });
    await settle();

    const summary = screen.getByLabelText('Case summary');
    const volume = screen.getByRole('region', { name: 'Storage volume' });
    const receiverSection = screen.getByRole('region', { name: 'Network receiver' });
    expect({
      storage: figure('Case storage', summary),
      storageTitles: [...within(summary).getByText('Case storage').parentElement!.children]
        .map((line) => line.getAttribute('title')),
      sourceRecords: figure('Source records', summary),
      timelinePoints: figure('Timeline points', summary),
      hosts: figure('Hosts / scans', summary),
      available: figure('Available to THOR Lens', volume),
      size: figure('Volume size', volume),
      free: figure('Filesystem free', volume),
      connections: figure('Active connections', receiverSection),
      records: figure('Records received', receiverSection),
      bytes: figure('Data received', receiverSection),
      lastInput: figure('Last input', receiverSection),
      errors: figure('Errors', receiverSection),
    }).toEqual({
      storage: ['3.0 MiB', 'Source input 1.0 MiB · 3.0× on disk'],
      storageTitles: [null, '3.0 MiB', 'Source input 1.0 MiB · 3.0× on disk'],
      sourceRecords: ['12,000'],
      timelinePoints: ['7'],
      hosts: ['2 / 1', 'Observed hosts / receiver scans'],
      available: ['25 GiB'],
      size: ['100 GiB'],
      free: ['30 GiB', 'Includes space reserved by the filesystem'],
      connections: ['1'],
      records: ['1,234'],
      bytes: ['1.5 KiB'],
      lastInput: ['2m ago', formatAbsoluteTime(ago(120))],
      errors: ['3', '1 transport · 2 rejected records'],
    });
  });
});

// The times read in UTC, labelled, wherever the browser is: here, behind
// UTC. The server sends them in UTC or with the offset of its own zone.
describe('ServiceOperationsView times', () => {
  beforeEach(() => {
    vi.stubEnv('TZ', 'America/New_York');
    vi.setSystemTime(NOW);
  });
  afterEach(() => {
    vi.unstubAllEnvs();
  });

  it('shows when the storage was measured and the last input arrived in UTC', async () => {
    const lastReceivedAt = '2026-08-24T02:30:00+02:00';
    // The receiver feeds another case; this one was received earlier.
    route('GET /api/ingest', () => feeding('live', receiving(
      [{ scan_ref: 'scan-l', hostname: 'HOST-L', scan_id: 'scan-l', records: 4, last_received_at: lastReceivedAt }],
      { identified_scans: 1, last_received_at: lastReceivedAt },
    )));
    renderCase(receivedCase(
      [{ scan_ref: 'scan-a', hostname: 'HOST-A', scan_id: 'scan-a', records: 4, last_received_at: lastReceivedAt }],
    ));
    await settle();

    expect(screen.getByText(/^Storage measured/).textContent).toBe('Storage measured 2026-06-01 00:00:00 UTC');
    expect(figure('Last input', screen.getByRole('region', { name: 'Network receiver' })))
      .toEqual(['11h ago', '2026-08-24 00:30:00 UTC']);

    // A scan's last record: how long ago in the table, the time on hover.
    await openSection(/^Received scans/);
    const lastReceived = within(screen.getByRole('table')).getByText('11h ago');
    fireEvent.mouseEnter(lastReceived);
    await settle();
    expect(screen.getByRole('tooltip').textContent).toBe('2026-08-24 00:30:00 UTC');
  });

  it('shows the time of the last refresh in UTC when the server sends no measuring time', async () => {
    route('GET /api/operations', () => ({ ...operations, measured_at: '' }));
    renderView();
    await settle();

    expect(screen.getByText(/^Storage measured/).textContent).toBe('Storage measured 2026-08-24 12:00:00 UTC');
  });
});

describe('ServiceOperationsView MCP status', () => {
  const mcpBase: MCPInfo = {
    enabled: true,
    available: false,
    endpoint: 'http://127.0.0.1:8080/mcp',
    transport: 'streamable-http',
    local_only: true,
    authentication: 'none',
    server_name: 'thor-lens',
    version: '1',
    tool_count: 0,
    resource_count: 0,
    active_case: '',
  };

  // The status and binding read as on the Setup page's Connect AI tab and
  // panel. This view always has an active case, so MCP that serves none
  // needs its connection checked.
  it.each([
    {
      name: 'no MCP status',
      mcp: undefined,
      status: ['Status unknown', 'gray'],
      binding: ['Current case', 'No MCP data source'],
    },
    {
      name: 'MCP disabled',
      mcp: { enabled: false },
      status: ['Disabled', 'gray'],
      binding: ['Current case', 'No MCP data source'],
    },
    {
      name: 'a failed activation',
      mcp: { status_reason: 'activation_failed', binding_mode: 'receiver' },
      status: ['Opening failed', 'red'],
      binding: ['Follows receiver', 'No MCP data source'],
    },
    {
      name: 'a deactivated receiver binding',
      mcp: { status_reason: 'deactivated', binding_mode: 'receiver' },
      status: ['Case closed', 'orange'],
      binding: ['Receiver following paused', 'No MCP data source'],
    },
    {
      name: 'MCP ready on the active case',
      mcp: { available: true, active_case: 'case-a', binding_mode: 'manual', active_requests: 2, active_agent_runs: 1 },
      status: ['Ready', 'green'],
      binding: ['Follows the open case', 'case-a'],
      requests: '2',
      workers: '1',
    },
    {
      name: 'an active case MCP does not serve',
      mcp: { active_case: 'case-a' },
      status: ['Check connection', 'orange'],
      binding: ['Current case', 'case-a'],
    },
    {
      name: 'the first receiver batch',
      mcp: { status_reason: 'waiting_for_first_batch', binding_mode: 'receiver' },
      status: ['Check connection', 'orange'],
      binding: ['Follows receiver', 'No MCP data source'],
    },
    {
      name: 'no open case',
      mcp: { status_reason: 'waiting_for_service_case', binding_mode: 'manual' },
      status: ['Check connection', 'orange'],
      binding: ['Follows the open case', 'No MCP data source'],
    },
  ])('shows $name', async ({ mcp, status, binding, requests, workers }) => {
    renderView(mcp ? { ...mcpBase, ...mcp } as MCPInfo : undefined);
    await settle();

    const section = screen.getByRole('region', { name: 'MCP for AI clients' });
    expect({
      status: [...section.querySelectorAll('.mantine-Badge-root')].map(badge),
      binding: figure('Case binding', section),
      requests: figure('Active MCP requests', section),
      workers: figure('Running AI workers', section),
    }).toEqual({
      status: [status],
      binding,
      requests: [requests ?? '—'],
      workers: [workers ?? '—'],
    });
  });
});

// The overview answers first where to connect: the address THOR sends scans
// to and the address AI clients use. Figures open on request.
describe('ServiceOperationsView connection points', () => {
  const mcp: MCPInfo = {
    enabled: true,
    available: true,
    endpoint: 'http://127.0.0.1:8080/mcp',
    transport: 'streamable-http',
    local_only: false,
    authentication: 'token',
    server_name: 'thor-lens',
    version: '1',
    tool_count: 49,
    resource_count: 1,
    active_case: 'case-a',
  };

  function listening(fields: Partial<NetworkIngestResponse>): NetworkIngestResponse {
    return {
      ...receiving([], { case_name: 'case-a', records: 0 }),
      case_name: 'case-a',
      transport: 'tcp',
      ...fields,
    };
  }

  function address(section: HTMLElement): string | null {
    return section.querySelector('code')?.textContent ?? null;
  }

  function details(section: HTMLElement): HTMLButtonElement {
    return within(section).getByRole<HTMLButtonElement>('button', { name: 'Details' });
  }

  it('shows the receiver address with its port and the MCP endpoint, figures closed', async () => {
    route('GET /api/ingest', () => listening({
      listen_address: '0.0.0.0:9443',
      sender_address: 'lens.example:9443',
      allowed_sender_cidrs: ['0.0.0.0/0'],
    }));
    renderView(mcp);
    await settle();

    const where = screen.getByLabelText('Where to connect');
    const receiverSection = within(where).getByRole('region', { name: 'Network receiver' });
    const mcpSection = within(where).getByRole('region', { name: 'MCP for AI clients' });
    expect({
      // The connection points come before the case figures.
      first: where.compareDocumentPosition(screen.getByLabelText('Case summary')) & Node.DOCUMENT_POSITION_FOLLOWING,
      receiver: address(receiverSection),
      receiverFacts: within(receiverSection).getByText(/^Port /).textContent,
      receiverCopy: within(receiverSection).getByRole<HTMLButtonElement>('button', { name: 'Copy receiver address' }).disabled,
      receiverDetails: details(receiverSection).getAttribute('aria-expanded'),
      mcp: address(mcpSection),
      mcpFacts: within(mcpSection).getByText(/^Streamable HTTP/).textContent,
      mcpCopy: within(mcpSection).getByRole<HTMLButtonElement>('button', { name: 'Copy MCP endpoint' }).disabled,
      mcpDetails: details(mcpSection).getAttribute('aria-expanded'),
    }).toEqual({
      first: Node.DOCUMENT_POSITION_FOLLOWING,
      receiver: 'tcp://lens.example:9443',
      receiverFacts: 'Port 9443 · TCP without TLS encryption · Any reachable source',
      receiverCopy: false,
      receiverDetails: 'false',
      mcp: 'http://127.0.0.1:8080/mcp',
      mcpFacts: 'Streamable HTTP · Access token required · 49 tools',
      mcpCopy: false,
      mcpDetails: 'false',
    });

    fireEvent.click(details(receiverSection));
    expect(details(receiverSection).getAttribute('aria-expanded')).toBe('true');
  });

  it('names the port and asks for the host of a receiver on every interface', async () => {
    route('GET /api/ingest', () => listening({ listen_address: '0.0.0.0:9443' }));
    renderView(mcp);
    await settle();

    const section = screen.getByRole('region', { name: 'Network receiver' });
    expect({
      address: address(section),
      port: within(section).getByText(/^Port /).textContent,
      copy: within(section).getByRole<HTMLButtonElement>('button', { name: 'Copy receiver address' }).disabled,
      hint: within(section).getByText(/in place of <THOR_LENS_HOST>/).textContent,
      activity: within(section).getByText('Nothing received yet.').tagName,
    }).toEqual({
      address: 'tcp://<THOR_LENS_HOST>:9443',
      port: 'Port 9443 · TCP without TLS encryption · Not reported',
      copy: true,
      hint: 'Put the name or IP address under which the source systems reach this system in place of <THOR_LENS_HOST>.',
      activity: 'P',
    });
  });

  it('says how to start a receiver that is off, and that MCP is disabled', async () => {
    // A service that only serves imported cases to other systems.
    renderView({ ...mcp, enabled: false, available: false }, 'service');
    await settle();

    const receiverSection = screen.getByRole('region', { name: 'Network receiver' });
    const mcpSection = screen.getByRole('region', { name: 'MCP for AI clients' });
    expect({
      receiver: address(receiverSection),
      off: within(receiverSection).getByText(/^The network receiver is off\./).textContent,
      mcp: address(mcpSection),
      disabled: within(mcpSection).getByText('MCP access is disabled for this THOR Lens service.').tagName,
    }).toEqual({
      receiver: '--ingest-listen <address>:9443',
      off: 'The network receiver is off. Start THOR Lens with --ingest-listen <address>:9443 to receive scans.',
      mcp: null,
      disabled: 'P',
    });
  });

  // A workstation works on imported files: nothing sends it scans, so its
  // overview has one place to connect to.
  it('shows a workstation no receiver, unless the case was received', async () => {
    renderView(mcp, 'workstation');
    await settle();
    const where = screen.getByLabelText('Where to connect');
    expect(within(where).queryByRole('region', { name: 'Network receiver' })).toBeNull();
    expect(within(where).getByRole('region', { name: 'MCP for AI clients' })).toBeTruthy();
    cleanup();

    // A case that a service received keeps what the receiver recorded.
    renderCase(receivedCase([{ scan_ref: 'scan-a', hostname: 'HOST-A', scan_id: 'scan-a', records: 4 }]));
    await settle();
    expect(screen.getByRole('region', { name: 'Network receiver' }).textContent)
      .toContain('Historical receiver data for this case');
  });

  it('shows receiver errors without opening the figures', async () => {
    route('GET /api/ingest', () => ({
      ...listening({ listen_address: '127.0.0.1:9514' }),
      session: { case_name: 'case-a', records: 20, transport_errors: 1, rejected: 2, last_received_at: ago(120) },
    }));
    vi.setSystemTime(NOW);
    renderView(mcp);
    await settle();

    const section = screen.getByRole('region', { name: 'Network receiver' });
    expect(within(section).getByText(/receiver errors/).textContent)
      .toBe('3 receiver errors: 1 transport · 2 rejected records');
    expect(within(section).getByText(/^20 records received/).textContent)
      .toBe('20 records received · last input 2 minutes ago');
  });
});

// The view has a section for each thing an operator comes for. The client
// setup is one of them, not a tab of the settings dialog.
describe('ServiceOperationsView sections', () => {
  const tokenService: MCPInfo = {
    enabled: true,
    available: true,
    endpoint: 'http://127.0.0.1:8080/mcp',
    transport: 'streamable-http',
    local_only: false,
    authentication: 'token',
    active_case: 'case-a',
    server_name: 'THOR Lens MCP',
    version: '1.0.0',
    tool_count: 30,
    resource_count: 2,
  };

  it('shows the client setup with the access token in Connect AI', async () => {
    route('GET /api/access-token', () => ({ token: 'test-access-token-0001', variable: 'THORLENS_AUTH_TOKEN' }));
    renderView(tokenService);
    await settle();

    // The overview leads there.
    expect(screen.queryByRole('heading', { name: 'Connect an AI assistant' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Connect an AI client' }));
    await settle();

    expect(screen.getByRole('tab', { name: /^Connect AI/ }).getAttribute('aria-selected')).toBe('true');
    expect(screen.getByRole('heading', { name: 'Connect an AI assistant' })).toBeTruthy();
    expect(screen.getAllByRole('region', { name: /^Step \d/ }).map((step) => step.getAttribute('aria-label'))).toEqual([
      'Step 1: Put the access token into your terminal',
      'Step 2: Add THOR Lens to your client',
      'Step 3: Check the connection',
    ]);
    // The token is not in the page until it is asked for.
    expect(requestsTo('GET /api/access-token')).toBe(0);
    expect(document.body.textContent).not.toContain('test-access-token-0001');

    fireEvent.click(screen.getByRole('button', { name: 'Show access token' }));
    await settle();
    expect(screen.getAllByText('test-access-token-0001').length).toBe(1);
    expect(screen.getByText("export THORLENS_AUTH_TOKEN='test-access-token-0001'")).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Hide access token' }));
    await settle();
    expect(document.body.textContent).not.toContain('test-access-token-0001');
  });

  it('opens the section its address names and reports a change', async () => {
    const onTabChange = vi.fn();
    render(
      <MantineProvider theme={theme} env="test">
        <ServiceOperationsView meta={meta} mcpInfo={{ ...tokenService, authentication: 'none' }} tab="connect" onTabChange={onTabChange} />
      </MantineProvider>,
    );
    await settle();

    expect(screen.getByRole('heading', { name: 'Connect an AI assistant' })).toBeTruthy();
    // Without a token there is no step for one.
    expect(screen.getAllByRole('region', { name: /^Step \d/ }).map((step) => step.getAttribute('aria-label'))).toEqual([
      'Step 1: Add THOR Lens to your client',
      'Step 2: Check the connection',
    ]);

    fireEvent.click(screen.getByRole('tab', { name: 'Overview' }));
    expect(onTabChange).toHaveBeenCalledWith('overview');
  });

  it('shows the overview for a section the case does not have', async () => {
    // No receiver data: there are no scans to list and no senders to set up.
    render(
      <MantineProvider theme={theme} env="test">
        <ServiceOperationsView meta={meta} tab="scans" />
      </MantineProvider>,
    );
    await settle();

    expect(screen.getByRole('tab', { name: 'Overview' }).getAttribute('aria-selected')).toBe('true');
    expect(screen.getByRole('region', { name: 'MCP for AI clients' })).toBeTruthy();
  });
});
