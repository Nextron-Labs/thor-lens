// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import type { ComponentProps } from 'react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import type { MCPInfo } from '../api/types';
import { theme } from '../theme';
import { formatAbsoluteTime } from '../utils/format';
import { NetworkIngestPanel } from './NetworkIngestPanel';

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
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  delete (navigator as { clipboard?: unknown }).clipboard;
  window.localStorage.clear();
});

// The server's message while it retries preparing received records.
const RETRY_MESSAGE = 'THOR Lens could not prepare newly received records for analysis yet; '
  + 'it will retry automatically';
const RETRY_TITLE = 'Newly received records are not ready for analysis';

// GET /api/ingest for an open receive session; 40 of its 120 records are not
// in the live case yet.
function ingestState(projection: Record<string, unknown>) {
  return {
    enabled: true,
    accepting: true,
    case_name: 'live',
    transport: 'tcp',
    listen_address: '127.0.0.1:9514',
    display_address: 'tcp://127.0.0.1:9514',
    session: {
      session_id: 'session-1',
      case_name: 'live',
      lifecycle: 'open',
      transport: 'idle',
      health: 'healthy',
      completeness: 'partial_unknown',
      coverage: 'unknown',
      records: 120,
      bytes: 4096,
      rejected: 0,
      diagnostics: 0,
      identified_scans: 0,
      reported_complete_scans: 0,
      population_eligible_scans: 0,
      unidentified_records: 120,
      active_connections: 0,
      allow_partial: false,
      sources: [],
      scans: [],
      case_available: true,
      data_revision: 3,
      materialized_records: 80,
      ...projection,
    },
  };
}

// Answers GET /api/ingest with each state in turn and repeats the last one.
function serveIngestStates(...states: unknown[]) {
  let call = 0;
  const fetch = vi.fn(async (input: RequestInfo | URL) => {
    const path = new URL(String(input), window.location.href).pathname;
    if (path !== '/api/ingest') {
      return new Response(JSON.stringify({ error: `no test route for ${path}` }), { status: 404 });
    }
    const state = states[Math.min(call++, states.length - 1)];
    return new Response(JSON.stringify(state), {
      status: 200,
      headers: { 'Content-Type': 'application/json' },
    });
  });
  vi.stubGlobal('fetch', fetch);
  return fetch;
}

// The server's limits on a seal: it removes at most 256 scans, and it keeps
// the confirmation tokens of the 256 newest removal previews.
const SEAL_CLEANUP_LIMIT = 256;

// GET /api/ingest for an open session whose one host has a successful scan
// and `failed` earlier failed attempts, the seal review's cleanup candidates.
function sessionWithFailedAttempts(failed: number) {
  const attempts = Array.from({ length: failed }, (_, index) => ({
    scan_ref: `scan-failed-${index}`,
    hostname: 'HOST-A',
    scan_id: `failed-${index}`,
    records: 2,
    first_received_at: new Date(Date.UTC(2026, 7, 24, 12, 0, index)).toISOString(),
    finish_observed: false,
    population_eligible: false,
  }));
  return ingestState({
    records: 2 * failed + 5,
    materialized_records: 2 * failed + 5,
    identified_scans: failed + 1,
    reported_complete_scans: 1,
    population_eligible_scans: 1,
    unidentified_records: 0,
    scans: [...attempts, {
      scan_ref: 'scan-retry',
      hostname: 'HOST-A',
      scan_id: 'successful-retry',
      records: 5,
      first_received_at: '2026-08-24T13:00:00.000Z',
      finish_observed: true,
      population_eligible: true,
    }],
  });
}

// A fake receiver for the seal review. A removal preview answers after a
// timer tick, so overlapping previews are counted, and held previews once the
// test releases them. The seal answers as the server does for too many
// cleanup scans (400) or an evicted token (412).
function serveSealReview(state: unknown, { holdPreviews = false } = {}) {
  let releasePreviews = () => {};
  const previewsReleased = holdPreviews
    ? new Promise<void>((resolve) => { releasePreviews = resolve; })
    : Promise.resolve();
  const server = {
    previews: 0,
    previewsInFlight: 0,
    maxPreviewsInFlight: 0,
    seals: [] as Array<{ status: number; cleanupScans: number }>,
    releasePreviews: () => releasePreviews(),
  };
  const tokens: string[] = [];
  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(String(input), window.location.href).pathname;
    if (path === '/api/ingest') return json(state);
    const preview = /^\/api\/ingest\/scans\/([^/]+)\/removal-preview$/.exec(path);
    if (preview) {
      server.previews += 1;
      server.previewsInFlight += 1;
      server.maxPreviewsInFlight = Math.max(server.maxPreviewsInFlight, server.previewsInFlight);
      await previewsReleased;
      await new Promise((resolve) => setTimeout(resolve, 0));
      server.previewsInFlight -= 1;
      const token = `token-${server.previews}`;
      tokens.push(token);
      if (tokens.length > SEAL_CLEANUP_LIMIT) tokens.shift();
      return json({
        scan: { scan_ref: decodeURIComponent(preview[1]), hostname: 'HOST-A' },
        removable: true,
        affected_events: 2,
        confirmation_token: token,
      });
    }
    if (path === '/api/ingest/finalize') {
      const cleanupScans: Array<{ confirmation_token: string }> = JSON.parse(String(init?.body)).cleanup_scans ?? [];
      const status = cleanupScans.length > SEAL_CLEANUP_LIMIT
        ? 400
        : cleanupScans.every((scan) => tokens.includes(scan.confirmation_token)) ? 200 : 412;
      server.seals.push({ status, cleanupScans: cleanupScans.length });
      return status === 200 ? json(state) : json({ error: 'seal refused' }, status);
    }
    return json({ error: `no test route for ${path}` }, 404);
  }));
  return server;
}

function renderPanel() {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <NetworkIngestPanel onCasesChanged={() => {}} onOpenCase={async () => {}} />
    </MantineProvider>,
  );
}

describe('NetworkIngestPanel', () => {
  it('shows an orange alert while preparing received records is retrying', async () => {
    const fetch = serveIngestStates(
      ingestState({ projection_status: 'retrying', projection_error: RETRY_MESSAGE }),
      ingestState({ projection_status: 'processing' }),
    );
    renderPanel();

    // A status message, not an alert; the title names it.
    const alert = await screen.findByRole('status', { name: RETRY_TITLE });
    expect(alert.textContent).toContain(`${RETRY_MESSAGE}. The received data is kept.`);
    expect(alert.getAttribute('style')).toContain('orange');
    expect(screen.getByText('120 received · 40 processing')).toBeTruthy();

    // A projection that is catching up again is not an error.
    fireEvent.click(screen.getByRole('button', { name: 'Refresh received-case status' }));
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByText(RETRY_TITLE)).toBeNull());
    expect(screen.getByText('120 received · 40 processing')).toBeTruthy();
  });

  it('checks at most 256 cleanup candidates, 4 at a time, and seals with them', async () => {
    const server = serveSealReview(sessionWithFailedAttempts(300));
    renderPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Stop receiving and seal case live' }));
    // The button appears once every removal check has answered. Over the long
    // review a query takes most of a second, and a failing one in waitFor
    // prints the whole document, so wait and find attempts with selectors.
    await waitFor(() => expect([...document.querySelectorAll('button')].some(
      (button) => button.textContent === 'Select cleanup candidates',
    )).toBe(true), { timeout: 10_000 });
    fireEvent.click(screen.getByRole('button', { name: 'Select cleanup candidates' }));
    // The review lists the attempts oldest first.
    const attemptSelected = (index: number) => document.querySelector<HTMLInputElement>(
      `input[aria-label="Delete scan attempt failed-${index} from HOST-A before sealing"]`,
    )?.checked;
    const review = {
      limitShown: screen.queryByText(/^Deletion is checked for the first 256 of 300 cleanup candidates/) !== null,
      selected: [0, 255, 256, 299].map(attemptSelected),
    };
    fireEvent.click(screen.getByRole('button', { name: /^Delete \d+ and seal$/ }));
    await waitFor(() => expect(server.seals).toHaveLength(1));

    expect({
      review,
      seals: server.seals,
      previews: server.previews,
      maxPreviewsInFlight: server.maxPreviewsInFlight,
    }).toEqual({
      review: { limitShown: true, selected: [true, true, false, false] },
      seals: [{ status: 200, cleanupScans: 256 }],
      previews: 256,
      maxPreviewsInFlight: 4,
    });
  }, 30_000);

  it('starts no more removal checks once the seal review is closed', async () => {
    const server = serveSealReview(sessionWithFailedAttempts(300), { holdPreviews: true });
    renderPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Stop receiving and seal case live' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Keep receiving' }));
    server.releasePreviews();
    await waitFor(() => expect(server.previewsInFlight).toBe(0));
    expect(server.previews).toBe(4);
  }, 30_000);
});

// The tests below pin what the panel shows for representative answers of
// GET /api/ingest and which requests its actions send.

function json(body: unknown, status = 200, statusText = 'OK') {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

interface ReceiverRequest {
  method: string;
  path: string;
  body?: Record<string, unknown>;
  ifMatch: string | null;
}

// A fake receiver service. GET /api/ingest answers `state`; a removal
// preview, a removal and a seal answer what the test's handler returns: a
// body, a Response, or a promise of either. Every request is recorded.
interface FakeReceiver {
  state: unknown;
  requests: ReceiverRequest[];
  preview: (scanRef: string) => unknown;
  remove: (scanRef: string) => unknown;
  finalize: (body: Record<string, unknown> | undefined) => unknown;
  sent: (method: string, path: string) => ReceiverRequest[];
}

function serveReceiver(state: unknown): FakeReceiver {
  const server: FakeReceiver = {
    state,
    requests: [],
    preview: (scanRef) => ({
      scan: { scan_ref: scanRef, hostname: 'HOST-A', scan_id: scanRef },
      removable: true,
      affected_events: 2,
      confirmation_token: `token-${scanRef}`,
    }),
    remove: () => new Response(null, { status: 204 }),
    finalize: () => server.state,
    sent: (method, path) => server.requests.filter(
      (request) => request.method === method && request.path === path,
    ),
  };
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const { pathname } = new URL(String(input), window.location.href);
    const method = init?.method ?? 'GET';
    const body = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
    server.requests.push({
      method,
      path: pathname,
      body,
      ifMatch: new Headers(init?.headers).get('If-Match'),
    });
    const scan = /^\/api\/ingest\/scans\/([^/]+)(\/removal-preview)?$/.exec(pathname);
    let answer: unknown;
    if (method === 'GET' && pathname === '/api/ingest') {
      answer = server.state;
    } else if (method === 'POST' && scan?.[2]) {
      answer = await server.preview(decodeURIComponent(scan[1]));
    } else if (method === 'DELETE' && scan && !scan[2]) {
      answer = await server.remove(decodeURIComponent(scan[1]));
    } else if (method === 'POST' && pathname === '/api/ingest/finalize') {
      answer = await server.finalize(body);
    } else {
      answer = json({ error: `no test route for ${method} ${pathname}` }, 404, 'Not Found');
    }
    return answer instanceof Response ? answer.clone() : json(answer);
  }));
  return server;
}

// GET /api/ingest of an open TLS receiver that advertises a sender address;
// `session` is merged into the open session of ingestState.
function tlsReceiver(
  response: Record<string, unknown> = {},
  session: Record<string, unknown> = {},
) {
  return {
    ...ingestState(session),
    transport: 'tls',
    listen_address: '0.0.0.0:9443',
    display_address: 'tls://lens.example:9443',
    sender_address: 'lens.example:9443',
    allowed_sender_cidrs: ['10.0.0.0/8', '192.168.0.0/16'],
    log_timezone: 'Europe/Berlin',
    max_connections: 64,
    ...response,
  };
}

function receivedScan(scanRef: string, hostname: string, fields: Record<string, unknown> = {}) {
  return {
    scan_ref: scanRef,
    hostname,
    scan_id: scanRef,
    records: 2,
    first_received_at: '2026-08-24T12:00:00.000Z',
    ...fields,
  };
}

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

function renderReceiverPanel(props: Partial<ComponentProps<typeof NetworkIngestPanel>> = {}) {
  const onCasesChanged = vi.fn();
  const onOpenCase = vi.fn<(caseName: string) => Promise<void>>(async () => {});
  render(
    <MantineProvider theme={theme} defaultColorScheme="dark" env="test">
      <NetworkIngestPanel onCasesChanged={onCasesChanged} onOpenCase={onOpenCase} {...props} />
    </MantineProvider>,
  );
  return { onCasesChanged, onOpenCase };
}

// The innermost element whose whole text, across its child elements, is text.
function textOf(text: string, container: HTMLElement = document.body): HTMLElement {
  return within(container).getByText((_, element) => element?.textContent === text
    && ![...(element?.children ?? [])].some((child) => child.textContent === text));
}

function hasText(text: string): boolean {
  return within(document.body).queryAllByText((_, element) => element?.textContent === text).length > 0;
}

// The lines under a summary tile's label: its value and its detail.
function tile(label: string, container: HTMLElement = document.body): string[] {
  const labelElement = within(container).getByText(label);
  return [...labelElement.parentElement!.children]
    .slice(1)
    .map((child) => child.textContent ?? '');
}

// The value next to a label of the collection setup and its settings.
function setting(label: string): string {
  return screen.getByText(label).nextElementSibling?.textContent ?? '';
}

function senderCommand(): string {
  return screen.getByText(/ --remote-log /).textContent ?? '';
}

function button(name: string | RegExp): HTMLButtonElement {
  return screen.getByRole('button', { name }) as HTMLButtonElement;
}

function badges(container: HTMLElement = document.body): string[] {
  return [...container.querySelectorAll('.mantine-Badge-label')].map((badge) => badge.textContent ?? '');
}

// Whether the setup details of a receiver that is not configured are shown:
// a collapsed section keeps its content at height 0.
function setupDetailsShown(): boolean {
  const details = document.getElementById('network-receiving-setup-details');
  return details?.parentElement?.style.height !== '0px';
}

describe('NetworkIngestPanel collection setup', () => {
  it('shows the sender commands and settings of a TLS receiver with a sender address', async () => {
    serveReceiver(tlsReceiver());
    renderReceiverPanel({ section: 'setup' });

    await screen.findByText('Send THOR scans to this receiver');
    expect(senderCommand()).toBe('sudo ./thor-linux-64 --remote-log lens.example:9443:JSON:TCPTLS');
    expect(textOf('Run with administrative privileges on Linux.')).toBeTruthy();
    fireEvent.click(screen.getByRole('tab', { name: 'Windows' }));
    expect(senderCommand()).toBe('.\\thor64.exe --remote-log lens.example:9443:JSON:TCPTLS');
    expect(textOf('Run from an elevated Windows terminal.')).toBeTruthy();
    fireEvent.click(screen.getByRole('tab', { name: 'macOS' }));
    expect(senderCommand()).toBe('sudo ./thor-macosx --remote-log lens.example:9443:JSON:TCPTLS');
    expect(textOf('Run with administrative privileges on macOS.')).toBeTruthy();
    expect(button('Copy macOS THOR sender command').disabled).toBe(false);
    expect(textOf('Keep any normal scan options; --remote-log only adds this receiver as an output target.')).toBeTruthy();

    expect({
      address: setting('Receiver address'),
      transmission: setting('Transmission'),
      sourceAccess: setting('Source access'),
      destination: textOf('Destination case: live').tagName,
    }).toEqual({
      address: 'tls://lens.example:9443',
      transmission: 'TCP with TLS encryption',
      sourceAccess: '10.0.0.0/8 +1',
      destination: 'P',
    });
    expect(button('Copy THOR sender target').disabled).toBe(false);
    expect(hasText('Any reachable source can connect.')).toBe(false);

    const settingsToggle = button('Show technical settings');
    expect(settingsToggle.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(settingsToggle);
    expect(button('Hide technical settings').getAttribute('aria-expanded')).toBe('true');
    expect({
      listen: setting('Listen address'),
      target: setting('THOR sender target'),
      networks: setting('Allowed source networks'),
      timezone: setting('Zone-less log timestamp timezone'),
      limit: setting('Concurrent sender limit'),
    }).toEqual({
      listen: '0.0.0.0:9443',
      target: 'lens.example:9443',
      networks: '10.0.0.0/8, 192.168.0.0/16',
      timezone: 'Europe/Berlin',
      limit: '64',
    });
    expect(textOf('The receiver listens on 0.0.0.0:9443 and advertises lens.example:9443 to source systems.')).toBeTruthy();
    expect(textOf('These settings are read-only while the service is running. Source-network filtering restricts connection addresses; it does not authenticate senders.')).toBeTruthy();
    expect(screen.queryByText(/in place of <THOR_LENS_HOST>/)).toBeNull();
  });

  it.each(['0.0.0.0:9514', '[::]:9514'])(
    'shows a placeholder command for a receiver bound to every interface (%s)',
    async (listenAddress) => {
      serveReceiver({
        enabled: true,
        case_name: 'live',
        transport: 'tcp',
        listen_address: listenAddress,
        allowed_sender_cidrs: ['0.0.0.0/0'],
      });
      renderReceiverPanel({ section: 'setup' });

      await screen.findByText('Send THOR scans to this receiver');
      expect(senderCommand()).toBe('sudo ./thor-linux-64 --remote-log <THOR_LENS_HOST>:9514:JSON:TCP');
      expect(button('Copy Linux THOR sender command').disabled).toBe(true);
      expect(setting('Receiver address')).toBe('tcp://<THOR_LENS_HOST>:9514');
      expect(button('Copy THOR sender target').disabled).toBe(true);
      expect(setting('Transmission')).toBe('TCP without TLS encryption');
      expect(setting('Source access')).toBe('Any reachable source');
      expect(textOf('Any reachable source can connect. Sender identity is not authenticated. Restrict access with --ingest-allow-cidr <CIDR>, for example --ingest-allow-cidr 192.168.178.0/24.')).toBeTruthy();
      expect(textOf('Put the name or IP address under which the source systems reach this system in place of <THOR_LENS_HOST>. The receiver listens on every interface of its system, so THOR Lens cannot name the address; start it with --public-host name or --ingest-sender-address host:port to show a complete, copy-ready command.')).toBeTruthy();

      fireEvent.click(button('Show technical settings'));
      expect({
        listen: setting('Listen address'),
        target: setting('THOR sender target'),
        networks: setting('Allowed source networks'),
        timezone: setting('Zone-less log timestamp timezone'),
        limit: setting('Concurrent sender limit'),
        advertised: hasText(`The receiver listens on ${listenAddress} and advertises ${listenAddress} to source systems.`),
      }).toEqual({
        listen: listenAddress,
        target: '<THOR_LENS_HOST>:9514',
        networks: '0.0.0.0/0',
        timezone: 'Not reported',
        limit: 'Not reported',
        advertised: false,
      });
    },
  );

  it.each([
    {
      name: 'a loopback listener without source networks',
      response: { listen_address: '127.0.0.1:9514' },
      address: 'tcp://127.0.0.1:9514',
      command: '127.0.0.1:9514:JSON:TCP',
      transmission: 'TCP without TLS encryption',
      sourceAccess: 'Local machine only',
    },
    {
      name: 'a localhost listener',
      response: { listen_address: 'localhost:9514', display_address: undefined },
      address: 'tcp://localhost:9514',
      command: 'localhost:9514:JSON:TCP',
      transmission: 'TCP without TLS encryption',
      sourceAccess: 'Local machine only',
    },
    {
      name: 'an IPv6 loopback listener',
      response: { listen_address: '[::1]:9514', display_address: undefined },
      address: 'tcp://[::1]:9514',
      command: '[::1]:9514:JSON:TCP',
      transmission: 'TCP without TLS encryption',
      sourceAccess: 'Local machine only',
    },
    {
      name: 'a listener on another address without source networks',
      response: { listen_address: '192.0.2.10:9514', display_address: undefined },
      address: 'tcp://192.0.2.10:9514',
      command: '192.0.2.10:9514:JSON:TCP',
      transmission: 'TCP without TLS encryption',
      sourceAccess: 'Not reported',
    },
    {
      name: 'one source network',
      response: { listen_address: '192.0.2.10:9514', display_address: undefined, allowed_sender_cidrs: ['10.0.0.0/8'] },
      address: 'tcp://192.0.2.10:9514',
      command: '192.0.2.10:9514:JSON:TCP',
      transmission: 'TCP without TLS encryption',
      sourceAccess: '10.0.0.0/8',
    },
    {
      name: 'an unrestricted IPv6 source network',
      response: { listen_address: '192.0.2.10:9514', display_address: undefined, allowed_sender_cidrs: ['10.0.0.0/8', '::/0'] },
      address: 'tcp://192.0.2.10:9514',
      command: '192.0.2.10:9514:JSON:TCP',
      transmission: 'TCP without TLS encryption',
      sourceAccess: 'Any reachable source',
    },
    {
      name: 'a TLS display address without a transport',
      response: { transport: undefined, display_address: 'tls://lens.example:9443', listen_address: '0.0.0.0:9443' },
      address: 'tls://lens.example:9443',
      command: 'lens.example:9443:JSON:TCPTLS',
      transmission: 'TCP with TLS encryption',
      sourceAccess: 'Not reported',
    },
    {
      name: 'a TCP display address',
      response: { display_address: 'tcp://lens.example:9514', listen_address: '0.0.0.0:9514' },
      address: 'tcp://lens.example:9514',
      command: 'lens.example:9514:JSON:TCP',
      transmission: 'TCP without TLS encryption',
      sourceAccess: 'Not reported',
    },
    {
      name: 'only the session listen address',
      response: { listen_address: undefined, display_address: undefined },
      session: { listen_address: '192.0.2.10:9514' },
      address: 'tcp://192.0.2.10:9514',
      command: '192.0.2.10:9514:JSON:TCP',
      transmission: 'TCP without TLS encryption',
      sourceAccess: 'Not reported',
    },
  ])('shows the sender target for $name', async ({ response, session, address, command, transmission, sourceAccess }) => {
    serveReceiver({ ...ingestState(session ?? {}), ...response });
    renderReceiverPanel({ section: 'setup' });

    await screen.findByText('Send THOR scans to this receiver');
    expect({
      address: setting('Receiver address'),
      command: senderCommand(),
      transmission: setting('Transmission'),
      sourceAccess: setting('Source access'),
    }).toEqual({
      address,
      command: `sudo ./thor-linux-64 --remote-log ${command}`,
      transmission,
      sourceAccess,
    });
  });

  it('shows no sender command or address when the receiver reports none', async () => {
    serveReceiver({ ...ingestState({}), listen_address: undefined, display_address: undefined });
    renderReceiverPanel({ section: 'setup' });

    await screen.findByText('Send THOR scans to this receiver');
    expect(screen.queryByText(/ --remote-log /)).toBeNull();
    expect(setting('Receiver address')).toBe('Not reported');
    expect(screen.queryByRole('button', { name: 'Copy THOR sender target' })).toBeNull();
    fireEvent.click(button('Show technical settings'));
    expect(setting('Listen address')).toBe('Not reported');
    expect(setting('THOR sender target')).toBe('Not reported');
  });

  it('explains how to enable a receiver that is not configured', async () => {
    serveReceiver({ enabled: false });
    renderReceiverPanel({ section: 'setup' });

    const details = await screen.findByRole('button', { name: 'Setup details' });
    expect(badges()).toEqual(['Off']);
    expect(textOf('Optionally receive THOR JSON or SYSLOGJSON over TCP or TCP-TLS.')).toBeTruthy();
    expect(details.getAttribute('aria-expanded')).toBe('true');
    expect(setupDetailsShown()).toBe(true);
    expect(textOf('Network receiving is not configured for this THOR Lens service.')).toBeTruthy();
    expect(textOf('Simplest setup: --ingest-listen <THOR_LENS_IP>:9443. The resolved case, timezone, transport, and source policy are shown at startup.')).toBeTruthy();
    fireEvent.click(details);
    expect(details.getAttribute('aria-expanded')).toBe('false');
  });

  it('keeps the setup details as the analyst left them', async () => {
    serveReceiver({ enabled: false });
    renderReceiverPanel({ section: 'setup' });
    const details = await screen.findByRole('button', { name: 'Setup details' });
    fireEvent.click(details);
    expect(details.getAttribute('aria-expanded')).toBe('false');

    cleanup();
    renderReceiverPanel({ section: 'setup' });
    const closed = await screen.findByRole('button', { name: 'Setup details' });
    expect([closed.getAttribute('aria-expanded'), setupDetailsShown()]).toEqual(['false', false]);
    fireEvent.click(closed);

    cleanup();
    renderReceiverPanel({ section: 'setup' });
    const opened = await screen.findByRole('button', { name: 'Setup details' });
    expect([opened.getAttribute('aria-expanded'), setupDetailsShown()]).toEqual(['true', true]);
  });

  it.each([
    { name: 'an automatic case resumed after a restart', response: { session_resumed: true }, shown: true },
    { name: 'a resumed case the operator chose', response: { session_resumed: true, case_automatic: false }, shown: false },
    { name: 'a resumed case that is sealed', response: { session_resumed: true }, session: { lifecycle: 'published' }, shown: false },
    { name: 'a resumed case that is being sealed', response: { session_resumed: true }, session: { lifecycle: 'finalizing' }, shown: false },
    // Nothing was received, so there is nothing that continues.
    { name: 'a resumed case that has received nothing', response: { session_resumed: true }, session: { records: 0, materialized_records: 0, scans: [] }, shown: false },
    { name: 'a new case', response: {}, shown: false },
  ])('explains $name', async ({ response, session, shown }) => {
    serveReceiver({ ...ingestState(session ?? {}), ...response });
    renderReceiverPanel();

    await screen.findByText('Send THOR scans to this receiver');
    expect(hasText('Receive case resumed after service restart.')).toBe(shown);
    if (shown) {
      // What to do about it opens on request.
      expect(button('How to start a new receiver case').getAttribute('aria-expanded')).toBe('false');
      expect(textOf('THOR Lens found this unfinished automatic receiver case when the service started and continued receiving into it. To start a new dated receiver case, stop receiving and seal this case, then restart THOR Lens with the same service command.')).toBeTruthy();
    }
  });
});

describe('NetworkIngestPanel data path status', () => {
  it.each([
    {
      name: 'MCP disabled',
      mcp: { enabled: false },
      badge: 'MCP disabled',
      message: 'Incoming records are stored normally, but MCP access is disabled for this service.',
      source: 'MCP disabled',
      binding: 'Uses the current case',
    },
    {
      name: 'a deactivated receiver binding',
      mcp: { status_reason: 'deactivated', binding_mode: 'receiver' },
      badge: 'Case closed',
      message: 'The case was closed, so the receiver case does not open automatically until THOR Lens restarts. MCP stays unavailable until someone opens a case.',
      source: 'Waiting for a case',
      binding: 'Automatic receiver binding is paused until THOR Lens restarts',
    },
    {
      name: 'a failed activation',
      mcp: { status_reason: 'activation_failed', binding_mode: 'receiver' },
      badge: 'Opening failed',
      message: 'THOR Lens could not open the receiver case for MCP. Review the service log before relying on AI queries.',
      // The only error; every other message is a status message.
      role: 'alert',
      source: 'Waiting for a case',
      binding: 'Follows receiver automatically',
    },
    {
      name: 'another active case',
      mcp: { status_reason: 'blocked_by_active_case', active_case: 'other' },
      serviceCase: 'other',
      badge: 'Case mismatch',
      message: 'Incoming records are stored in live, while MCP currently queries other. Close the current case before opening the receiver case.',
      source: 'other',
      binding: 'Uses the current case',
    },
    {
      name: 'MCP on another case',
      mcp: { available: true, active_case: 'other', binding_mode: 'manual' },
      badge: 'Case mismatch',
      message: 'Incoming records are stored in live, while MCP currently queries other. Close the current case before opening the receiver case.',
      source: 'other',
      binding: 'Uses a manually opened case',
    },
    {
      name: 'an import in progress',
      mcp: { status_reason: 'blocked_by_active_import', binding_mode: 'receiver' },
      badge: 'Waiting',
      message: 'Opening the receiver case automatically waits for the current import to finish.',
      source: 'Waiting for a case',
      binding: 'Follows receiver automatically',
    },
    {
      name: 'a service operation in progress',
      mcp: { status_reason: 'blocked_by_service_operation', binding_mode: 'receiver' },
      badge: 'Waiting',
      message: 'Opening the receiver case automatically waits for the current service operation to finish.',
      source: 'Waiting for a case',
      binding: 'Follows receiver automatically',
    },
    {
      name: 'an active receiver case MCP does not serve yet',
      mcp: { binding_mode: 'manual', active_requests: 1, active_agent_runs: 0 },
      serviceCase: 'live',
      badge: 'Waiting',
      message: 'The receiver case is open, but MCP is not ready yet. Check the Connect AI tab for configuration details.',
      source: 'live',
      binding: 'Uses a manually opened case',
      activity: '1 active MCP request · 0 running AI workers',
    },
    {
      name: 'no active data source',
      mcp: {},
      badge: 'Waiting',
      message: 'MCP has no data source yet. Open the receiver case when findings become available.',
      source: 'Waiting for a case',
      binding: 'Uses the current case',
    },
  ])('shows $name', async ({ mcp, serviceCase, badge, message, role, source, binding, activity }) => {
    serveReceiver(tlsReceiver());
    renderReceiverPanel({
      mcpInfo: mcp ? { ...mcpBase, ...mcp } as MCPInfo : undefined,
      activeServiceCaseName: serviceCase,
    });

    const section = await screen.findByRole('region', { name: 'Receiver and AI access' });
    const valueOf = (label: string) => within(section).getByText(label).parentElement?.nextElementSibling?.textContent;
    expect({
      badge: badges(section),
      message: textOf(message, section).tagName,
      role: textOf(message, section).closest('[role]')?.getAttribute('role'),
      destination: valueOf('Receiver destination'),
      serviceCase: valueOf('Current case'),
      source: valueOf('MCP data source'),
      binding: textOf(binding, section).tagName,
      activity: activity ? textOf(activity, section).tagName : undefined,
    }).toEqual({
      badge: [badge],
      message: 'P',
      role: role ?? 'status',
      destination: 'live',
      serviceCase: serviceCase ?? 'No case open',
      source,
      binding: 'P',
      activity: activity ? 'P' : undefined,
    });
  });
});

// While MCP serves the receiver's case, waits for the first scan or is not
// known yet, nothing needs attention: the start page's connection cards say
// what the state is, and the panel shows no section for it.
describe('NetworkIngestPanel data path status that needs no attention', () => {
  it.each([
    { name: 'no MCP status yet', mcp: undefined },
    {
      name: 'MCP ready on the receiver case',
      mcp: { available: true, active_case: ' LIVE ', binding_mode: 'receiver', active_requests: 2, active_agent_runs: 1 },
      serviceCase: 'live',
    },
    { name: 'the first scan still to come', mcp: { status_reason: 'waiting_for_first_batch', binding_mode: 'receiver' } },
  ])('shows no section for $name', async ({ mcp, serviceCase }) => {
    serveReceiver(tlsReceiver());
    renderReceiverPanel({
      mcpInfo: mcp ? { ...mcpBase, ...mcp } as MCPInfo : undefined,
      activeServiceCaseName: serviceCase,
    });

    await screen.findByText('Send THOR scans to this receiver');
    await screen.findByRole('region', { name: 'live' });
    expect(screen.queryByRole('region', { name: 'Receiver and AI access' })).toBeNull();
  });
});

describe('NetworkIngestPanel received case', () => {
  it('summarizes an open receive session', async () => {
    serveReceiver(tlsReceiver({}, {
      active_connections: 2,
      health: 'degraded',
      coverage: 'count_mismatch',
      records: 900,
      materialized_records: 900,
      bytes: 1536 * 1024,
      rejected: 3,
      diagnostics: 5,
      denied_connections: 1,
      transport_errors: 1,
      identified_scans: 2,
      reported_complete_scans: 1,
      population_eligible_scans: 1,
      last_received_at: new Date().toISOString(),
      sources: [{ hostname: 'HOST-C' }, { hostname: 'host-a' }],
      scans: [
        receivedScan('scan-a', 'HOST-A', { finish_observed: true, population_eligible: true }),
        receivedScan('scan-b', 'HOST-B', { connected: true, first_received_at: '2026-08-24T13:00:00.000Z' }),
      ],
    }));
    renderReceiverPanel();

    const card = await screen.findByRole('region', { name: 'live' });
    expect({
      badges: badges(card).slice(0, 2),
      records: tile('Records available', card),
      bytes: tile('Data received', card),
      hosts: tile('Hosts', card),
      scans: tile('Scans', card),
      complete: tile('Scans complete', card),
      status: badges(within(card).getByLabelText('Receiver data status')),
    }).toEqual({
      badges: ['2 senders connected', '1 / 2 scans complete'],
      records: ['900', '900 received · all available'],
      bytes: ['1.5 MiB'],
      hosts: ['4'],
      scans: ['2'],
      complete: ['1 / 2'],
      status: ['Reported totals do not match', 'Some records need attention'],
    });
    expect(textOf('Live status, received scans, and case controls.', card)).toBeTruthy();
    expect(textOf('Last record received just now', card)).toBeTruthy();
    expect(textOf('5 received records need attention.', card)).toBeTruthy();
    expect(textOf('2 network connections were refused or ended with a transport error. Received-record coverage is reported separately.', card)).toBeTruthy();
    expect(button('Stop receiving and seal case live').disabled).toBe(true);
    expect(button('Inspect received case live').textContent).toBe('Inspect findings');
    expect(button('Inspect received case live').disabled).toBe(false);

    const table = within(card).getByRole('table');
    expect(within(table).getAllByRole('row').slice(1).map((row) => (
      [...row.querySelectorAll('td')].map((cell) => cell.textContent)
    ))).toEqual([
      ['', 'HOST-Ascan-a', expect.stringContaining('First record received'), '—', '—', '—', '2', '—', 'Complete', '', ''],
      ['', 'HOST-Bscan-b', expect.stringContaining('First record received'), '—', '—', '—', '2', '—', 'Receiving', '', ''],
    ]);
    expect(textOf('2 scans', card)).toBeTruthy();
    expect(button('Delete scan scan-a from HOST-A').disabled).toBe(false);
    expect(button('Delete scan scan-b from HOST-B').disabled).toBe(true);
  });

  it('groups the record, data, host and scan counts as the receiver summary', async () => {
    serveReceiver(tlsReceiver({}, {
      records: 900,
      materialized_records: 900,
      bytes: 1536 * 1024,
      identified_scans: 2,
      reported_complete_scans: 1,
      scans: [
        receivedScan('scan-a', 'HOST-A', { finish_observed: true, population_eligible: true }),
        receivedScan('scan-b', 'HOST-B'),
      ],
    }));
    renderReceiverPanel();

    const card = await screen.findByRole('region', { name: 'live' });
    const summary = within(card).getByLabelText('Receiver summary');
    expect([...summary.children].map((metric) => metric.firstElementChild?.textContent)).toEqual([
      'Records available', 'Data received', 'Hosts', 'Scans', 'Scans complete',
    ]);
    expect({
      records: tile('Records available', summary),
      bytes: tile('Data received', summary),
      hosts: tile('Hosts', summary),
      scans: tile('Scans', summary),
      complete: tile('Scans complete', summary),
    }).toEqual({
      records: ['900', '900 received · all available'],
      bytes: ['1.5 MiB'],
      hosts: ['2'],
      scans: ['2'],
      complete: ['1 / 2'],
    });
  });

  it.each([
    {
      name: 'one record and one refused connection',
      session: { records: 1, materialized_records: 1, rejected: 1, diagnostics: 0, denied_connections: 1 },
      records: ['1', '1 received · all available'],
      notes: ['1 received record needs attention.', '1 network connection was refused or ended with a transport error. Received-record coverage is reported separately.'],
    },
    {
      name: 'records still being prepared',
      session: { records: 120, materialized_records: 80 },
      records: ['80', '120 received · 40 processing'],
      notes: [],
    },
    {
      name: 'no record counts',
      session: { records: undefined, materialized_records: undefined, rejected: undefined, diagnostics: undefined, bytes: undefined },
      records: ['—', 'Received: —'],
      notes: [],
    },
  ])('shows the record counts for $name', async ({ session, records, notes }) => {
    serveReceiver(tlsReceiver({}, session));
    renderReceiverPanel();

    const card = await screen.findByRole('region', { name: 'live' });
    expect(tile('Records available', card)).toEqual(records);
    expect(notes.map((note) => textOf(note, card).tagName)).toEqual(notes.map(() => 'P'));
    expect(within(card).queryAllByText(/ attention\.$|transport error\./).length).toBe(notes.length);
  });

  it.each([
    {
      name: 'an open receiver without a sender',
      session: {},
      badge: 'Receiver ready',
      finalize: 'Stop receiving and seal case',
      caption: 'Live status, received scans, and case controls.',
      shown: [],
      removable: true,
    },
    {
      name: 'a case being sealed',
      session: { lifecycle: 'finalizing' },
      badge: 'Sealing case',
      caption: 'Live status, received scans, and case controls.',
      shown: ['THOR Lens is stopping this receive session and sealing the case.'],
      removable: false,
    },
    {
      name: 'a sealed complete case',
      session: { lifecycle: 'published', completeness: 'reported_complete', coverage: 'count_consistent', health: 'healthy' },
      badge: 'Case sealed',
      caption: 'Final reception status and received scans.',
      shown: [
        'This receiver is stopped. These are the collection settings used for the sealed case.',
        'This receiver is stopped. Restart it before using one of these commands.',
      ],
      hidden: ['Case sealed with the received data. Completeness is not confirmed; missing findings are not negative evidence.'],
      removable: false,
    },
    {
      name: 'a sealed partial case',
      session: { lifecycle: 'published', completeness: 'reported_complete', coverage: 'count_consistent', health: 'degraded' },
      badge: 'Case sealed',
      caption: 'Final reception status and received scans.',
      shown: ['Case sealed with the received data. Completeness is not confirmed; missing findings are not negative evidence.'],
      removable: false,
    },
    {
      name: 'a failed seal',
      session: { lifecycle: 'finalization_failed', error: 'disk full' },
      badge: 'Sealing failed',
      finalize: 'Try sealing again',
      caption: 'Live status, received scans, and case controls.',
      shown: ['THOR Lens could not seal the case. The received data is still stored. disk full'],
      removable: false,
    },
    {
      name: 'a failed seal without a message',
      session: { lifecycle: 'finalization_failed' },
      badge: 'Sealing failed',
      finalize: 'Try sealing again',
      caption: 'Live status, received scans, and case controls.',
      shown: ['THOR Lens could not seal the case. The received data is still stored.'],
      removable: false,
    },
    {
      name: 'a receiver that stopped receiving',
      session: { lifecycle: 'receive_failed', error: 'disk full' },
      badge: 'Receiving stopped',
      caption: 'Live status, received scans, and case controls.',
      shown: ['Receiving stopped for all senders because THOR Lens could not store or verify received data: disk full. The data stored up to the last checkpoint is kept. Fix the cause, for example free disk space, and restart THOR Lens to continue this case from that checkpoint.'],
      removable: false,
    },
  ])('shows $name', async ({ session, badge, finalize, caption, shown, hidden, removable }) => {
    serveReceiver(tlsReceiver({}, { ...session, scans: [receivedScan('scan-a', 'HOST-A')] }));
    renderReceiverPanel();

    const card = await screen.findByRole('region', { name: 'live' });
    expect({
      badge: badges(card)[0],
      finalize: screen.queryByRole('button', { name: /seal/i })?.textContent,
      caption: textOf(caption, card).tagName,
      shown: shown.map((text) => hasText(text)),
      hidden: (hidden ?? []).map((text) => hasText(text)),
      removable: !button('Delete scan scan-a from HOST-A').disabled,
    }).toEqual({
      badge,
      finalize,
      caption: 'P',
      shown: shown.map(() => true),
      hidden: (hidden ?? []).map(() => false),
      removable,
    });
    if (finalize) {
      expect(button(`${finalize} live`).disabled).toBe(false);
    }
  });

  // An open receiver that has received nothing says so in one line: there
  // is no case to inspect or seal, and no figures or checks to show yet.
  it('says in one line that nothing was received yet', async () => {
    serveReceiver(tlsReceiver({}, { records: 0, materialized_records: 0, scans: [] }));
    renderReceiverPanel();

    expect(await screen.findByText('No scans received yet')).toBeTruthy();
    expect(textOf('Scans arrive in case live and appear here.')).toBeTruthy();
    expect(screen.queryByRole('region', { name: 'live' })).toBeNull();
    expect(screen.queryByRole('button', { name: 'Stop receiving and seal case live' })).toBeNull();
    expect(screen.queryByText(/Coverage could not be verified/i)).toBeNull();
  });

  // A rejected frame is something to look at, also without a record.
  it('shows the received case once a frame was rejected', async () => {
    serveReceiver(tlsReceiver({}, { records: 0, materialized_records: 0, scans: [], rejected: 1, diagnostics: 1 }));
    renderReceiverPanel();

    await screen.findByRole('region', { name: 'live' });
    expect(button('Stop receiving and seal case live').disabled).toBe(true);
    expect(screen.queryByText('No scans received yet')).toBeNull();
  });

  it.each([
    {
      name: 'the active receiver case',
      serviceCase: ' LIVE ',
      session: {},
      label: 'Return to active analysis for live',
      text: 'Return to analysis',
      enabled: true,
    },
    {
      name: 'another open case',
      serviceCase: 'other',
      session: {},
      label: 'Inspect received case live',
      text: 'Another case is open',
      enabled: false,
    },
    {
      name: 'a case without processed records',
      session: { materialized_records: 0 },
      label: 'Inspect received case live',
      text: 'Inspect findings',
      enabled: false,
    },
    {
      name: 'a sealed case',
      session: { lifecycle: 'published', materialized_records: 0 },
      label: 'Open received case live',
      text: 'Open case',
      enabled: true,
    },
  ])('offers to open $name', async ({ serviceCase, session, label, text, enabled }) => {
    serveReceiver(tlsReceiver({}, session));
    const { onOpenCase } = renderReceiverPanel({ activeServiceCaseName: serviceCase });

    await screen.findByRole('region', { name: 'live' });
    const open = button(label);
    expect({ text: open.textContent, enabled: !open.disabled }).toEqual({ text, enabled });
    if (enabled) {
      fireEvent.click(open);
      await waitFor(() => expect(onOpenCase).toHaveBeenCalledWith('live'));
    }
  });

  it('shows why the received case could not be opened', async () => {
    serveReceiver(tlsReceiver());
    renderReceiverPanel({ onOpenCase: async () => { throw new Error('case is locked'); } });

    fireEvent.click(await screen.findByRole('button', { name: 'Inspect received case live' }));
    expect((await screen.findByText('case is locked')).closest('[role="alert"]')).toBeTruthy();
    expect(button('Inspect received case live').disabled).toBe(false);
  });

  it('keeps the last known status when a refresh fails', async () => {
    const server = serveReceiver(tlsReceiver({}, { coverage: 'unknown', health: 'healthy' }));
    renderReceiverPanel();

    const card = await screen.findByRole('region', { name: 'live' });
    expect(badges(within(card).getByLabelText('Receiver data status'))).toEqual([
      'Coverage could not be verified',
      'No receiver errors',
    ]);
    server.state = json({ error: 'receiver unavailable' }, 503, 'Service Unavailable');
    fireEvent.click(button('Refresh received-case status'));

    const outOfDate = await screen.findByText(/^Updates could not be refreshed\./);
    expect(outOfDate.closest('[role]')?.getAttribute('role')).toBe('status');
    expect(outOfDate.textContent).toMatch(
      /^Updates could not be refreshed\. The information below is last known from .+\. API error: 503 Service Unavailable: receiver unavailable$/,
    );
    expect(badges(within(card).getByLabelText('Receiver data status'))).toEqual([
      'Last known: Coverage could not be verified',
      'Last known: No receiver errors',
    ]);
  });

  it.each([
    { coverage: 'count_consistent', health: 'failed', labels: ['Reported totals match received records', 'THOR Lens receiver error'] },
    { coverage: 'count_mismatch', health: 'unknown', labels: ['Reported totals do not match', 'Receiver health unavailable'] },
  ])('labels coverage $coverage and health $health', async ({ coverage, health, labels }) => {
    serveReceiver(tlsReceiver({}, { coverage, health }));
    renderReceiverPanel();

    const card = await screen.findByRole('region', { name: 'live' });
    expect(badges(within(card).getByLabelText('Receiver data status'))).toEqual(labels);
  });
});

describe('NetworkIngestPanel copy feedback', () => {
  function stubClipboard(writeText: (value: string) => Promise<void>) {
    const write = vi.fn(writeText);
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: write } });
    return write;
  }

  it('copies the sender command and announces it', async () => {
    const write = stubClipboard(async () => {});
    serveReceiver(tlsReceiver());
    renderReceiverPanel({ section: 'setup' });

    const copy = await screen.findByRole('button', { name: 'Copy Linux THOR sender command' });
    expect(copy.querySelector('.tabler-icon-copy')).toBeTruthy();
    fireEvent.click(copy);
    await screen.findByText('THOR command copied.');
    expect(write).toHaveBeenCalledWith('sudo ./thor-linux-64 --remote-log lens.example:9443:JSON:TCPTLS');
    expect(copy.querySelector('.tabler-icon-check')).toBeTruthy();
    expect(button('Copy THOR sender target').querySelector('.tabler-icon-copy')).toBeTruthy();
    expect(hasText('The command could not be copied automatically. Select and copy it manually.')).toBe(false);
  });

  it('copies the receiver address and announces it', async () => {
    const write = stubClipboard(async () => {});
    serveReceiver(tlsReceiver());
    renderReceiverPanel({ section: 'setup' });

    const copy = await screen.findByRole('button', { name: 'Copy THOR sender target' });
    fireEvent.click(copy);
    await screen.findByText('Receiver address copied.');
    expect(write).toHaveBeenCalledWith('tls://lens.example:9443');
    expect(copy.querySelector('.tabler-icon-check')).toBeTruthy();
    expect(button('Copy Linux THOR sender command').querySelector('.tabler-icon-copy')).toBeTruthy();
  });

  it.each([
    {
      target: 'Copy Linux THOR sender command',
      message: 'The command could not be copied automatically. Select and copy it manually.',
      other: 'The address could not be copied automatically. Select and copy it manually.',
    },
    {
      target: 'Copy THOR sender target',
      message: 'The address could not be copied automatically. Select and copy it manually.',
      other: 'The command could not be copied automatically. Select and copy it manually.',
    },
  ])('says when $target fails', async ({ target, message, other }) => {
    stubClipboard(async () => { throw new Error('denied'); });
    serveReceiver(tlsReceiver());
    renderReceiverPanel({ section: 'setup' });

    const copy = await screen.findByRole('button', { name: target });
    fireEvent.click(copy);
    expect((await screen.findByText(message)).getAttribute('role')).toBe('alert');
    expect(hasText(other)).toBe(false);
    expect(copy.querySelector('.tabler-icon-copy')).toBeTruthy();
    expect(hasText('THOR command copied.') || hasText('Receiver address copied.')).toBe(false);
  });
});

describe('NetworkIngestPanel scan removal', () => {
  function removalSession(session: Record<string, unknown> = {}) {
    return tlsReceiver({}, {
      scans: [
        receivedScan('scan-a', 'HOST-A', { records: 7 }),
        receivedScan('scan-b', 'HOST-A', { finish_observed: true, first_received_at: '2026-08-24T13:00:00.000Z' }),
        receivedScan('scan-c', 'HOST-B', { active_connections: 1, first_received_at: '2026-08-24T14:00:00.000Z' }),
        receivedScan('', 'HOST-C', { scan_id: 'no-ref', first_received_at: '2026-08-24T15:00:00.000Z' }),
      ],
      ...session,
    });
  }

  function removalDialog(): HTMLElement {
    return screen.getByRole('dialog', { name: 'Delete received scan?' });
  }

  function removeButton(dialog: HTMLElement, name = 'Delete scan'): HTMLButtonElement {
    return within(dialog).getByRole('button', { name }) as HTMLButtonElement;
  }

  it('offers removal only of a disconnected scan with a reference', async () => {
    serveReceiver(removalSession());
    renderReceiverPanel();

    await screen.findByRole('region', { name: 'live' });
    expect([
      'Delete scan scan-a from HOST-A',
      'Delete scan scan-b from HOST-A',
      'Delete scan scan-c from HOST-B',
      'Delete scan no-ref from HOST-C',
    ].map((name) => !button(name).disabled)).toEqual([true, true, false, false]);
  });

  it('checks and removes an incomplete scan', async () => {
    let releasePreview = () => {};
    const server = serveReceiver(removalSession());
    server.preview = (scanRef) => new Promise((resolve) => {
      releasePreview = () => resolve({
        scan: { scan_ref: scanRef, hostname: 'HOST-A', scan_id: 'scan-a', records: 7 },
        removable: true,
        affected_events: 9,
        confirmation_token: 'token-a',
      });
    });
    const { onCasesChanged } = renderReceiverPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Delete scan scan-a from HOST-A' }));
    const dialog = removalDialog();
    expect(textOf('Checking whether this scan can be deleted…', dialog).closest('[role]')?.getAttribute('role')).toBe('status');
    expect(within(dialog).getByText('Events to delete').nextElementSibling?.textContent).toBe('7');
    expect(removeButton(dialog).disabled).toBe(true);
    await waitFor(() => expect(server.sent('POST', '/api/ingest/scans/scan-a/removal-preview')).toHaveLength(1));
    releasePreview();

    await within(dialog).findByText('This permanently deletes the scan and all of its received events from this network case. This action cannot be undone.');
    expect(textOf('Use this only for an abandoned or accidental scan. Other scans can continue receiving data while THOR Lens rebuilds the case without this scan.', dialog)).toBeTruthy();
    expect(within(dialog).getByText('Events to delete').nextElementSibling?.textContent).toBe('9');
    expect(textOf('HOST-A', dialog)).toBeTruthy();
    const gets = server.sent('GET', '/api/ingest').length;
    onCasesChanged.mockClear();
    fireEvent.click(removeButton(dialog));

    await screen.findByText('Deleted scan scan-a from HOST-A.');
    expect(server.sent('DELETE', '/api/ingest/scans/scan-a').map((request) => request.ifMatch)).toEqual(['"token-a"']);
    expect(screen.queryByRole('dialog', { name: 'Delete received scan?' })).toBeNull();
    expect(onCasesChanged).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(server.sent('GET', '/api/ingest').length).toBe(gets + 1));
  });

  it('warns before removing a complete scan', async () => {
    const server = serveReceiver(removalSession());
    server.preview = (scanRef) => ({
      scan: { scan_ref: scanRef, hostname: 'HOST-A', scan_id: 'scan-b', finish_observed: true },
      removable: true,
      affected_events: 2,
      confirmation_token: 'token-b',
    });
    renderReceiverPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Delete scan scan-b from HOST-A' }));
    const dialog = removalDialog();
    await within(dialog).findByText('THOR reported this scan complete. Continuing permanently deletes a complete evidence source and all of its received events from this network case. This action cannot be undone.');
    fireEvent.click(removeButton(dialog, 'Delete complete scan'));
    await screen.findByText('Deleted scan scan-b from HOST-A.');
    expect(server.sent('DELETE', '/api/ingest/scans/scan-b').map((request) => request.ifMatch)).toEqual(['"token-b"']);
  });

  it.each([
    {
      name: 'a scan the server refuses to remove',
      preview: { removable: false, blocking_reason: 'The scan is still referenced.', annotation_references: 2 },
      shown: 'The scan is still referenced.',
      role: 'status',
    },
    {
      name: 'a refusal without a reason',
      preview: { removable: false, annotation_references: 1 },
      shown: 'This scan cannot be deleted.',
      role: 'status',
    },
    {
      name: 'a removable scan without a confirmation token',
      preview: { removable: true, affected_events: 2 },
      shown: 'The server did not provide a confirmation token for this deletion. Refresh the preview and try again.',
      role: 'alert',
    },
  ])('does not remove $name', async ({ preview, shown, role }) => {
    const server = serveReceiver(removalSession());
    server.preview = (scanRef) => ({ scan: { scan_ref: scanRef, hostname: 'HOST-A', scan_id: 'scan-a' }, ...preview });
    renderReceiverPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Delete scan scan-a from HOST-A' }));
    const dialog = removalDialog();
    const message = await within(dialog).findByText((_, element) => element?.textContent === shown
      && ![...(element?.children ?? [])].some((child) => child.textContent === shown));
    // The reason is a status message; a missing token is an error.
    expect(message.closest('[role]')?.getAttribute('role')).toBe(role);
    expect(removeButton(dialog).disabled).toBe(true);
  });

  it('shows why the removal check or the removal failed', async () => {
    const server = serveReceiver(removalSession());
    server.preview = () => json({ error: 'scan is busy' }, 409, 'Conflict');
    renderReceiverPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Delete scan scan-a from HOST-A' }));
    expect((await within(removalDialog()).findByText('API error: 409 Conflict: scan is busy')).closest('[role="alert"]')).toBeTruthy();
    expect(removeButton(removalDialog()).disabled).toBe(true);
    fireEvent.click(within(removalDialog()).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('dialog', { name: 'Delete received scan?' })).toBeNull();

    server.preview = (scanRef) => ({
      scan: { scan_ref: scanRef, hostname: 'HOST-A', scan_id: 'scan-a' },
      removable: true,
      affected_events: 2,
      confirmation_token: 'token-a',
    });
    server.remove = () => json({ error: 'confirmation expired' }, 412, 'Precondition Failed');
    fireEvent.click(button('Delete scan scan-a from HOST-A'));
    await waitFor(() => expect(removeButton(removalDialog()).disabled).toBe(false));
    expect(hasText('API error: 409 Conflict: scan is busy')).toBe(false);
    fireEvent.click(removeButton(removalDialog()));
    expect((await within(removalDialog()).findByText('API error: 412 Precondition Failed: confirmation expired')).closest('[role="alert"]')).toBeTruthy();
    expect(hasText('Deleted scan scan-a from HOST-A.')).toBe(false);
  });

  it('ignores the check of a scan whose dialog was closed', async () => {
    const releases = new Map<string, () => void>();
    const server = serveReceiver(removalSession());
    server.preview = (scanRef) => new Promise((resolve) => {
      releases.set(scanRef, () => resolve({
        scan: { scan_ref: scanRef, hostname: 'HOST-A', scan_id: scanRef, finish_observed: scanRef === 'scan-b' },
        removable: true,
        affected_events: scanRef === 'scan-a' ? 7 : 3,
        confirmation_token: `token-${scanRef}`,
      }));
    });
    renderReceiverPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Delete scan scan-a from HOST-A' }));
    fireEvent.click(within(removalDialog()).getByRole('button', { name: 'Cancel' }));
    fireEvent.click(button('Delete scan scan-b from HOST-A'));
    await waitFor(() => expect(releases.size).toBe(2));
    releases.get('scan-a')!();
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect({
      checking: hasText('Checking whether this scan can be deleted…'),
      scan: within(removalDialog()).queryByText('scan-a') === null,
      events: within(removalDialog()).getByText('Events to delete').nextElementSibling?.textContent,
    }).toEqual({ checking: true, scan: true, events: '2' });
    releases.get('scan-b')!();

    await within(removalDialog()).findByText('THOR reported this scan complete. Continuing permanently deletes a complete evidence source and all of its received events from this network case. This action cannot be undone.');
    expect(within(removalDialog()).getByText('Events to delete').nextElementSibling?.textContent).toBe('3');
    fireEvent.click(removeButton(removalDialog(), 'Delete complete scan'));
    await screen.findByText('Deleted scan scan-b from HOST-A.');
    expect(server.requests.filter((request) => request.method === 'DELETE').map((request) => request.ifMatch)).toEqual(['"token-scan-b"']);
  });
});

describe('NetworkIngestPanel seal review', () => {
  // An open session on HOST-A: a failed attempt and a later successful scan.
  function sealSession(session: Record<string, unknown> = {}, scans: unknown[] = []) {
    return tlsReceiver({}, {
      completeness: 'partial_unknown',
      coverage: 'count_consistent',
      health: 'healthy',
      records: 9,
      materialized_records: 9,
      identified_scans: 2 + scans.length,
      reported_complete_scans: 1,
      population_eligible_scans: 1,
      unidentified_records: 0,
      scans: [
        receivedScan('attempt-a', 'HOST-A', { last_error_message: 'connection reset' }),
        receivedScan('retry-a', 'HOST-A', {
          records: 5,
          finish_observed: true,
          population_eligible: true,
          first_received_at: '2026-08-24T13:00:00.000Z',
        }),
        ...scans,
      ],
      ...session,
    });
  }

  function sealDialog(): HTMLElement {
    return screen.getByRole('dialog', { name: 'Review scan attempts before sealing' });
  }

  function attemptCheckbox(scanID: string, hostname = 'HOST-A'): HTMLInputElement {
    return within(sealDialog()).getByRole('checkbox', {
      name: `Delete scan attempt ${scanID} from ${hostname} before sealing`,
    }) as HTMLInputElement;
  }

  function previewPaths(server: FakeReceiver): string[] {
    return server.requests
      .filter((request) => request.path.endsWith('/removal-preview'))
      .map((request) => request.path);
  }

  async function openReview() {
    fireEvent.click(await screen.findByRole('button', { name: 'Stop receiving and seal case live' }));
    const dialog = sealDialog();
    await waitFor(() => expect(hasText('Checking whether it can be deleted…')).toBe(false));
    return dialog;
  }

  function completenessNotes(dialog: HTMLElement): string[] {
    const heading = within(dialog).queryByText('Additional completeness notes');
    return heading
      ? [...heading.parentElement!.querySelectorAll('li')].map((item) => item.textContent ?? '')
      : [];
  }

  // What every seal dialog says sealing does, and the hosts it names.
  const SEAL_EFFECT = 'Receiving stops for every sender. Sealing closes the network receiver of '
    + 'this THOR Lens service, and this case accepts no more data. To receive again, restart '
    + 'THOR Lens; it then receives into a new case.';

  function receivedHosts(dialog: HTMLElement): string[] {
    return within(within(dialog).getByRole('list', { name: 'Hosts received' }))
      .getAllByRole('listitem')
      .map((item) => item.textContent ?? '');
  }

  it('asks before sealing a complete, consistent and healthy session', async () => {
    const complete = { finish_observed: true, population_eligible: true };
    const server = serveReceiver(tlsReceiver({}, {
      completeness: 'reported_complete',
      coverage: 'count_consistent',
      health: 'healthy',
      identified_scans: 3,
      reported_complete_scans: 3,
      population_eligible_scans: 3,
      scans: [
        receivedScan('scan-b', 'HOST-B', complete),
        receivedScan('scan-a', 'HOST-A', complete),
        receivedScan('retry-a', 'HOST-A', complete),
      ],
    }));
    renderReceiverPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Stop receiving and seal case live' }));
    let dialog = screen.getByRole('dialog', { name: 'Stop receiving and seal this case?' });
    expect({
      description: within(dialog).getByText(/^Every scan reported/).id,
      effect: textOf(SEAL_EFFECT, dialog).id,
      count: within(dialog).getByText('Received from 2 hosts').tagName,
      hosts: receivedHosts(dialog),
      buttons: within(dialog).getAllByRole('button').map((element) => element.textContent),
    }).toEqual({
      description: 'network-finalize-description',
      effect: 'network-finalize-effects',
      count: 'P',
      hosts: ['HOST-A · 2 scans', 'HOST-B · 1 scan'],
      buttons: ['', 'Keep receiving', 'Stop receiving and seal'],
    });
    expect(textOf('Every scan reported that it finished, the reported totals match the records '
      + 'received, and the receiver recorded no errors.', dialog)).toBeTruthy();

    // Nothing is sent until the seal is confirmed.
    fireEvent.click(within(dialog).getByRole('button', { name: 'Keep receiving' }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(server.sent('POST', '/api/ingest/finalize')).toEqual([]);

    fireEvent.click(button('Stop receiving and seal case live'));
    dialog = screen.getByRole('dialog', { name: 'Stop receiving and seal this case?' });
    fireEvent.click(within(dialog).getByRole('button', { name: 'Stop receiving and seal' }));
    await screen.findByText('Sealing requested. THOR Lens is stopping receipt and sealing the case.');
    expect(server.sent('POST', '/api/ingest/finalize').map((request) => request.body)).toEqual([
      { allow_partial: false },
    ]);
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(previewPaths(server)).toEqual([]);
  });

  it('says in the review too that receipt stops, and names every host received', async () => {
    serveReceiver(sealSession({ identified_scans: 4 }, [
      receivedScan('scan-b', 'HOST-B', { finish_observed: true, population_eligible: true }),
      receivedScan('scan-x', '', { records: 1 }),
    ]));
    renderReceiverPanel();

    const dialog = await openReview();
    expect({
      effect: textOf(SEAL_EFFECT, dialog).id,
      count: within(dialog).getByText('Received from 2 hosts').tagName,
      hosts: receivedHosts(dialog),
    }).toEqual({
      effect: 'network-finalize-effects',
      count: 'P',
      hosts: ['HOST-A · 2 scans', 'HOST-B · 1 scan', 'Unknown host · 1 scan'],
    });
  });

  it.each([
    { name: 'completion is not reported', session: { completeness: 'partial_unknown' } },
    { name: 'the totals do not match', session: { coverage: 'count_mismatch' } },
    { name: 'records need attention', session: { health: 'degraded' } },
    { name: 'a scan is not population eligible', session: { identified_scans: 2 } },
  ])('reviews the scans before sealing when $name', async ({ session }) => {
    const server = serveReceiver(tlsReceiver({}, {
      completeness: 'reported_complete',
      coverage: 'count_consistent',
      health: 'healthy',
      identified_scans: 1,
      reported_complete_scans: 1,
      population_eligible_scans: 1,
      scans: [receivedScan('scan-a', 'HOST-A', { finish_observed: true, population_eligible: true })],
      ...session,
    }));
    renderReceiverPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Stop receiving and seal case live' }));
    expect(sealDialog()).toBeTruthy();
    expect(server.sent('POST', '/api/ingest/finalize')).toEqual([]);
  });

  it('reviews a failed attempt of a covered host and removes it before sealing', async () => {
    const server = serveReceiver(sealSession());
    renderReceiverPanel();

    const dialog = await openReview();
    expect(textOf('Sealing stops this receive session from accepting more data. Findings already received remain valid and available. A scan attempt without a completion marker only means that more evidence might have arrived from that attempt.', dialog)).toBeTruthy();
    expect(textOf('Every observed host has a successful completed scan.', dialog)).toBeTruthy();
    expect(textOf('1 earlier or failed scan attempt remains. Keep them as context, or delete the safe cleanup candidates below.', dialog)).toBeTruthy();
    expect({
      covered: tile('Observed hosts covered', dialog),
      successful: tile('Successful scan attempts', dialog),
      review: tile('Attempts needing review', dialog),
      badges: badges(dialog),
      notes: completenessNotes(dialog),
    }).toEqual({
      covered: ['1 / 1'],
      successful: ['1'],
      review: ['1'],
      badges: ['Host covered', 'Error'],
      notes: [],
    });
    expect(textOf('Cleanup is offered only when the same host already has a successful scan.', dialog)).toBeTruthy();
    expect(textOf('2 scan attempts observed', dialog)).toBeTruthy();
    expect(textOf('connection reset', dialog)).toBeTruthy();
    expect(textOf('Later successful scan: retry-a', dialog)).toBeTruthy();
    expect(textOf('Deletion check passed · 2 events affected · no analyst annotation references', dialog)).toBeTruthy();
    expect(previewPaths(server)).toEqual(['/api/ingest/scans/attempt-a/removal-preview']);
    const remove = within(dialog).getByRole('button', { name: 'Delete 0 and seal' }) as HTMLButtonElement;
    expect(remove.disabled).toBe(true);

    fireEvent.click(within(dialog).getByRole('button', { name: 'Select cleanup candidates' }));
    expect(attemptCheckbox('attempt-a').checked).toBe(true);
    expect(textOf('1 selected scan attempt and 2 received events will be permanently deleted before the case is sealed, with the logs stored for them on disk. This cannot be undone. If any safety check has changed, THOR Lens will not perform the cleanup or seal the case.', dialog)).toBeTruthy();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Clear cleanup selection' }));
    expect(attemptCheckbox('attempt-a').checked).toBe(false);
    fireEvent.click(attemptCheckbox('attempt-a'));
    expect(attemptCheckbox('attempt-a').checked).toBe(true);
    expect(within(dialog).getByRole('button', { name: 'Clear cleanup selection' })).toBeTruthy();

    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete 1 and seal' }));
    await screen.findByText('Sealing requested. THOR Lens is stopping receipt and sealing the case.');
    expect(server.sent('POST', '/api/ingest/finalize').map((request) => request.body)).toEqual([
      { allow_partial: false, cleanup_scans: [{ scan_ref: 'attempt-a', confirmation_token: 'token-attempt-a' }] },
    ]);
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('seals as partial when it removes only some of the attempts', async () => {
    const server = serveReceiver(sealSession({}, [
      receivedScan('attempt-b', 'HOST-A', { first_received_at: '2026-08-24T12:30:00.000Z' }),
    ]));
    renderReceiverPanel();

    const dialog = await openReview();
    fireEvent.click(attemptCheckbox('attempt-b'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete 1 and seal' }));
    await screen.findByText('Sealing requested. THOR Lens is stopping receipt and sealing the case.');
    expect(server.sent('POST', '/api/ingest/finalize').map((request) => request.body)).toEqual([
      { allow_partial: true, cleanup_scans: [{ scan_ref: 'attempt-b', confirmation_token: 'token-attempt-b' }] },
    ]);
  });

  it('keeps the attempts and seals a partial case', async () => {
    const server = serveReceiver(sealSession());
    renderReceiverPanel();

    const dialog = await openReview();
    fireEvent.click(attemptCheckbox('attempt-a'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Keep attempts and seal' }));
    await screen.findByText('Sealing requested. THOR Lens is stopping receipt and sealing the case.');
    expect(server.sent('POST', '/api/ingest/finalize').map((request) => request.body)).toEqual([
      { allow_partial: true },
    ]);
  });

  it('keeps every attempt of a host without a successful scan', async () => {
    const server = serveReceiver(sealSession({
      coverage: 'count_mismatch',
      health: 'degraded',
    }, [
      receivedScan('attempt-b', 'HOST-B', { first_received_at: '2026-08-24T14:00:00.000Z' }),
    ]));
    renderReceiverPanel();

    const dialog = await openReview();
    expect(textOf('Partial host coverage', dialog)).toBeTruthy();
    expect(textOf('1 of 2 observed hosts have no successful completed scan: HOST-B.', dialog)).toBeTruthy();
    expect({
      covered: tile('Observed hosts covered', dialog),
      successful: tile('Successful scan attempts', dialog),
      review: tile('Attempts needing review', dialog),
      badges: badges(dialog),
      notes: completenessNotes(dialog),
    }).toEqual({
      covered: ['1 / 2'],
      successful: ['1'],
      review: ['2'],
      badges: ['Host covered', 'Error', 'No completed scan', 'Completion not observed'],
      notes: [
        '1 observed host has no successfully completed scan.',
        'THOR-reported totals do not match the records received by THOR Lens.',
        'Some received records need attention.',
        // Sic: the panel says "scan" for any number of scans.
        '2 identified scan are not eligible for clean population statistics.',
      ],
    });
    expect(textOf('1 scan attempt observed', dialog)).toBeTruthy();
    expect(textOf('Deleting it would leave no completed evidence source for this host.', dialog)).toBeTruthy();
    expect(textOf('Keep this attempt: this host has no successful completed scan.', dialog)).toBeTruthy();
    expect(within(dialog).queryByRole('checkbox', { name: /attempt-b/ })).toBeNull();
    expect(previewPaths(server)).toEqual(['/api/ingest/scans/attempt-a/removal-preview']);

    fireEvent.click(within(dialog).getByRole('button', { name: 'Select cleanup candidates' }));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete 1 and seal' }));
    await screen.findByText('Sealing requested. THOR Lens is stopping receipt and sealing the case.');
    expect(server.sent('POST', '/api/ingest/finalize').map((request) => request.body)).toEqual([
      { allow_partial: true, cleanup_scans: [{ scan_ref: 'attempt-a', confirmation_token: 'token-attempt-a' }] },
    ]);
  });

  it('says when host coverage cannot be confirmed', async () => {
    // A scan without a hostname leaves host coverage unknown.
    serveReceiver(sealSession({ coverage: 'unknown', health: 'failed' }, [
      receivedScan('anonymous', '', { first_received_at: '2026-08-24T14:00:00.000Z' }),
    ]));
    renderReceiverPanel();

    const dialog = await openReview();
    expect(within(dialog).getAllByText('Host coverage cannot be confirmed from the received scan metadata.')).toHaveLength(2);
    expect(textOf('Unknown host', dialog)).toBeTruthy();
    expect(completenessNotes(dialog)).toEqual([
      'Host coverage cannot be confirmed from the received scan metadata.',
      'Record coverage could not be verified against THOR-reported totals.',
      'THOR Lens recorded a receiver error.',
      '2 identified scan are not eligible for clean population statistics.',
    ]);
  });

  it.each([
    {
      name: 'an attempt started after the successful scan',
      attempt: { first_received_at: '2026-08-24T14:00:00.000Z' },
      more: [],
      relation: 'Successful scan on the same host: retry-a',
    },
    {
      name: 'an attempt started with the successful scan',
      attempt: { first_received_at: '2026-08-24T13:00:00.000Z' },
      more: [],
      relation: 'Successful scan on the same host: retry-a',
    },
    {
      name: 'an attempt followed by two successful scans',
      attempt: {},
      more: [receivedScan('retry-b', 'HOST-A', { finish_observed: true, population_eligible: true, first_received_at: '2026-08-24T15:00:00.000Z' })],
      relation: 'Later successful scans: retry-a, retry-b',
    },
    {
      name: 'an attempt without a start time',
      attempt: { first_received_at: undefined },
      more: [receivedScan('retry-b', 'HOST-A', { finish_observed: true, population_eligible: true, scan_id: undefined, first_received_at: '2026-08-24T15:00:00.000Z' })],
      relation: 'Successful scans on the same host: retry-a, unknown scan',
    },
  ])('names the successful scans for $name', async ({ attempt, more, relation }) => {
    serveReceiver(tlsReceiver({}, {
      scans: [
        receivedScan('attempt-a', 'HOST-A', attempt),
        receivedScan('retry-a', 'HOST-A', { finish_observed: true, population_eligible: true, first_received_at: '2026-08-24T13:00:00.000Z' }),
        ...more,
      ],
    }));
    renderReceiverPanel();

    const dialog = await openReview();
    expect(textOf(relation, dialog)).toBeTruthy();
  });

  it.each([
    {
      name: 'a refused removal',
      preview: { removable: false, blocking_reason: 'The scan is still referenced.' },
      reason: 'The scan is still referenced.',
      selectable: false,
    },
    {
      name: 'a refusal without a reason',
      preview: { removable: false },
      reason: 'This attempt cannot be deleted.',
      selectable: false,
    },
    {
      name: 'a removal with annotation references',
      preview: { removable: true, affected_events: 4, annotation_references: 3, confirmation_token: 'token-a' },
      reason: 'Deletion check passed · 4 events affected · 3 annotation references',
      selectable: true,
    },
  ])('shows the check of $name', async ({ preview, reason, selectable }) => {
    const server = serveReceiver(sealSession());
    server.preview = (scanRef) => ({ scan: { scan_ref: scanRef }, ...preview });
    renderReceiverPanel();

    const dialog = await openReview();
    expect(textOf(reason, dialog)).toBeTruthy();
    expect(attemptCheckbox('attempt-a').disabled).toBe(!selectable);
    expect(within(dialog).queryByRole('button', { name: 'Select cleanup candidates' }) !== null).toBe(selectable);
  });

  it('says when no cleanup candidate could be checked', async () => {
    const server = serveReceiver(sealSession({}, [
      receivedScan('', 'HOST-A', { scan_id: 'no-ref', first_received_at: '2026-08-24T12:30:00.000Z' }),
    ]));
    server.preview = () => json({ error: 'receiver busy' }, 503, 'Service Unavailable');
    renderReceiverPanel();

    const dialog = await openReview();
    expect(textOf('API error: 503 Service Unavailable: receiver busy', dialog)).toBeTruthy();
    expect(textOf('This attempt has no stable scan reference and cannot be deleted.', dialog)).toBeTruthy();
    expect(textOf('THOR Lens could not check the cleanup candidates. You can keep them and seal, or try again.', dialog)).toBeTruthy();
    expect(attemptCheckbox('attempt-a').disabled).toBe(true);
  });

  it('ignores the checks of a review that was closed and opened again', async () => {
    const releases: Array<() => void> = [];
    const server = serveReceiver(sealSession());
    server.preview = (scanRef) => new Promise((resolve) => {
      const affectedEvents = releases.length === 0 ? 7 : 2;
      releases.push(() => resolve({
        scan: { scan_ref: scanRef },
        removable: true,
        affected_events: affectedEvents,
        confirmation_token: `token-${affectedEvents}`,
      }));
    });
    renderReceiverPanel();

    fireEvent.click(await screen.findByRole('button', { name: 'Stop receiving and seal case live' }));
    fireEvent.click(within(sealDialog()).getByRole('button', { name: 'Keep receiving' }));
    fireEvent.click(button('Stop receiving and seal case live'));
    await waitFor(() => expect(releases).toHaveLength(2));
    releases[0]();
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(textOf('Checking whether it can be deleted…', sealDialog())).toBeTruthy();
    releases[1]();

    expect(await within(sealDialog()).findByText('Deletion check passed · 2 events affected · no analyst annotation references')).toBeTruthy();
    fireEvent.click(within(sealDialog()).getByRole('button', { name: 'Select cleanup candidates' }));
    fireEvent.click(within(sealDialog()).getByRole('button', { name: 'Delete 1 and seal' }));
    await waitFor(() => expect(server.sent('POST', '/api/ingest/finalize')).toHaveLength(1));
    expect(server.sent('POST', '/api/ingest/finalize')[0].body).toEqual({
      allow_partial: false,
      cleanup_scans: [{ scan_ref: 'attempt-a', confirmation_token: 'token-2' }],
    });
  });

  it('keeps the review open when sealing fails, and closes it to keep receiving', async () => {
    const server = serveReceiver(sealSession());
    server.finalize = () => json({ error: 'sealing refused' }, 409, 'Conflict');
    renderReceiverPanel();

    const dialog = await openReview();
    const gets = server.sent('GET', '/api/ingest').length;
    fireEvent.click(within(dialog).getByRole('button', { name: 'Keep attempts and seal' }));
    expect((await within(dialog).findByText('API error: 409 Conflict: sealing refused')).closest('[role="alert"]')).toBeTruthy();
    expect(screen.getAllByText('API error: 409 Conflict: sealing refused')).toHaveLength(2);
    await waitFor(() => expect(server.sent('GET', '/api/ingest').length).toBe(gets + 1));

    fireEvent.click(within(dialog).getByRole('button', { name: 'Keep receiving' }));
    expect(screen.queryByRole('dialog')).toBeNull();
    fireEvent.click(button('Stop receiving and seal case live'));
    await waitFor(() => expect(hasText('Checking whether it can be deleted…')).toBe(false));
    expect(previewPaths(server)).toHaveLength(2);
    expect(hasText('API error: 409 Conflict: sealing refused')).toBe(false);
  });
});

describe('NetworkIngestPanel received scans', () => {
  // A scan time as a cell shows it: the UTC date above the UTC time.
  const shown = (value: string) => `${value.slice(0, 10)}${value.slice(11, 19)} UTC`;

  // A badge's text and the color it is drawn in.
  function coloredBadge(element: Element): [string, string | undefined] {
    const color = /--badge-color:\s*var\(--mantine-color-([a-zA-Z]+)/.exec(element.getAttribute('style') ?? '');
    return [element.textContent ?? '', color?.[1]];
  }

  it('lists each scan oldest first with its times, runtime, module, records, size, status and removal', async () => {
    serveReceiver(tlsReceiver({}, {
      scans: [
        receivedScan('scan-b', 'HOST-B', {
          first_received_at: '2026-08-24T13:00:00.000Z',
          last_received_at: '2026-08-24T13:30:00.000Z',
          startup_observed_at: '2026-08-24T12:59:00.000Z',
          startup_time_basis: 'thor_startup_record_meta_time',
          records: 1200,
          finish_observed: true,
          finish_end_time: '2026-08-24T13:29:00.000Z',
        }),
        receivedScan('scan-c', ' HOST-C ', {
          first_received_at: '2026-08-24T14:00:00.000Z',
          last_received_at: 'not a time',
          last_error_message: 'disk full',
          last_error_at: '2026-08-24T14:05:00.000Z',
        }),
        receivedScan('scan-a', 'HOST-A', {
          connected: true,
          startup_observed_at: '2026-08-24T11:59:00.000Z',
          startup_time_basis: 'log_line_time',
          last_received_at: '2026-08-24T12:04:30.000Z',
          last_module: 'Filescan',
        }),
        receivedScan('', '', { scan_id: '', first_received_at: undefined }),
      ],
      sources: [{ hostname: 'HOST-A', scan_id: 'scan-a', records: 2, bytes: 1.5 * 1024 * 1024 }],
    }));
    renderReceiverPanel();

    const card = await screen.findByRole('region', { name: 'live' });
    // Like the Operations table, the scans are a section named by its title.
    const frame = within(card).getByRole('region', { name: 'Received scans' });
    const table = within(frame).getByRole('table');
    const rows = within(table).getAllByRole('row').slice(1);
    expect({
      title: within(frame).getByText('Received scans').tagName,
      description: within(frame).getByText('Each row is one THOR scan. A host can contribute more than one scan.').tagName,
      count: coloredBadge(within(frame).getByText('4 scans').closest('.mantine-Badge-root')!),
      scrollLabel: frame.querySelectorAll('[aria-label="Received THOR scans"]').length,
      sticky: table.querySelector('thead')?.hasAttribute('data-sticky'),
      headers: within(table).getAllByRole('columnheader').map((header) => header.textContent),
      cells: rows.map((row) => [...row.querySelectorAll('td')].map((cell) => cell.textContent)),
      status: rows.map((row) => coloredBadge(row.querySelector('.mantine-Badge-root')!)),
      times: rows.map((row) => [...row.querySelectorAll('time')].map((time) => [
        time.getAttribute('datetime'),
        time.getAttribute('title'),
      ])),
      removal: rows.map((row) => {
        const action = within(row).getByRole('button', { name: /^Delete scan/ }) as HTMLButtonElement;
        return [action.getAttribute('aria-label'), action.disabled];
      }),
    }).toEqual({
      title: 'P',
      description: 'P',
      count: ['4 scans', 'gray'],
      scrollLabel: 1,
      sticky: true,
      headers: [
        'Details', 'Source host / scan ID', 'Scan started', 'Last received', 'Runtime', 'Module', 'Records', 'Size',
        'Status', 'Log', 'Action',
      ],
      cells: [
        // A connected scan runs: its runtime reaches to its last record, and
        // its module is that of this record.
        [
          '',
          'HOST-Ascan-a',
          `${shown('2026-08-24T11:59:00.000Z')}THOR startup · log line time`,
          // How long ago the last record arrived, above its time of day.
          expect.stringMatching(/^\d+[dhms] ago12:04:30 UTC$/),
          '5m 30sso far',
          'Filescan',
          '2',
          '1.5 MiB',
          'Receiving',
          '',
          '',
        ],
        // THOR's completion record ends the runtime; a finished scan is in no module.
        [
          '',
          'HOST-Bscan-b',
          `${shown('2026-08-24T12:59:00.000Z')}THOR startup record`,
          expect.stringMatching(/^\d+[dhms] ago13:30:00 UTC$/),
          '30m 00s',
          '—',
          '1,200',
          '—',
          'Complete',
          '',
          '',
        ],
        [
          '',
          'HOST-Cscan-c',
          `${shown('2026-08-24T14:00:00.000Z')}First record received`,
          // A time that cannot be read is shown as it was sent.
          'not a time',
          '—',
          '—',
          '2',
          '—',
          'Errordisk full',
          '',
          '',
        ],
        ['', 'Unknown hostScan ID not identified', '—', '—', '—', '—', '2', '—', 'Completion not observed', '', ''],
      ],
      status: [['Receiving', 'blue'], ['Complete', 'green'], ['Error', 'red'], ['Completion not observed', 'gray']],
      times: [
        // The start carries its full time as a title; the last record shows it on hover.
        [
          ['2026-08-24T11:59:00.000Z', formatAbsoluteTime('2026-08-24T11:59:00.000Z')],
          ['2026-08-24T12:04:30.000Z', null],
        ],
        [
          ['2026-08-24T12:59:00.000Z', formatAbsoluteTime('2026-08-24T12:59:00.000Z')],
          ['2026-08-24T13:30:00.000Z', null],
        ],
        [
          ['2026-08-24T14:00:00.000Z', formatAbsoluteTime('2026-08-24T14:00:00.000Z')],
          ['not a time', null],
        ],
        [],
      ],
      removal: [
        ['Delete scan scan-a from HOST-A', true],
        ['Delete scan scan-b from HOST-B', false],
        ['Delete scan scan-c from HOST-C', false],
        ['Delete scan with unknown ID from Unknown host', true],
      ],
    });
  });

  it('says when no scan is identified yet', async () => {
    serveReceiver(tlsReceiver());
    renderReceiverPanel();

    const card = await screen.findByRole('region', { name: 'live' });
    const frame = within(card).getByRole('region', { name: 'Received scans' });
    expect({
      table: within(frame).queryByRole('table'),
      count: within(frame).getByText('0 scans').tagName,
      title: within(frame).getByText('No identified scan yet').tagName,
      caption: within(frame).getByText('Scan rows appear as soon as THOR Lens can identify a hostname and scan ID.').tagName,
    }).toEqual({ table: null, count: 'SPAN', title: 'P', caption: 'P' });
  });
});
