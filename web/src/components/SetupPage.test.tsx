// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import type { ComponentProps } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CaseSummary, ImportJob, MCPInfo, NetworkIngestResponse, ServerAppState } from '../api/types';
import { theme } from '../theme';
import { formatBytes, formatCount } from '../utils/format';
import { SetupPage } from './SetupPage';
import type { OperatingMode } from '../utils/operatingMode';
import { OperatingModeContext } from '../utils/operatingModeContext';

// These tests drive the launcher against a fake server: every fetch goes to a
// route the test defines, and the browser upload runs through a fake
// XMLHttpRequest that the test answers. The two pollers use setInterval, which
// is faked, so a poll runs only when a test advances the clock.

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

interface FakeRequest {
  method: string;
  path: string;
  search: URLSearchParams;
  headers: Headers;
}
type Handler = (request: FakeRequest) => Response | Promise<Response>;

let routes = new Map<string, Handler>();
let requests: FakeRequest[] = [];
let unrouted: string[] = [];

function route(key: string, handler: Handler) {
  routes.set(key, handler);
}

// Answers with each handler in turn and repeats the last one.
function routeSequence(key: string, ...handlers: Handler[]) {
  let call = 0;
  route(key, (request) => handlers[Math.min(call++, handlers.length - 1)](request));
}

function requestsTo(key: string): FakeRequest[] {
  return requests.filter((request) => `${request.method} ${request.path}` === key);
}

function json(body: unknown, status = 200, statusText = 'OK'): Response {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

function apiFailure(status: number, statusText: string, error: string): Response {
  return json({ error }, status, statusText);
}

function abortError(): DOMException {
  return new DOMException('The operation was aborted.', 'AbortError');
}

async function fakeFetch(input: RequestInfo | URL, init: RequestInit = {}): Promise<Response> {
  const url = new URL(String(input), window.location.href);
  const request: FakeRequest = {
    method: (init.method ?? 'GET').toUpperCase(),
    path: url.pathname,
    search: url.searchParams,
    headers: new Headers(init.headers),
  };
  const key = `${request.method} ${request.path}`;
  requests.push(request);
  const handler = routes.get(key);
  if (!handler) {
    unrouted.push(key);
    return apiFailure(404, 'Not Found', `no test route for ${key}`);
  }
  const { signal } = init;
  if (signal?.aborted) throw abortError();
  const reply = Promise.resolve(handler(request));
  if (!signal) return reply;
  return new Promise((resolve, reject) => {
    signal.addEventListener('abort', () => reject(abortError()), { once: true });
    reply.then(resolve, reject);
  });
}

// A reply the test sends when it is ready to observe the state before it.
function heldReply() {
  let resolve!: (response: Response) => void;
  const promise = new Promise<Response>((settle) => {
    resolve = settle;
  });
  return { promise, resolve };
}

class FakeXMLHttpRequest extends EventTarget {
  static sent: FakeXMLHttpRequest[] = [];

  readonly upload = new EventTarget();
  readonly headers = new Map<string, string>();
  method = '';
  url = '';
  body: FormData | null = null;
  responseType = '';
  response: unknown = null;
  status = 0;
  statusText = '';

  open(method: string, url: string) {
    this.method = method;
    this.url = url;
  }

  setRequestHeader(name: string, value: string) {
    this.headers.set(name, value);
  }

  send(body: FormData) {
    this.body = body;
    FakeXMLHttpRequest.sent.push(this);
  }

  progress(loaded: number, total: number) {
    this.upload.dispatchEvent(new ProgressEvent('progress', { lengthComputable: true, loaded, total }));
  }

  respond(status: number, statusText: string, response: unknown) {
    this.status = status;
    this.statusText = statusText;
    this.response = response;
    this.dispatchEvent(new Event('load'));
  }

  failToConnect() {
    this.dispatchEvent(new Event('error'));
  }

  aborted = false;

  // Like the browser's, an abort ends the request at once.
  abort() {
    this.aborted = true;
    this.dispatchEvent(new Event('abort'));
  }
}

function lastUpload(): FakeXMLHttpRequest {
  const upload = FakeXMLHttpRequest.sent[FakeXMLHttpRequest.sent.length - 1];
  if (!upload) throw new Error('no upload was sent');
  return upload;
}

const setupState: ServerAppState = { mode: 'setup' };

function mcpInfo(overrides: Partial<MCPInfo> = {}): MCPInfo {
  return {
    enabled: true,
    available: false,
    endpoint: 'http://127.0.0.1:8080/mcp',
    transport: 'streamable-http',
    local_only: true,
    authentication: 'none',
    server_name: 'thor-lens',
    version: 'test',
    tool_count: 0,
    resource_count: 0,
    active_case: '',
    ...overrides,
  };
}

function readyState(caseName: string, mcp: Partial<MCPInfo> = {}): ServerAppState {
  return {
    mode: 'ready',
    active_case: { name: caseName },
    mcp: mcpInfo({
      available: true,
      active_case: caseName,
      case_activation_id: `activation-${caseName}`,
      ...mcp,
    }),
  };
}

function importJob(overrides: Partial<ImportJob> = {}): ImportJob {
  return {
    id: 'job-1',
    status: 'queued',
    phase: '',
    case_name: 'host-a',
    file_name: 'host-a.jsonl.gz',
    file_names: ['host-a.jsonl.gz'],
    file_count: 1,
    total_bytes: 1000,
    processed_bytes: 0,
    input_lines: 0,
    timeline_rows: 0,
    diagnostics: 0,
    ...overrides,
  };
}

const alpha: CaseSummary = {
  name: 'alpha',
  removal_token: 'token-alpha',
  source_records: 120,
  timeline_timed_rows: 80,
  source_files: ['alpha.jsonl'],
};
const bravo: CaseSummary = { name: 'bravo', removal_token: 'token-bravo' };

function evidence(name: string, bytes = 1000): File {
  return new File(['x'.repeat(bytes)], name);
}

function renderSetupPage(
  props: Partial<ComponentProps<typeof SetupPage>> = {},
  mode: OperatingMode = 'workstation',
) {
  const onReady = vi.fn();
  render(
    <MantineProvider theme={theme} env="test">
      <OperatingModeContext.Provider value={mode}>
        <SetupPage onReady={onReady} {...props} />
      </OperatingModeContext.Provider>
    </MantineProvider>,
  );
  return { onReady };
}

// Lets pending fetches, their JSON bodies and the state updates they cause
// finish.
async function settle() {
  for (let round = 0; round < 3; round += 1) {
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }
}

// Errors are alerts, which a screen reader reads at once; notices about a
// state are status messages, which it reads when the user is idle.
function alertTexts(): string[] {
  return screen.queryAllByRole('alert').map((element) => element.textContent ?? '');
}

// An empty status line, such as the import's before an import, says nothing.
function statusTexts(): string[] {
  return screen.queryAllByRole('status')
    .map((element) => element.textContent ?? '')
    .filter((text) => text !== '');
}

function alertWith(text: string): HTMLElement {
  const alert = screen.getByText(text).closest<HTMLElement>('[role="alert"]');
  if (!alert) throw new Error(`"${text}" is not inside an alert`);
  return alert;
}

function statusWith(text: string): HTMLElement {
  const status = screen.getByText(text).closest<HTMLElement>('[role="status"]');
  if (!status) throw new Error(`"${text}" is not inside a status message`);
  return status;
}

function chooseFiles(...files: File[]) {
  const input = document.querySelector<HTMLInputElement>('input[type="file"]');
  if (!input) throw new Error('the file input is not rendered');
  fireEvent.change(input, { target: { files } });
}

function importButton(): HTMLButtonElement {
  return screen.getByRole<HTMLButtonElement>('button', { name: 'Import and create case' });
}

function caseNameInput(): HTMLInputElement {
  return screen.getByRole<HTMLInputElement>('textbox', { name: 'Case name' });
}

// Fills the form and submits it; the availability check answers "setup", so
// the upload starts.
async function startUpload(fileName = 'host-a.jsonl.gz') {
  await screen.findByRole('button', { name: 'Import and create case' });
  chooseFiles(evidence(fileName));
  fireEvent.click(importButton());
  await screen.findByRole('heading', { name: `Uploading ${fileName}` });
  return lastUpload();
}

beforeEach(() => {
  routes = new Map();
  requests = [];
  unrouted = [];
  FakeXMLHttpRequest.sent = [];
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
  vi.stubGlobal('fetch', fakeFetch);
  vi.stubGlobal('XMLHttpRequest', FakeXMLHttpRequest);
  route('GET /api/app-state', () => json(setupState));
  route('GET /api/cases', () => json([]));
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  expect(unrouted).toEqual([]);
});

describe('SetupPage import flow', () => {
  it('goes from the form through checking, uploading and processing to the summary', async () => {
    const { onReady } = renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    expect(importButton().disabled).toBe(true);

    // idle: the first file names the case.
    chooseFiles(evidence('host-a.jsonl.gz'));
    expect(caseNameInput().value).toBe('host-a');
    expect(screen.getByText('1 file selected')).toBeTruthy();
    expect(importButton().disabled).toBe(false);

    // checking: the service state is read again before any byte is sent.
    const check = heldReply();
    route('GET /api/app-state', () => check.promise);
    fireEvent.click(importButton());
    expect(importButton().getAttribute('data-loading')).toBe('true');
    expect(importButton().disabled).toBe(true);
    expect(FakeXMLHttpRequest.sent).toHaveLength(0);

    // uploading
    await act(async () => check.resolve(json(setupState)));
    await screen.findByRole('heading', { name: 'Uploading host-a.jsonl.gz' });
    const upload = lastUpload();
    expect(upload.method).toBe('POST');
    expect(upload.url).toBe('/api/imports');
    expect(upload.headers.get('X-THOR-Lens-Request')).toBe('1');
    expect(upload.body?.get('case_name')).toBe('host-a');
    expect(upload.body?.get('log_timezone')).toBe('Local');
    expect(upload.body?.getAll('file').map((file) => (file as File).name)).toEqual(['host-a.jsonl.gz']);
    expect(screen.getByRole('progressbar', { name: 'Uploading evidence: 0 percent' })).toBeTruthy();
    expect(screen.getByRole<HTMLButtonElement>('tab', { name: /Open case/ }).disabled).toBe(true);
    expect(screen.getByText('Creating case host-a')).toBeTruthy();

    act(() => upload.progress(250, 1000));
    expect(screen.getByRole('progressbar', { name: 'Uploading evidence: 25 percent' })).toBeTruthy();
    expect(screen.getByText(`${formatBytes(250)} / ${formatBytes(1000)}`)).toBeTruthy();

    // processing: the job is polled until it ends.
    const firstPoll = heldReply();
    route('GET /api/imports/job-1', () => firstPoll.promise);
    await act(async () => upload.respond(201, 'Created', importJob()));
    await screen.findByRole('heading', { name: 'Importing host-a.jsonl.gz' });
    expect(screen.getByRole('progressbar', { name: 'Waiting to start: 0 percent' })).toBeTruthy();
    expect(screen.getByRole<HTMLButtonElement>('tab', { name: /Open case/ }).disabled).toBe(true);

    const secondPoll = heldReply();
    route('GET /api/imports/job-1', () => secondPoll.promise);
    await act(async () => firstPoll.resolve(json(importJob({
      status: 'importing',
      phase: 'reading_records',
      processed_bytes: 400,
      input_lines: 12,
      current_file: 'C:\\evidence\\host-a.jsonl.gz',
      current_file_index: 1,
    }))));
    await screen.findByRole('progressbar', { name: 'Reading records: 40 percent' });
    expect(screen.getByText('File 1 of 1 · Creating case host-a')).toBeTruthy();

    // completed: the summary loads the diagnostic preview.
    route('GET /api/imports/job-1/diagnostics', () => json({
      total: 2,
      items: [
        {
          source_file: 'host-a.jsonl.gz',
          format: 'jsonl',
          line: 7,
          kind: 'parse_error',
          error: 'unexpected end of JSON input',
          preserved: true,
          fallback: true,
          raw_sha256: 'sha',
          raw_line: '{"broken":',
        },
      ],
    }));
    route('GET /api/app-state', () => json(readyState('host-a')));
    await act(async () => secondPoll.resolve(json(importJob({
      status: 'completed',
      phase: '',
      processed_bytes: 1000,
      input_lines: 40,
      timeline_rows: 38,
      diagnostics: 2,
      result: {
        input_lines: 40,
        source_records: 40,
        imported_normally: 38,
        imported_with_warnings: 1,
        unparsed: 1,
        lost: 0,
        timeline_rows: 38,
        untimed_rows: 0,
        diagnostics: 2,
        duration_ms: 1500,
        file_results: [],
      },
    }))));
    await screen.findByRole('heading', { name: 'Import completed with warnings' });
    await screen.findByText('host-a.jsonl.gz · line 7');
    expect(requestsTo('GET /api/imports/job-1/diagnostics')[0].search.get('limit')).toBe('100');
    expect(screen.getByRole<HTMLButtonElement>('tab', { name: /Open case/ }).disabled).toBe(true);

    // The import activated its case, so the service reports "ready". The
    // summary stays until the analyst opens the timeline.
    const appStateReads = requestsTo('GET /api/app-state').length;
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    await settle();
    expect(requestsTo('GET /api/app-state').length).toBe(appStateReads + 1);
    expect(onReady).not.toHaveBeenCalled();
    expect(screen.getByRole('heading', { name: 'Import completed with warnings' })).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Open Timeline' }));
    expect(onReady).toHaveBeenCalledWith('host-a', 'timeline');
  });

  // Leaving the page cancels an upload, but not an import the service runs.
  it('asks before the page is left while files upload, and only then', async () => {
    const unloadAsks = () => {
      const unload = new Event('beforeunload', { cancelable: true });
      window.dispatchEvent(unload);
      return unload.defaultPrevented;
    };
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    expect(unloadAsks()).toBe(false);

    const upload = await startUpload();
    expect(unloadAsks()).toBe(true);

    route('GET /api/imports/job-1', () => json(importJob({ status: 'importing' })));
    await act(async () => upload.respond(201, 'Created', importJob()));
    await screen.findByRole('heading', { name: 'Importing host-a.jsonl.gz' });
    expect(unloadAsks()).toBe(false);
  });

  it('keeps polling after a failed refresh and offers "Back to import" when the import fails', async () => {
    routeSequence(
      'GET /api/imports/job-1',
      () => apiFailure(500, 'Internal Server Error', 'job store unavailable'),
      () => json(importJob({ status: 'importing', processed_bytes: 500 })),
      () => json(importJob({ status: 'failed', error: 'the second file is not THOR JSON' })),
    );
    renderSetupPage({ initialImport: importJob({ status: 'importing' }) });

    await screen.findByText(
      'Progress could not be refreshed: API error: 500 Internal Server Error: job store unavailable. THOR Lens will keep trying.',
    );
    expect(screen.getByRole('heading', { name: 'Importing host-a.jsonl.gz' })).toBeTruthy();

    act(() => {
      vi.advanceTimersByTime(750);
    });
    await screen.findByRole('progressbar', { name: 'Importing records: 50 percent' });
    expect(screen.queryByText(/Progress could not be refreshed/)).toBeNull();

    act(() => {
      vi.advanceTimersByTime(750);
    });
    await screen.findByRole('heading', { name: 'Import failed' });
    expect(alertTexts()).toEqual(['the second file is not THOR JSON']);
    expect(requestsTo('GET /api/imports/job-1')).toHaveLength(3);

    // A failed job is final: no further polls.
    act(() => {
      vi.advanceTimersByTime(3000);
    });
    await settle();
    expect(requestsTo('GET /api/imports/job-1')).toHaveLength(3);

    const caseListReads = requestsTo('GET /api/cases').length;
    fireEvent.click(screen.getByRole('button', { name: 'Back to import' }));
    expect(screen.getByRole('heading', { name: 'Import THOR evidence' })).toBeTruthy();
    expect(screen.getByRole<HTMLButtonElement>('tab', { name: /Open case/ }).disabled).toBe(false);
    await settle();
    expect(requestsTo('GET /api/cases')).toHaveLength(caseListReads + 1);
  });

  it('ends with "Back to import" when the service no longer knows the job', async () => {
    route('GET /api/imports/job-1', () => apiFailure(404, 'Not Found', 'import job not found'));
    const { onReady } = renderSetupPage({ initialImport: importJob({ status: 'importing', processed_bytes: 400 }) });

    await screen.findByRole('heading', { name: 'Import status unknown' });
    expect(screen.getByText('The service no longer knows the import of case “host-a”, most likely because it restarted.')).toBeTruthy();
    expect(alertTexts()).toEqual([
      'A restart stops an import that is still running, without creating its case. If “host-a” is listed under Open case, the import finished before the restart; otherwise, import the files again.',
    ]);
    expect(screen.queryByRole('progressbar')).toBeNull();

    // The job does not come back: no further polls.
    act(() => {
      vi.advanceTimersByTime(3000);
    });
    await settle();
    expect(requestsTo('GET /api/imports/job-1')).toHaveLength(1);

    // A case the restarted service opened does not replace the explanation.
    route('GET /api/app-state', () => json(readyState('other')));
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    await settle();
    expect(onReady).not.toHaveBeenCalled();
    expect(screen.getByRole('heading', { name: 'Import status unknown' })).toBeTruthy();

    route('GET /api/app-state', () => json(setupState));
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    await settle();
    const caseListReads = requestsTo('GET /api/cases').length;
    fireEvent.click(screen.getByRole('button', { name: 'Back to import' }));
    expect(screen.getByRole('heading', { name: 'Import THOR evidence' })).toBeTruthy();
    expect(screen.getByRole<HTMLButtonElement>('tab', { name: /Open case/ }).disabled).toBe(false);
    await settle();
    expect(requestsTo('GET /api/cases')).toHaveLength(caseListReads + 1);
  });

  it('does not leave a completed import that the page resumed', async () => {
    route('GET /api/app-state', () => json(readyState('host-a')));
    const { onReady } = renderSetupPage({ initialImport: importJob({ status: 'completed' }) });
    await screen.findByRole('heading', { name: 'Import completed' });
    await settle();
    expect(requestsTo('GET /api/app-state')).toHaveLength(1);
    expect(requestsTo('GET /api/imports/job-1')).toHaveLength(0);
    expect(onReady).not.toHaveBeenCalled();
  });

  describe('summary of a completed import', () => {
    const fileResult = {
      format: 'jsonl',
      input_lines: 6_000,
      unparsed: 0,
      timeline_rows: 9_000,
      untimed_rows: 1_000,
    };
    const completed = importJob({
      status: 'completed',
      result: {
        input_lines: 12_000,
        source_records: 12_000,
        imported_normally: 12_000,
        imported_with_warnings: 0,
        unparsed: 0,
        lost: 0,
        timeline_rows: 15_000,
        timeline_timed_rows: 13_000,
        untimed_rows: 2_000,
        assessment_source_records: 10_000,
        timed_assessment_records: 9_999,
        diagnostics: 0,
        duration_ms: 1500,
        file_results: [
          { ...fileResult, file_name: 'host-a.jsonl', timeline_timed_rows: 8_000 },
          { ...fileResult, file_name: 'host-b.jsonl', timeline_timed_rows: 7_500 },
        ],
      },
    });

    async function renderSummary() {
      route('GET /api/app-state', () => json(readyState('host-a')));
      renderSetupPage({ initialImport: completed });
      await screen.findByRole('heading', { name: 'Import completed' });
    }

    // The value of a summary metric, below its label.
    const metric = (label: string) => screen.getAllByText(label)
      .find((element) => element.tagName === 'P')?.nextElementSibling?.textContent;

    it('floors the timeline time coverage', async () => {
      await renderSummary();
      expect(metric('Timeline time coverage')).toBe(`${formatCount(9_999)} / ${formatCount(10_000)} (99.9%)`);
    });

    it('counts the timeline points of the import and of each file', async () => {
      await renderSummary();
      expect(metric('Timeline points')).toBe(formatCount(13_000));
      const timelinePointsCell = (fileName: string) => {
        const row = screen.getByText(fileName).closest('tr')!;
        return row.querySelectorAll('td')[6].textContent;
      };
      expect(timelinePointsCell('host-a.jsonl')).toBe(formatCount(8_000));
      expect(timelinePointsCell('host-b.jsonl')).toBe(formatCount(7_500));
    });

    it('shows every figure of the import in its color', async () => {
      await renderSummary();
      const sourceRecords = screen.getAllByText('Source records').find((element) => element.tagName === 'P')!;
      const figures = [...sourceRecords.parentElement!.parentElement!.children];
      expect(figures.map((tile) => {
        const [label, value] = [...tile.children] as HTMLElement[];
        return [label.textContent, value.textContent, value.style.color, value.getAttribute('title')];
      })).toEqual([
        ['Source records', formatCount(12_000), 'var(--mantine-color-forensicBlue-text)', null],
        ['Imported normally', formatCount(12_000), 'var(--mantine-color-forensicGreen-3)', null],
        ['Imported with warnings', '0', 'var(--mantine-color-orange-4)', null],
        ['Unparsed but preserved', '0', 'var(--mantine-color-orange-3)', null],
        ['Records lost', '0', 'var(--mantine-color-forensicGreen-3)', null],
        ['Timeline time coverage', `${formatCount(9_999)} / ${formatCount(10_000)} (99.9%)`, 'var(--mantine-color-forensicBlue-3)', null],
        ['Detection-bearing assessments', '0', 'var(--mantine-color-forensicYellow-3)', null],
        ['Timeline points', formatCount(13_000), 'var(--mantine-color-forensicBlue-text)', null],
        ['No timeline time', '0', 'var(--mantine-color-gray-4)', null],
        ['Scan activity', '0', 'var(--mantine-color-gray-4)', null],
        ['Expanded evidence rows', formatCount(15_000), 'var(--mantine-color-forensicBlue-text)', null],
        ['Duration', '1.5 s', 'var(--mantine-color-gray-3)', null],
      ]);
    });
  });

  it.each([
    {
      reply: [409, 'Conflict', 'a case with this name already exists'],
      field: 'Case name',
      message: 'A case with this name already exists.',
    },
    {
      reply: [400, 'Bad Request', 'case name must not end with a period (Windows removes it from folder names)'],
      field: 'Case name',
      message: 'Case name must not end with a period (Windows removes it from folder names).',
    },
    {
      reply: [409, 'Conflict', 'this case name is reserved by the active network ingestion session'],
      field: 'Case name',
      message: 'This case name is reserved by the active network ingestion session.',
    },
    {
      reply: [400, 'Bad Request', 'invalid log timezone "Mars/Base"'],
      field: 'Log timezone',
      message: 'Invalid log timezone "Mars/Base".',
    },
  ] as const)('shows the refusal "$message" at its field', async ({ reply, field, message }) => {
    renderSetupPage();
    const upload = await startUpload();
    await act(async () => upload.respond(reply[0], reply[1], { error: reply[2] }));
    await screen.findByRole('heading', { name: 'Import THOR evidence' });

    const input = screen.getByRole<HTMLInputElement>('textbox', { name: field });
    expect(input.getAttribute('aria-invalid')).toBe('true');
    expect(screen.getByText(message)).toBeTruthy();
    expect(alertTexts()).toEqual([]);
    // The selection survives the refusal.
    expect(screen.getByText('1 file selected')).toBeTruthy();
    if (field === 'Case name') {
      expect(document.activeElement).toBe(input);
    } else {
      expect(screen.getByRole('button', { name: 'Advanced settings' }).getAttribute('aria-expanded')).toBe('true');
    }

    // Editing the field clears its error.
    fireEvent.change(input, { target: { value: `${input.value}x` } });
    expect(input.getAttribute('aria-invalid')).toBe('false');
    expect(screen.queryByText(message)).toBeNull();
  });

  it.each([
    {
      name: 'a refusal that belongs to no field',
      answer: (upload: FakeXMLHttpRequest) => upload.respond(
        507,
        'Insufficient Storage',
        { error: 'not enough disk space in the cases directory to store the upload' },
      ),
      message: 'Not enough disk space in the cases directory to store the upload.',
    },
    {
      name: 'a refusal without a JSON body',
      answer: (upload: FakeXMLHttpRequest) => upload.respond(502, 'Bad Gateway', null),
      message: '502 Bad Gateway.',
    },
    {
      name: 'a connection failure',
      answer: (upload: FakeXMLHttpRequest) => upload.failToConnect(),
      message: 'The upload could not reach the THOR Lens server.',
    },
  ])('returns to the form with an alert after $name', async ({ answer, message }) => {
    renderSetupPage();
    const upload = await startUpload();
    await act(async () => answer(upload));
    await screen.findByRole('heading', { name: 'Import THOR evidence' });

    expect(alertTexts()).toEqual([message]);
    expect(caseNameInput().getAttribute('aria-invalid')).toBe('false');
    expect(screen.getByText('1 file selected')).toBeTruthy();
    expect(importButton().disabled).toBe(false);
  });

  it('cancels a running upload and keeps the selection for the next attempt', async () => {
    renderSetupPage();
    const upload = await startUpload();
    act(() => upload.progress(250, 1000));

    fireEvent.click(screen.getByRole('button', { name: 'Cancel upload' }));
    await screen.findByRole('heading', { name: 'Import THOR evidence' });
    expect(upload.aborted).toBe(true);
    expect(alertTexts()).toEqual([]);
    expect(screen.getByText('1 file selected')).toBeTruthy();
    expect(caseNameInput().value).toBe('host-a');
    expect(importButton().disabled).toBe(false);
    expect(screen.getByRole<HTMLButtonElement>('tab', { name: /Open case/ }).disabled).toBe(false);

    // The same selection is sent again.
    fireEvent.click(importButton());
    await screen.findByRole('heading', { name: 'Uploading host-a.jsonl.gz' });
    expect(FakeXMLHttpRequest.sent).toHaveLength(2);
    expect(lastUpload().body?.get('case_name')).toBe('host-a');
    expect(lastUpload().body?.getAll('file').map((file) => (file as File).name)).toEqual(['host-a.jsonl.gz']);
  });

  it('offers no cancel once every byte is sent, when the service may have started the import', async () => {
    route('GET /api/imports/job-1', () => json(importJob({ status: 'importing' })));
    renderSetupPage();
    const upload = await startUpload();
    const cancel = screen.getByRole<HTMLButtonElement>('button', { name: 'Cancel upload' });
    expect(cancel.disabled).toBe(false);

    act(() => upload.progress(1000, 1000));
    expect(cancel.disabled).toBe(true);
    fireEvent.click(cancel);
    expect(upload.aborted).toBe(false);

    await act(async () => upload.respond(202, 'Accepted', importJob()));
    await screen.findByRole('heading', { name: 'Importing host-a.jsonl.gz' });
    expect(screen.queryByRole('button', { name: 'Cancel upload' })).toBeNull();
  });

  it('cancels an import the service is running and keeps the selection for the next attempt', async () => {
    const cancelReply = heldReply();
    route('POST /api/imports/job-1/cancel', () => cancelReply.promise);
    route('GET /api/imports/job-1', () => json(importJob({ status: 'importing', processed_bytes: 400 })));
    renderSetupPage();
    const upload = await startUpload();
    act(() => upload.progress(1000, 1000));
    await act(async () => upload.respond(202, 'Accepted', importJob({ status: 'importing' })));
    await screen.findByRole('progressbar', { name: 'Importing records: 40 percent' });

    const cancel = screen.getByRole<HTMLButtonElement>('button', { name: 'Cancel import' });
    expect(cancel.disabled).toBe(false);
    fireEvent.click(cancel);
    expect(cancel.disabled).toBe(true);
    expect(screen.getByRole('progressbar', { name: 'Cancelling: 40 percent' })).toBeTruthy();
    const [cancelRequest] = requestsTo('POST /api/imports/job-1/cancel');
    expect(cancelRequest.headers.get('X-THOR-Lens-Request')).toBe('1');

    // The service accepts the cancel and stops the import a little later; a
    // poll in between does not offer the cancel again.
    await act(async () => cancelReply.resolve(json(
      importJob({ status: 'importing', processed_bytes: 400, cancel_requested: true }),
      202,
      'Accepted',
    )));
    act(() => {
      vi.advanceTimersByTime(750);
    });
    await settle();
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Cancel import' }).disabled).toBe(true);
    expect(screen.getByRole('progressbar', { name: 'Cancelling: 40 percent' })).toBeTruthy();

    route('GET /api/imports/job-1', () => json(importJob({
      status: 'cancelled',
      phase: 'cancelled',
      processed_bytes: 400,
      cancel_requested: true,
    })));
    act(() => {
      vi.advanceTimersByTime(750);
    });
    await screen.findByRole('heading', { name: 'Import THOR evidence' });
    expect(alertTexts()).toEqual([]);
    expect(screen.getByText('1 file selected')).toBeTruthy();
    expect(caseNameInput().value).toBe('host-a');
    expect(importButton().disabled).toBe(false);
    expect(screen.getByRole<HTMLButtonElement>('tab', { name: /Open case/ }).disabled).toBe(false);
    expect(requestsTo('POST /api/imports/job-1/cancel')).toHaveLength(1);

    // The cancelled job is not polled again.
    const polls = requestsTo('GET /api/imports/job-1').length;
    act(() => {
      vi.advanceTimersByTime(3000);
    });
    await settle();
    expect(requestsTo('GET /api/imports/job-1')).toHaveLength(polls);
  });

  it('shows a cancel that is underway after a reload, and the form once it ends', async () => {
    routeSequence(
      'GET /api/imports/job-1',
      () => json(importJob({ status: 'importing', processed_bytes: 250, cancel_requested: true })),
      () => json(importJob({ status: 'cancelled', phase: 'cancelled', processed_bytes: 250, cancel_requested: true })),
    );
    renderSetupPage({ initialImport: importJob({ status: 'importing', processed_bytes: 250, cancel_requested: true }) });

    await screen.findByRole('progressbar', { name: 'Cancelling: 25 percent' });
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Cancel import' }).disabled).toBe(true);
    act(() => {
      vi.advanceTimersByTime(750);
    });
    await screen.findByRole('heading', { name: 'Import THOR evidence' });
    expect(alertTexts()).toEqual([]);
  });

  it('opens the form for an import that was cancelled before a reload', async () => {
    renderSetupPage({ initialImport: importJob({ status: 'cancelled', phase: 'cancelled', cancel_requested: true }) });
    await screen.findByRole('heading', { name: 'Import THOR evidence' });
    await settle();
    expect(requestsTo('GET /api/imports/job-1')).toHaveLength(0);
  });

  it('explains a cancel the service refused, and offers none once it opens the case', async () => {
    route('POST /api/imports/job-1/cancel', () => apiFailure(409, 'Conflict', 'the import has already created its case'));
    route('GET /api/imports/job-1', () => json(importJob({ status: 'importing', processed_bytes: 1000 })));
    renderSetupPage({ initialImport: importJob({ status: 'importing', processed_bytes: 1000 }) });
    await screen.findByRole('progressbar', { name: 'Importing records: 100 percent' });

    fireEvent.click(screen.getByRole('button', { name: 'Cancel import' }));
    await screen.findByText(
      'The import could not be cancelled: API error: 409 Conflict: the import has already created its case.',
    );
    expect(alertTexts()).toEqual([
      'The import could not be cancelled: API error: 409 Conflict: the import has already created its case.',
    ]);

    route('GET /api/imports/job-1', () => json(importJob({ status: 'activating', phase: 'activating', processed_bytes: 1000 })));
    act(() => {
      vi.advanceTimersByTime(750);
    });
    await screen.findByRole('progressbar', { name: 'Opening the case: 100 percent' });
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Cancel import' }).disabled).toBe(true);
    expect(requestsTo('POST /api/imports/job-1/cancel')).toHaveLength(1);
  });

  it.each([
    {
      name: 'the service is still free',
      appState: () => json(setupState),
      alert: 'Another case became active before the import was admitted. No import was started. Review the service state and submit again when no case is open.',
      paused: false,
    },
    {
      name: 'a case is active now',
      appState: () => json(readyState('other')),
      alert: null,
      paused: true,
    },
    {
      name: 'the service state cannot be read',
      appState: () => apiFailure(503, 'Service Unavailable', 'shutting down'),
      alert: 'Another case became active before the import was admitted. No import was started. Refresh the service state and try again.',
      paused: false,
    },
  ])('explains an upload refused for an active case when $name', async ({ appState, alert, paused }) => {
    renderSetupPage();
    const upload = await startUpload();
    route('GET /api/app-state', appState);
    await act(async () => upload.respond(409, 'Conflict', { error: 'a case is already active' }));
    await screen.findByRole('heading', { name: 'Import THOR evidence' });

    const submitErrors = alertTexts().filter((text) => text.startsWith('Another case became active'));
    expect(submitErrors).toEqual(alert ? [alert] : []);
    expect(Boolean(screen.queryByText(/Import is paused while case/))).toBe(paused);
    expect(FakeXMLHttpRequest.sent).toHaveLength(1);
  });

  it('starts no upload when the availability check finds an active case', async () => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    chooseFiles(evidence('host-a.jsonl'));
    route('GET /api/app-state', () => json(readyState('other')));
    fireEvent.click(importButton());

    await screen.findByText(/Import is paused while case/);
    expect(FakeXMLHttpRequest.sent).toHaveLength(0);
    // Only the two open-case notices, no form error.
    expect({ alerts: alertTexts(), statuses: statusTexts() }).toEqual({
      alerts: [],
      statuses: [
        expect.stringMatching(/^Current caseCase other is open/),
        expect.stringMatching(/^Import is paused while case other is open\. /),
      ],
    });
    expect(importButton().disabled).toBe(true);
  });

  it('starts no upload when the availability check fails', async () => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    chooseFiles(evidence('host-a.jsonl'));
    route('GET /api/app-state', () => apiFailure(503, 'Service Unavailable', 'shutting down'));
    fireEvent.click(importButton());

    await screen.findByText(
      'THOR Lens could not verify that imports are available. No file was uploaded. Refresh the service state and try again.',
    );
    expect(FakeXMLHttpRequest.sent).toHaveLength(0);
    expect({ alerts: alertTexts(), statuses: statusTexts() }).toEqual({
      alerts: [
        'THOR Lens could not verify that imports are available. No file was uploaded. Refresh the service state and try again.',
      ],
      statuses: [
        'THOR Lens could not refresh which case is open. Controls reflect the last known state. '
          + 'API error: 503 Service Unavailable: shutting downRefresh status',
      ],
    });
    expect(importButton().disabled).toBe(false);
  });

  it('refuses a selection the server would reject before checking the service', async () => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    chooseFiles(evidence('host-a.jsonl'), evidence('host-a.jsonl.gz'), evidence('empty.jsonl', 0));

    expect(screen.getByText('Remove duplicate source files before importing.')).toBeTruthy();
    expect(screen.getByText('Empty files cannot be imported. Remove: empty.jsonl.')).toBeTruthy();
    expect(importButton().disabled).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: 'Remove host-a.jsonl.gz' }));
    fireEvent.click(screen.getByRole('button', { name: 'Remove empty.jsonl' }));
    expect(alertTexts()).toEqual([]);
    expect(importButton().disabled).toBe(false);

    fireEvent.change(caseNameInput(), { target: { value: '  ' } });
    expect(importButton().disabled).toBe(true);
    const appStateReads = requestsTo('GET /api/app-state').length;
    fireEvent.submit(importButton().closest('form')!);
    expect(alertTexts()).toEqual(['Enter a name for the case.']);
    await settle();
    expect(requestsTo('GET /api/app-state')).toHaveLength(appStateReads);
  });
});

describe('SetupPage case list', () => {
  async function renderCaseList(cases: CaseSummary[] = [alpha, bravo], mode: OperatingMode = 'workstation') {
    route('GET /api/cases', () => json(cases));
    const rendered = renderSetupPage({ initialTab: 'cases' }, mode);
    await screen.findByRole('list', { name: 'Available cases' });
    return rendered;
  }

  it('lists the stored cases', async () => {
    await renderCaseList();
    const rows = within(screen.getByRole('list', { name: 'Available cases' })).getAllByRole('listitem');
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText('alpha')).toBeTruthy();
    expect(within(rows[0]).getByText('File import')).toBeTruthy();
    expect(rows[0].textContent).toContain('120 records');
    expect(rows[0].textContent).not.toContain('timeline points');
    expect(within(rows[0]).getByText('alpha.jsonl')).toBeTruthy();
    expect(screen.getByRole('tab', { name: /Open case/ }).textContent).toContain('2');
  });

  it('shows the receiver state of network-received cases', async () => {
    const receiving: CaseSummary = {
      name: 'live',
      removal_token: 'token-live',
      ingestion: {
        network_received: true,
        lifecycle: 'open',
        scans: [
          { hostname: 'ws01', finish_observed: true },
          { hostname: 'ws02' },
        ],
      },
    };
    const sealed: CaseSummary = {
      name: 'sealed',
      removal_token: 'token-sealed',
      ingestion: {
        network_received: true,
        lifecycle: 'published',
        scans: [
          { hostname: 'ws01', finish_observed: true },
          { hostname: 'ws01' },
          { hostname: 'ws02', finish_observed: true },
        ],
      },
    };
    route('GET /api/app-state', () => json({
      ...setupState,
      ingestion: { enabled: true, case_name: 'live' },
    }));
    await renderCaseList([receiving, sealed]);

    const [liveRow, sealedRow] = within(screen.getByRole('list', { name: 'Available cases' })).getAllByRole('listitem');
    expect(within(liveRow).getByText('Network receiver')).toBeTruthy();
    expect(within(liveRow).getByText('Open for receiving')).toBeTruthy();
    expect(liveRow.textContent).toContain('· 1 complete · 1 receiving');
    await screen.findByRole('button', { name: 'Case live is bound to the network receiver and cannot be deleted' });
    expect(screen.getByRole<HTMLButtonElement>(
      'button',
      { name: 'Case live is bound to the network receiver and cannot be deleted' },
    ).disabled).toBe(true);

    expect(within(sealedRow).getByText('Sealed · host coverage complete')).toBeTruthy();
    expect(within(sealedRow).getByText('1 incomplete attempt retained')).toBeTruthy();
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Delete case sealed' }).disabled).toBe(false);
  });

  it('opens a case through the server', async () => {
    const { onReady } = await renderCaseList();
    route('POST /api/cases/alpha/activate', () => json(readyState('alpha')));
    fireEvent.click(screen.getByRole('button', { name: 'Open case alpha' }));
    await settle();

    expect(requestsTo('POST /api/cases/alpha/activate')[0].headers.get('X-THOR-Lens-Request')).toBe('1');
    expect(onReady).toHaveBeenCalledWith('alpha', 'timeline');
  });

  it('returns to a case that is already active without activating it again', async () => {
    const { onReady } = await renderCaseList();
    route('GET /api/app-state', () => json(readyState('alpha')));
    fireEvent.click(screen.getByRole('button', { name: 'Open case alpha' }));
    await settle();

    expect(requestsTo('POST /api/cases/alpha/activate')).toHaveLength(0);
    expect(onReady).toHaveBeenCalledWith('alpha', 'timeline');
  });

  it.each([
    {
      name: 'another case is active',
      before: () => json(readyState('other')),
      activate: null,
      after: null,
      message: 'Case “other” is already open. Return to its analysis or close it before opening another case.',
    },
    {
      name: 'another case became active',
      before: () => json(setupState),
      activate: () => apiFailure(409, 'Conflict', 'a case is already active'),
      after: () => json(readyState('other')),
      message: 'Case “other” is now open. Return to its analysis or close it before opening another case.',
    },
    {
      name: 'a conflict ended before the state was read',
      before: () => json(setupState),
      activate: () => apiFailure(409, 'Conflict', 'a case is already active'),
      after: () => json(setupState),
      message: 'Another case was open when this request started. Review the service state and try again.',
    },
    {
      name: 'the server did not activate the case',
      before: () => json(setupState),
      activate: () => json(setupState),
      after: null,
      message: 'The server did not open the selected case.',
    },
    {
      name: 'the case cannot be opened',
      before: () => json(setupState),
      activate: () => apiFailure(500, 'Internal Server Error', 'open case: metadata is unreadable'),
      after: null,
      message: 'API error: 500 Internal Server Error: open case: metadata is unreadable',
    },
  ])('explains a failed open when $name', async ({ before, activate, after, message }) => {
    const { onReady } = await renderCaseList();
    routeSequence('GET /api/app-state', before, ...(after ? [after] : []));
    if (activate) route('POST /api/cases/alpha/activate', activate);
    fireEvent.click(screen.getByRole('button', { name: 'Open case alpha' }));

    // The reason replaces the list until "Try again" reloads it.
    await screen.findByText(message);
    expect(within(alertWith(message)).getByRole('button', { name: 'Try again' })).toBeTruthy();
    expect(screen.queryByRole('list', { name: 'Available cases' })).toBeNull();
    expect(onReady).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    await screen.findByRole('list', { name: 'Available cases' });
    expect(requestsTo('GET /api/cases')).toHaveLength(2);
  });

  // Deletes a case without saved work, which needs no typed name.
  async function confirmDeletion(caseName = 'alpha') {
    route(`GET /api/cases/${caseName}/removal-preview`, () => json({
      name: caseName,
      saved_work: { tags: 0, comments: 0, verdicts: 0, bookmarks: 0, agent_runs: 0 },
    }));
    fireEvent.click(screen.getByRole('button', { name: `Delete case ${caseName}` }));
    const dialog = await screen.findByRole('dialog', { name: 'Permanently delete case?' });
    expect(within(dialog).getByText(caseName)).toBeTruthy();
    await within(dialog).findByText('No tags, comments, verdicts, bookmarks or agent runs.');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Permanently delete case' }));
    await settle();
  }

  function caseNames(): string[] {
    const list = screen.queryByRole('list', { name: 'Available cases' });
    if (!list) return [];
    return within(list).getAllByRole('listitem').map((row) => row.querySelector('p[title]')?.getAttribute('title') ?? '');
  }

  it('deletes a case with its confirmation token', async () => {
    await renderCaseList();
    route('DELETE /api/cases/alpha', () => json({ removed_case: 'alpha' }));
    await confirmDeletion();

    const [removal] = requestsTo('DELETE /api/cases/alpha');
    expect(removal.headers.get('If-Match')).toBe('"token-alpha"');
    expect(removal.headers.get('X-THOR-Lens-Request')).toBe('1');
    expect(screen.queryByRole('dialog')).toBeNull();
    expect({ alerts: alertTexts(), statuses: statusTexts() }).toEqual({
      alerts: [],
      statuses: ['Case “alpha” was permanently deleted.'],
    });
    expect(document.activeElement).toBe(statusWith('Case “alpha” was permanently deleted.'));
    expect(caseNames()).toEqual(['bravo']);
    expect(requestsTo('GET /api/cases')).toHaveLength(1);
  });

  it('says when the raw records received for the case went too', async () => {
    await renderCaseList();
    route('DELETE /api/cases/alpha', () => json({ removed_case: 'alpha', removed_receive_session: true }));
    await confirmDeletion();

    expect(statusTexts()).toEqual(['Case “alpha” and the raw records received for it were permanently deleted.']);
  });

  it.each([
    {
      reply: [500, 'Internal Server Error', 'case changed during removal and could not be restored automatically'],
      notice: 'Case “alpha” changed during deletion and could not be restored to the case list. Its original files may remain hidden in the cases folder and require manual cleanup. Review the refreshed list before taking further action.',
      listed: ['alpha', 'bravo'],
    },
    {
      reply: [428, 'Precondition Required', 'case removal requires a current case-list confirmation token; refresh the case list and try again'],
      notice: 'Case “alpha” changed after the list was loaded. Nothing was deleted. Review the updated case and confirm again.',
      listed: ['alpha', 'bravo'],
    },
    {
      reply: [412, 'Precondition Failed', 'case changed after it was listed; refresh the case list and confirm removal again'],
      notice: 'Case “alpha” changed after the list was loaded. Nothing was deleted. Review the updated case and confirm again.',
      listed: ['alpha', 'bravo'],
    },
    {
      reply: [409, 'Conflict', 'case changed while removal was being prepared; no case data was deleted'],
      notice: 'Case “alpha” changed after the list was loaded. Nothing was deleted. Review the updated case and confirm again.',
      listed: ['alpha', 'bravo'],
    },
    {
      reply: [500, 'Internal Server Error', 'case was removed from the case list, but some files could not be deleted; manual cleanup may be required'],
      notice: 'Case “alpha” is no longer listed, but some of its files could not be deleted. Manual cleanup of the cases folder may be required.',
      listed: ['bravo'],
    },
  ] as const)('reports "$reply.2" as a notice and reloads the list', async ({ reply, notice, listed }) => {
    await renderCaseList();
    route('DELETE /api/cases/alpha', () => apiFailure(reply[0], reply[1], reply[2]));
    route('GET /api/cases', () => json(listed.map((name) => (name === 'alpha' ? alpha : bravo))));
    await confirmDeletion();

    expect(screen.queryByRole('dialog')).toBeNull();
    expect({ alerts: alertTexts(), statuses: statusTexts() }).toEqual({ alerts: [], statuses: [notice] });
    expect(document.activeElement).toBe(statusWith(notice));
    expect(requestsTo('GET /api/cases')).toHaveLength(2);
    expect(caseNames()).toEqual(listed);
  });

  it('keeps the dialog open with the reason for any other failure', async () => {
    await renderCaseList();
    route('DELETE /api/cases/alpha', () => apiFailure(409, 'Conflict', 'a case import is currently running'));
    await confirmDeletion();

    const dialog = screen.getByRole('dialog', { name: 'Permanently delete case?' });
    expect(within(dialog).getAllByRole('alert').map((alert) => alert.textContent)).toEqual([
      'This action cannot be undone.',
      'The case could not be deleted: API error: 409 Conflict: a case import is currently running',
    ]);
    expect(requestsTo('GET /api/cases')).toHaveLength(1);
    expect(caseNames()).toEqual(['alpha', 'bravo']);

    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('asks for a fresh confirmation when the listed case has no deletion token', async () => {
    await renderCaseList([{ name: 'alpha' }, bravo]);
    await confirmDeletion();

    expect(requestsTo('DELETE /api/cases/alpha')).toHaveLength(0);
    expect(screen.queryByRole('dialog')).toBeNull();
    expect({ alerts: alertTexts(), statuses: statusTexts() }).toEqual({
      alerts: [],
      statuses: ['The case list was out of date. Nothing was deleted. Review the updated case and confirm again.'],
    });
    expect(requestsTo('GET /api/cases')).toHaveLength(2);
  });

  // The receiver fills a case while no case is open. Each launcher
  // poll that brings a new data revision reloads the case list.
  function receivingState(dataRevision: number): ServerAppState {
    return {
      ...setupState,
      ingestion: {
        enabled: true,
        case_name: 'live',
        session: { lifecycle: 'open', data_revision: dataRevision, materialized_records: 10 * dataRevision },
      },
    };
  }

  async function pollLauncher(appState: ServerAppState) {
    route('GET /api/app-state', () => json(appState));
    act(() => {
      vi.advanceTimersByTime(5000);
    });
    await settle();
  }

  it('keeps the listed cases on screen while receiver data reloads them', async () => {
    const host: CaseSummary = { name: 'host', removal_token: 'token-host', hostnames: ['ws01'] };
    route('GET /api/cases/host/system-info', () => json({ hostname: 'ws01', system: { hostname: 'ws01', domain: 'corp' } }));
    // A receiver takes records only in a service.
    await renderCaseList([host, bravo], 'service');
    const openButton = screen.getByRole('button', { name: 'Open case host' });
    openButton.focus();
    fireEvent.click(screen.getByRole('button', { name: 'System and scan details for host' }));
    await screen.findByText('corp');

    const reload = heldReply();
    route('GET /api/cases', () => reload.promise);
    await pollLauncher(receivingState(1));
    expect(requestsTo('GET /api/cases')).toHaveLength(2);

    // While the list reloads, the rows stay: no spinner, the focus and the
    // open details are kept, and the tab still counts the listed cases.
    expect(screen.queryByText('Loading cases…')).toBeNull();
    expect(screen.getByRole('button', { name: 'Open case host' })).toBe(openButton);
    expect(document.activeElement).toBe(openButton);
    expect(screen.getByRole('tab', { name: /Open case/ }).textContent).toContain('2');

    await act(async () => {
      reload.resolve(json([host, bravo, { name: 'charlie', removal_token: 'token-charlie' }]));
    });
    await settle();
    const rows = within(screen.getByRole('list', { name: 'Available cases' })).getAllByRole('listitem');
    expect(rows).toHaveLength(3);
    expect(screen.getByRole('button', { name: 'Open case host' })).toBe(openButton);
    expect(document.activeElement).toBe(openButton);
    expect(screen.getByRole('button', { name: 'System and scan details for host' }).getAttribute('aria-expanded'))
      .toBe('true');
    expect(requestsTo('GET /api/cases/host/system-info')).toHaveLength(1);
  });

  it('shows the newest case list when two reloads answer out of order', async () => {
    await renderCaseList([alpha, bravo], 'service');
    const older = heldReply();
    const newer = heldReply();
    routeSequence('GET /api/cases', () => older.promise, () => newer.promise);
    await pollLauncher(receivingState(1));
    await pollLauncher(receivingState(2));
    expect(requestsTo('GET /api/cases')).toHaveLength(3);

    await act(async () => {
      newer.resolve(json([alpha, bravo, { name: 'charlie', removal_token: 'token-charlie' }]));
    });
    await settle();
    await act(async () => {
      older.resolve(json([alpha]));
    });
    await settle();

    const rows = within(screen.getByRole('list', { name: 'Available cases' })).getAllByRole('listitem');
    expect(rows.map((row) => within(row).getByRole('button', { name: /^Open case/ }).getAttribute('aria-label')))
      .toEqual(['Open case alpha', 'Open case bravo', 'Open case charlie']);
  });
});

describe('SetupPage case list search, sort and cards', () => {
  // A file import opened yesterday, a smaller one opened last week, and a
  // receiver case that was never opened. The server sends them newest
  // created first.
  const cases = [
    {
      name: 'live-network',
      removal_token: 'token-live',
      import_time: '2026-11-01T07:00:00Z',
      source_records: 67_530,
      timeline_timed_rows: 21_795,
      assessment_source_records: 67_314,
      timed_assessment_records: 7_168,
      detection_bearing_source_records: 66_089,
      hostnames: ['colossus', 'rune'],
      source_files: ['colossus_S-1.jsonl', 'rune_S-2.jsonl'],
      ingestion: { network_received: true, lifecycle: 'published', completeness: 'reported_complete', coverage: 'count_consistent' },
    },
    {
      name: 'windows-001',
      removal_token: 'token-windows',
      import_time: '2026-08-28T09:11:57Z',
      last_opened: '2026-11-10T08:30:00Z',
      source_records: 764_338,
      timeline_timed_rows: 1_775_352,
      source_files: ['Win-2025_audit.jsonl.gz'],
    },
    {
      name: 'audit-small',
      removal_token: 'token-audit',
      import_time: '2026-08-01T10:00:00Z',
      last_opened: '2026-11-03T12:45:10Z',
      input_lines: 3_527,
      assessment_source_records: 3_452,
      timed_assessment_records: 3_310,
      hostnames: ['ion.local'],
      source_files: ['ion.local_audit.jsonl.zst'],
    },
  ] as CaseSummary[];

  async function renderCaseList() {
    route('GET /api/cases', () => json(cases));
    renderSetupPage({ initialTab: 'cases' });
    await screen.findByRole('list', { name: 'Available cases' });
  }

  function listedNames(): string[] {
    const list = screen.queryByRole('list', { name: 'Available cases' });
    if (!list) return [];
    return within(list).getAllByRole('listitem').map((row) => row.querySelector('p[title]')?.getAttribute('title') ?? '');
  }

  function rowOf(name: string): HTMLElement {
    const row = screen.getByRole('button', { name: `Open case ${name}` }).closest<HTMLElement>('[role="listitem"]');
    if (!row) throw new Error(`no row for ${name}`);
    return row;
  }

  it('lists the most recently opened cases first, then the others by creation', async () => {
    await renderCaseList();
    expect(listedNames()).toEqual(['windows-001', 'audit-small', 'live-network']);
    expect(screen.getByRole<HTMLSelectElement>('combobox', { name: 'Sort by' }).value).toBe('opened');
  });

  it('sorts the cases by name, creation and records', async () => {
    await renderCaseList();
    const sort = screen.getByRole('combobox', { name: 'Sort by' });
    expect(within(sort).getAllByRole('option').map((option) => option.textContent))
      .toEqual(['Last opened', 'Name', 'Created', 'Records']);

    fireEvent.change(sort, { target: { value: 'name' } });
    expect(listedNames()).toEqual(['audit-small', 'live-network', 'windows-001']);
    fireEvent.change(sort, { target: { value: 'created' } });
    expect(listedNames()).toEqual(['live-network', 'windows-001', 'audit-small']);
    fireEvent.change(sort, { target: { value: 'records' } });
    expect(listedNames()).toEqual(['windows-001', 'live-network', 'audit-small']);
    fireEvent.change(sort, { target: { value: 'opened' } });
    expect(listedNames()).toEqual(['windows-001', 'audit-small', 'live-network']);
  });

  it('searches the cases by name, host and source file', async () => {
    await renderCaseList();
    const search = screen.getByRole('searchbox', { name: 'Search cases' });

    fireEvent.change(search, { target: { value: 'RUNE' } });
    expect(listedNames()).toEqual(['live-network']);
    expect(screen.getByText('Showing 1 of 3 cases')).toBeTruthy();
    fireEvent.change(search, { target: { value: 'win-2025' } });
    expect(listedNames()).toEqual(['windows-001']);
    fireEvent.change(search, { target: { value: 'audit' } });
    expect(listedNames()).toEqual(['windows-001', 'audit-small']);
    expect(screen.getByText('Showing 2 of 3 cases')).toBeTruthy();

    fireEvent.change(search, { target: { value: 'nothing-like-this' } });
    expect(listedNames()).toEqual([]);
    expect(screen.getByText('No case matches “nothing-like-this”.')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Clear search' }));
    expect(listedNames()).toHaveLength(3);
    expect(screen.queryByText(/Showing \d+ of/)).toBeNull();
    // The Open case tab counts every stored case, not the matches.
    expect(screen.getByRole('tab', { name: /Open case/ }).textContent).toContain('3');
  });

  it('shows the same facts on every card: records, hosts, created and last opened in UTC', async () => {
    await renderCaseList();
    expect(rowOf('windows-001').textContent).toContain(
      '764,338 records · Created 2026-08-28 09:11 UTC · Last opened 2026-11-10 08:30 UTC',
    );
    expect(rowOf('audit-small').textContent).toContain(
      '3,527 records · 1 host · Created 2026-08-01 10:00 UTC · Last opened 2026-11-03 12:45 UTC',
    );
    expect(rowOf('live-network').textContent).toContain('67,530 records · 2 hosts · Created 2026-11-01 07:00 UTC');
    expect(rowOf('live-network').textContent).not.toContain('Last opened');
    // One headline metric for every case type.
    for (const name of ['windows-001', 'audit-small', 'live-network']) {
      expect(rowOf(name).textContent).not.toMatch(/timeline points|assessments timed|detection-bearing/);
    }
  });

  it('lists the cases in the page instead of a scroll box of their own', async () => {
    await renderCaseList();
    const list = screen.getByRole('list', { name: 'Available cases' });
    expect(list.closest('.mantine-ScrollArea-root')).toBeNull();
  });

  // A case nobody worked on reads differently from one with annotations, and
  // from one whose work the server did not count.
  it('says on each card how much the case was annotated', async () => {
    const work = { tags: 0, comments: 0, verdicts: 0, bookmarks: 0, agent_runs: 0 };
    route('GET /api/cases', () => json([
      { ...cases[0], saved_work: { tags: 1_190, comments: 12, verdicts: 2, bookmarks: 1, agent_runs: 3 } },
      { ...cases[1], saved_work: work },
      { ...cases[2], saved_work: { ...work, agent_runs: 2 } },
      { name: 'open-elsewhere', removal_token: 'token-open', import_time: '2026-07-01T10:00:00Z', source_records: 5 },
    ]));
    renderSetupPage({ initialTab: 'cases' });
    await screen.findByRole('list', { name: 'Available cases' });

    const badge = (name: string) => within(rowOf(name)).queryByLabelText(/annotations?/i);
    expect({
      annotated: badge('live-network')?.getAttribute('aria-label'),
      untouched: badge('windows-001')?.getAttribute('aria-label'),
      runsOnly: badge('audit-small')?.getAttribute('aria-label'),
      notCounted: badge('open-elsewhere'),
    }).toEqual({
      annotated: '1,205 annotations: 1,190 tags · 12 comments · 2 verdicts · 1 bookmark · 3 agent runs',
      untouched: 'No annotations: Nobody has tagged, commented, bookmarked or assessed anything in this case, and no agent has run on it.',
      runsOnly: 'No annotations · 2 agent runs: No tags, comments, verdicts or bookmarks, but agents ran on this case: 2 agent runs.',
      notCounted: null,
    });
    expect(badge('live-network')?.textContent).toBe('1,205 annotations');
    expect(badge('windows-001')?.textContent).toBe('No annotations');
  });
});

describe('SetupPage header', () => {
  it('names no state in a badge that looks like a button', async () => {
    renderSetupPage();
    await settle();
    const header = screen.getByRole('banner');
    expect(within(header).queryByText(/workspace|service operations/i)).toBeNull();
    // The header names the mode, which is no state of the page, in a
    // badge that is no control.
    const mode = within(header).getByText('Workstation');
    expect(mode.closest('button, a, [role="button"], [tabindex]')).toBeNull();
    expect(screen.getByRole('region', { name: 'Workstation mode' })).toBeTruthy();
  });

  it('puts the page under its header in one main region with the page heading', async () => {
    renderSetupPage();
    await settle();
    const main = screen.getByRole('main');
    expect(within(main).getByRole('heading', { level: 1, name: 'Start or continue an investigation' })).toBeTruthy();
    expect(within(main).getByRole('heading', { level: 2, name: 'Import THOR evidence' })).toBeTruthy();
    // The tasks are the rows of the sidebar, beside the main region.
    const sidebar = screen.getByRole('navigation', { name: 'Tasks' });
    expect(within(sidebar).getByRole('tab', { name: /Import/ })).toBeTruthy();
    expect(within(main).queryByRole('tab')).toBeNull();
  });

  it('says a case is open in the glossary of the rest of the app', async () => {
    const activeCase: CaseSummary = { name: 'alpha' };
    const activeMCP = mcpInfo({ available: true, active_case: 'alpha', case_activation_id: 'activation-1' });
    route('GET /api/app-state', () => json({ mode: 'ready', active_case: activeCase, mcp: activeMCP }));
    renderSetupPage({ initialActiveCase: activeCase, initialMCP: activeMCP });
    await settle();
    expect(within(screen.getByRole('banner')).queryByText(/workspace|service operations/i)).toBeNull();
    expect(screen.queryByText(/service operations/i)).toBeNull();
    expect(screen.getByRole('region', { name: 'Workstation mode' })).toBeTruthy();
  });
});

describe('SetupPage mode', () => {
  function renderWithMode(mode: OperatingMode, props: Partial<ComponentProps<typeof SetupPage>> = {}) {
    render(
      <MantineProvider theme={theme} env="test">
        <OperatingModeContext.Provider value={mode}>
          <SetupPage onReady={vi.fn()} {...props} />
        </OperatingModeContext.Provider>
      </MantineProvider>,
    );
  }

  it('shows a workstation in its color, with the importer first', async () => {
    renderWithMode('workstation');
    await settle();
    const header = screen.getByRole('banner');
    const modeName = within(header).getByText('Workstation').closest('[data-mode]');
    expect(modeName?.getAttribute('data-mode')).toBe('workstation');
    expect(modeName?.getAttribute('style')).toContain('forensicBlue');
    expect(screen.getByRole('heading', { level: 1, name: 'Start or continue an investigation' })).toBeTruthy();

    // The sidebar's foot: the mode and its three facts. What a mode is opens
    // on request.
    const card = screen.getByRole('region', { name: 'Workstation mode' });
    expect(within(card).getByRole('button', { name: 'About this mode' }).getAttribute('aria-expanded')).toBe('false');
    expect(within(card).getByText('This THOR Lens runs on a workstation.')).toBeTruthy();
    expect(within(card).getByText('This system only')).toBeTruthy();

    expect(within(card).getByText('File import')).toBeTruthy();

    // A workstation works on imported files: it offers no receiver.
    const order = screen.getAllByRole('tab').map((tab) => tab.textContent ?? '');
    expect(order.map((text) => text.replace(/\d+|Waiting.*|Status.*|…/g, '').trim()))
      .toEqual(['Import logs', 'Open case', 'Connect AI']);
    expect(screen.queryByText(/receive scans over the network\. Connect/)).toBeNull();
    expect(screen.queryByText('Network receiving')).toBeNull();
    // A workstation has nothing to connect to before a case is open.
    expect(screen.queryByRole('region', { name: 'Network receiver' })).toBeNull();
    expect(screen.queryByRole('region', { name: 'MCP for AI clients' })).toBeNull();
    fireEvent.click(within(card).getByRole('button', { name: 'About this mode' }));
    expect(within(card).getByRole('button', { name: 'About this mode' }).getAttribute('aria-expanded')).toBe('true');
    expect(within(card).getByText(/To receive scans over the network or to serve other systems, start THOR Lens as a service/))
      .toBeTruthy();
  });

  const elsewhere = [{
    data_dir: '/opt/thorlens_0.10.0_linux_amd64',
    cases: 2,
    command: './thorlens serve --data-dir /opt/thorlens_0.10.0_linux_amd64',
  }];

  it('names the folder of the previous version while no case is listed', async () => {
    route('GET /api/cases', () => json([]));
    renderWithMode('workstation', { casesElsewhere: elsewhere });
    await settle();
    expect(screen.getByText('Looking for your cases?')).toBeTruthy();
    expect(screen.getByText('2 cases in /opt/thorlens_0.10.0_linux_amd64')).toBeTruthy();
    expect(screen.getByText(elsewhere[0].command)).toBeTruthy();
  });

  it('does not point to another folder once a case is listed', async () => {
    route('GET /api/cases', () => json([{ name: 'here' }]));
    renderWithMode('workstation', { casesElsewhere: elsewhere });
    await settle();
    expect(screen.queryByText('Looking for your cases?')).toBeNull();
  });

  it('opens a workstation on its importer when the address asks for the receiver', async () => {
    renderWithMode('workstation', { initialTab: 'receiver' });
    await settle();
    expect(screen.getByRole('tab', { name: /Import logs/ }).getAttribute('aria-selected')).toBe('true');
    expect(screen.queryByRole('tab', { name: /Network receiver/ })).toBeNull();
  });

  it('calls a system that only receives scans a service, reached on this system only', async () => {
    const localMCP = mcpInfo({ local_only: true, authentication: 'none' });
    route('GET /api/app-state', () => json({ mode: 'setup', operating_mode: 'service', mcp: localMCP, ingestion: { enabled: true } }));
    route('GET /api/ingest', () => json({ enabled: true }));
    renderWithMode('service', { initialTab: 'receiver', initialMCP: localMCP, initialIngestion: { enabled: true } });
    await settle();

    const card = screen.getByRole('region', { name: 'Service mode' });
    expect(within(card).getByText('This system only')).toBeTruthy();
    expect(within(card).getByText('None')).toBeTruthy();
    expect(within(card).getByText('Network receiver and file import')).toBeTruthy();
    expect(screen.getAllByRole('tab')[0].textContent).toContain('Network receiver');
  });

  it('shows a service in its color, with the receiver and AI access first', async () => {
    const serviceMCP = mcpInfo({ local_only: false, authentication: 'token' });
    route('GET /api/app-state', () => json({ mode: 'setup', operating_mode: 'service', mcp: serviceMCP, ingestion: { enabled: true } }));
    route('GET /api/ingest', () => json({ enabled: true }));
    renderWithMode('service', {
      initialTab: 'receiver',
      initialMCP: serviceMCP,
      initialIngestion: { enabled: true },
    });
    await settle();
    const header = screen.getByRole('banner');
    const modeName = within(header).getByText('Service').closest('[data-mode]');
    expect(modeName?.getAttribute('data-mode')).toBe('service');
    expect(modeName?.getAttribute('style')).toContain('forensicGreen');
    expect(screen.getByRole('heading', { level: 1, name: 'Collect THOR scans and serve them to AI clients' })).toBeTruthy();

    const card = screen.getByRole('region', { name: 'Service mode' });
    expect(within(card).getByText('This THOR Lens runs as a service.')).toBeTruthy();
    expect(within(card).getByText('Other systems on the network')).toBeTruthy();
    expect(within(card).getByText('Access token')).toBeTruthy();
    expect(within(card).getByText('Network receiver and file import')).toBeTruthy();

    const order = screen.getAllByRole('tab').map((tab) => tab.textContent ?? '');
    expect(order[0]).toContain('Network receiver');
    expect(order[1]).toContain('Connect AI');
    expect(order[3]).toContain('Import logs');
    expect(screen.getByRole('tab', { name: /Network receiver/ }).getAttribute('aria-selected')).toBe('true');
  });

  // The two places where something connects to a service are named
  // whichever task is shown: the status bar has the receiver's and MCP's
  // state and address, and each task leads with its own.
  it('names where THOR and AI clients connect on every task of a service', async () => {
    const serviceMCP = mcpInfo({
      local_only: true, authentication: 'none', endpoint: 'http://127.0.0.1:8080/mcp',
      status_reason: 'waiting_for_first_batch', binding_mode: 'receiver',
    });
    const ingestion = {
      enabled: true,
      accepting: true,
      case_name: 'live',
      transport: 'tcp',
      listen_address: '127.0.0.1:9443',
      display_address: 'tcp://127.0.0.1:9443',
      session: { case_name: 'live', lifecycle: 'open', records: 0 },
    } as NetworkIngestResponse;
    route('GET /api/app-state', () => json({ mode: 'setup', operating_mode: 'service', mcp: serviceMCP, ingestion }));
    route('GET /api/ingest', () => json(ingestion));
    renderWithMode('service', { initialTab: 'receiver', initialMCP: serviceMCP, initialIngestion: ingestion });
    await settle();

    const status = screen.getByRole('contentinfo', { name: 'Status' });
    expect(within(status).getByText('Receiver: Listening')).toBeTruthy();
    expect(within(status).getByText('tcp://127.0.0.1:9443')).toBeTruthy();
    expect(within(status).getByText('MCP: Waiting for receiver data')).toBeTruthy();
    expect(within(status).getByText('http://127.0.0.1:8080/mcp')).toBeTruthy();
    expect(within(status).getByText('No case open')).toBeTruthy();

    // The receiver's task leads with its address and how THOR reaches it.
    const receiver = screen.getByRole('tabpanel', { name: /Network receiver/ });
    expect(within(receiver).getByText('tcp://127.0.0.1:9443')).toBeTruthy();
    expect(within(receiver).getByText('TCP without TLS encryption')).toBeTruthy();

    // The sidebar shows each state as a dot and names it for a screen reader.
    const receiverTask = screen.getByRole('tab', { name: /Network receiver/ });
    expect(receiverTask.textContent).toContain('Ready');
    expect(receiverTask.querySelector('.lens-dot')?.getAttribute('data-tone')).toBe('green');

    fireEvent.click(screen.getByRole('tab', { name: /Connect AI/ }));
    const connect = screen.getByRole('tabpanel', { name: /Connect AI/ });
    expect(within(connect).getAllByText('http://127.0.0.1:8080/mcp').length).toBeGreaterThan(0);
  });
});

describe('SetupPage with an open case', () => {
  const activeCase: CaseSummary = { name: 'alpha' };
  const activeMCP = mcpInfo({
    available: true,
    active_case: 'alpha',
    case_activation_id: 'activation-1',
    active_requests: 2,
    active_agent_runs: 1,
  });

  it('closes the case after confirmation', async () => {
    route('GET /api/app-state', () => json({ mode: 'ready', active_case: activeCase, mcp: activeMCP }));
    const { onReady } = renderSetupPage({ initialActiveCase: activeCase, initialMCP: activeMCP });
    await settle();
    // The page was shown beside the open case and does not leave for it:
    // the analyst opens the case from here.
    expect(onReady).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Return to active analysis' }));
    expect(onReady).toHaveBeenCalledTimes(1);
    expect(onReady).toHaveBeenCalledWith('alpha', 'timeline');
    expect(screen.getByText(/Import is paused while case/)).toBeTruthy();
    expect(screen.getByRole('heading', { level: 1, name: 'Monitor this THOR Lens service' })).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Close case…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Close this case?' });
    await settle();
    expect(dialog.textContent).toContain('Current casealpha');
    expect(dialog.textContent).toContain(
      'current MCP requests will be interrupted, and running AI workers for this case will be stopped.',
    );
    expect(dialog.textContent).not.toMatch(/service case|deactivat/i);
    expect(within(dialog).getByText('2 active MCP requests')).toBeTruthy();
    expect(within(dialog).getByText('1 running AI worker')).toBeTruthy();

    route('POST /api/case/close', () => json({ mode: 'setup', mcp: mcpInfo() }));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close case' }));
    await settle();

    expect(requestsTo('POST /api/case/close')[0].headers.get('If-Match')).toBe('"activation-1"');
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.queryByText(/Import is paused while case/)).toBeNull();
    expect(screen.getByRole('heading', { name: 'Start or continue an investigation' })).toBeTruthy();
  });

  it('keeps the dialog open when the service refuses to close the case', async () => {
    route('GET /api/app-state', () => json({ mode: 'ready', active_case: activeCase, mcp: activeMCP }));
    renderSetupPage({ initialActiveCase: activeCase, initialMCP: activeMCP });
    await settle();

    fireEvent.click(screen.getByRole('button', { name: 'Close case…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Close this case?' });
    route('POST /api/case/close', () => apiFailure(412, 'Precondition Failed', 'the active case changed'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close case' }));
    await settle();

    expect(within(dialog).getByText(
      'The case could not be closed: API error: 412 Precondition Failed: the active case changed',
    )).toBeTruthy();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Keep case open' }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.getByText(/Import is paused while case/)).toBeTruthy();
  });

  it('refuses to close a case that changed after the dialog opened', async () => {
    route('GET /api/app-state', () => json({ mode: 'ready', active_case: activeCase, mcp: activeMCP }));
    renderSetupPage({ initialActiveCase: activeCase, initialMCP: activeMCP });
    await settle();

    const refresh = heldReply();
    route('GET /api/app-state', () => refresh.promise);
    fireEvent.click(screen.getByRole('button', { name: 'Close case…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Close this case?' });
    expect(within(dialog).getByText('Refreshing active MCP requests and AI workers…')).toBeTruthy();
    expect(within(dialog).getByRole<HTMLButtonElement>('button', { name: 'Close case' }).disabled).toBe(false);

    await act(async () => refresh.resolve(json({
      mode: 'ready',
      active_case: activeCase,
      mcp: { ...activeMCP, case_activation_id: 'activation-2' },
    })));
    await settle();
    expect(within(dialog).queryByText('Refreshing active MCP requests and AI workers…')).toBeNull();
    expect(within(dialog).getByText(/The current case changed after this confirmation opened/)).toBeTruthy();
    expect(within(dialog).queryByText('2 active MCP requests')).toBeNull();
    expect(within(dialog).getByRole<HTMLButtonElement>('button', { name: 'Close case' }).disabled).toBe(true);
  });
});

describe('SetupPage receiver tab', () => {
  it('labels a receive failure Receiving stopped instead of Not accepting', async () => {
    route('GET /api/app-state', () => json({
      ...setupState,
      ingestion: {
        enabled: true,
        accepting: false,
        case_name: 'live',
        session: { case_name: 'live', lifecycle: 'receive_failed', active_connections: 0 },
      },
    } satisfies ServerAppState));
    renderSetupPage();
    await settle();

    const tab = screen.getByRole('tab', { name: /Network receiver/ });
    expect(tab.textContent).toContain('Receiving stopped');
    expect(tab.textContent).not.toContain('Not accepting');
  });

  it('shows the receiver controls while no case is open', async () => {
    const ingestion = {
      enabled: true,
      accepting: true,
      case_name: 'live',
      transport: 'tcp',
      listen_address: '127.0.0.1:9514',
      display_address: 'tcp://127.0.0.1:9514',
      session: {
        case_name: 'live',
        lifecycle: 'open',
        active_connections: 0,
        records: 4,
        materialized_records: 4,
        identified_scans: 1,
        scans: [{ scan_ref: 'scan-a', hostname: 'HOST-A', scan_id: 'scan-a', records: 4 }],
      },
    } satisfies ServerAppState['ingestion'];
    route('GET /api/app-state', () => json({ ...setupState, ingestion, mcp: mcpInfo({ binding_mode: 'receiver' }) }));
    route('GET /api/ingest', () => json(ingestion));
    // The received case lists its scans with their logs.
    route('GET /api/cases/live/received-logs', () => json({
      case_name: 'live', location: '.incoming/live/sources', records: 0, bytes: 0, logs: [],
    }));
    renderSetupPage({ initialIngestion: ingestion, initialTab: 'receiver' });
    await settle();

    const received = screen.getByRole('region', { name: 'Received scans' });
    expect({
      seal: screen.getByRole<HTMLButtonElement>('button', { name: 'Stop receiving and seal case live' }).disabled,
      delete: within(received).getByRole('button', { name: 'Delete scan scan-a from HOST-A' }).tagName,
      sender: screen.getByText(/ --remote-log /).textContent,
    }).toEqual({
      seal: false,
      delete: 'BUTTON',
      sender: 'sudo ./thor-linux-64 --remote-log 127.0.0.1:9514:JSON:TCP',
    });
  });
});

describe('SetupPage Connect AI tab', () => {
  it.each([
    { name: 'no MCP status', mcp: undefined, status: ['Status unknown', 'gray'] },
    { name: 'MCP disabled', mcp: { enabled: false }, status: ['Disabled', 'gray'] },
    {
      name: 'a failed activation',
      mcp: { status_reason: 'activation_failed', binding_mode: 'receiver' },
      status: ['Opening failed', 'red'],
    },
    {
      name: 'a deactivated receiver binding',
      mcp: { status_reason: 'deactivated', binding_mode: 'receiver' },
      status: ['Case closed', 'orange'],
    },
    {
      name: 'MCP ready',
      mcp: { available: true, active_case: 'alpha', binding_mode: 'manual' },
      status: ['Ready', 'green'],
    },
    { name: 'an active case MCP does not serve', mcp: { active_case: 'alpha' }, status: ['Check connection', 'orange'] },
    {
      name: 'the first receiver batch',
      mcp: { status_reason: 'waiting_for_first_batch', binding_mode: 'receiver' },
      status: ['Waiting for receiver data', 'blue'],
    },
    {
      name: 'no open case',
      mcp: { status_reason: 'waiting_for_service_case', binding_mode: 'manual' },
      status: ['Waiting for a case', 'gray'],
    },
  ] as Array<{ name: string; mcp?: Partial<MCPInfo>; status: string[] }>)('labels $name', async ({ mcp, status }) => {
    route('GET /api/app-state', () => json({ ...setupState, mcp: mcp && mcpInfo(mcp) }));
    renderSetupPage({ initialMCP: mcp && mcpInfo(mcp) });
    await settle();

    // The sidebar shows the state as a dot in its colour and names it for a
    // screen reader; the status bar spells it out.
    const trail = screen.getByRole('tab', { name: /Connect AI/ }).querySelector('.lens-source-trail')!;
    expect([
      trail.textContent,
      trail.querySelector('.lens-dot')?.getAttribute('data-tone'),
    ]).toEqual(status);
    expect(within(screen.getByRole('contentinfo', { name: 'Status' })).getByText(`MCP: ${status[0]}`)).toBeTruthy();
  });
});

// Two tests render hundreds of selected files, which takes seconds on a busy
// machine.
describe('SetupPage import form', { timeout: 15_000 }, () => {
  function selectedFileNames(): string[] {
    const list = screen.queryByRole('list', { name: 'Files selected for this case' });
    if (!list) return [];
    return within(list).getAllByRole('listitem').map((item) => item.querySelector('p[title]')?.getAttribute('title') ?? '');
  }

  function dropzone(): HTMLButtonElement {
    return screen.getByRole<HTMLButtonElement>('button', { name: /drop (?:it|them) here/ });
  }

  function fileInput(): HTMLInputElement {
    const input = document.querySelector<HTMLInputElement>('input[type="file"]');
    if (!input) throw new Error('the file input is not rendered');
    return input;
  }

  it('lists the selection and names the case after its first file unless the analyst named it', async () => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    expect(within(dropzone()).getByText('Choose a log or drop it here')).toBeTruthy();
    expect(screen.getByText('THOR Lens creates a case folder with this name.')).toBeTruthy();
    expect(selectedFileNames()).toEqual([]);

    chooseFiles(evidence('host-a.jsonl', 1000));
    expect(selectedFileNames()).toEqual(['host-a.jsonl']);
    expect(screen.getByText('1 file selected')).toBeTruthy();
    expect(screen.getByText(`${formatBytes(1000)} total · imported into this case`)).toBeTruthy();
    expect(within(dropzone()).getByText('Add more files or drop them here')).toBeTruthy();
    expect(caseNameInput().value).toBe('host-a');
    expect(screen.getByRole('tab', { name: /Import logs/ }).textContent).toBe('Import logs1');

    // More files join the selection; the name stays.
    chooseFiles(evidence('host-b.jsonl.gz', 500));
    expect(selectedFileNames()).toEqual(['host-a.jsonl', 'host-b.jsonl.gz']);
    expect(screen.getByText('2 files selected')).toBeTruthy();
    expect(screen.getByText(`${formatBytes(1500)} total · imported together into this case`)).toBeTruthy();
    expect(screen.getByText('THOR Lens combines the selected files in one case folder with this name.')).toBeTruthy();
    expect(caseNameInput().value).toBe('host-a');
    expect(screen.getByRole('tab', { name: /Import logs/ }).textContent).toBe('Import logs2');

    // "Clear all" keeps the name; the next first file names the case again.
    fireEvent.click(screen.getByRole('button', { name: 'Clear all' }));
    expect(selectedFileNames()).toEqual([]);
    expect(screen.getByRole('tab', { name: /Import logs/ }).textContent).toBe('Import logs');
    expect(caseNameInput().value).toBe('host-a');
    expect(importButton().disabled).toBe(true);
    chooseFiles(evidence('host-c.log.zst'));
    expect(caseNameInput().value).toBe('host-c');

    // A name the analyst typed is kept.
    fireEvent.change(caseNameInput(), { target: { value: 'incident-42' } });
    fireEvent.click(screen.getByRole('button', { name: 'Clear all' }));
    chooseFiles(evidence('host-d.jsonl'));
    expect(caseNameInput().value).toBe('incident-42');
  });

  it('sends the trimmed case name, the log timezone and every selected file', async () => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    chooseFiles(evidence('host-a.jsonl'), evidence('host-b.jsonl'));
    fireEvent.change(caseNameInput(), { target: { value: '  incident-42  ' } });

    const advanced = screen.getByRole('button', { name: 'Advanced settings' });
    expect(advanced.getAttribute('aria-expanded')).toBe('false');
    expect(screen.queryByRole('textbox', { name: 'Log timezone' })).toBeNull();
    fireEvent.click(advanced);
    expect(advanced.getAttribute('aria-expanded')).toBe('true');
    const timezone = screen.getByRole<HTMLInputElement>('textbox', { name: 'Log timezone' });
    expect(timezone.value).toBe('Local');
    fireEvent.change(timezone, { target: { value: ' Europe/Berlin ' } });

    fireEvent.click(importButton());
    await screen.findByRole('heading', { name: 'Uploading 2 files' });
    expect(lastUpload().body?.get('case_name')).toBe('incident-42');
    expect(lastUpload().body?.get('log_timezone')).toBe('Europe/Berlin');
    expect(lastUpload().body?.getAll('file').map((file) => (file as File).name)).toEqual(['host-a.jsonl', 'host-b.jsonl']);

    // The settings survive the upload; a blank timezone is sent as Local.
    fireEvent.click(screen.getByRole('button', { name: 'Cancel upload' }));
    await screen.findByRole('heading', { name: 'Import THOR evidence' });
    expect(screen.getByRole('button', { name: 'Advanced settings' }).getAttribute('aria-expanded')).toBe('true');
    expect(screen.getByRole<HTMLInputElement>('textbox', { name: 'Log timezone' }).value).toBe(' Europe/Berlin ');
    fireEvent.change(screen.getByRole('textbox', { name: 'Log timezone' }), { target: { value: '   ' } });
    fireEvent.click(importButton());
    await screen.findByRole('heading', { name: 'Uploading 2 files' });
    expect(FakeXMLHttpRequest.sent).toHaveLength(2);
    expect(lastUpload().body?.get('log_timezone')).toBe('Local');
  });

  it('clears the errors that a change of the selection answers', async () => {
    renderSetupPage();
    const upload = await startUpload('host-a.jsonl');
    await act(async () => upload.respond(409, 'Conflict', { error: 'a case with this name already exists' }));
    await screen.findByRole('heading', { name: 'Import THOR evidence' });
    expect(caseNameInput().getAttribute('aria-invalid')).toBe('true');

    // A new first file names the case again, which answers the refusal.
    fireEvent.click(screen.getByRole('button', { name: 'Clear all' }));
    expect(caseNameInput().getAttribute('aria-invalid')).toBe('true');
    chooseFiles(evidence('host-b.jsonl'));
    expect(caseNameInput().value).toBe('host-b');
    expect(caseNameInput().getAttribute('aria-invalid')).toBe('false');

    // Adding, removing or clearing files answers a refused submission.
    const form = importButton().closest('form')!;
    fireEvent.change(caseNameInput(), { target: { value: ' ' } });
    fireEvent.submit(form);
    expect(alertTexts()).toEqual(['Enter a name for the case.']);
    chooseFiles(evidence('host-c.jsonl'));
    expect(alertTexts()).toEqual([]);
    fireEvent.submit(form);
    expect(alertTexts()).toEqual(['Enter a name for the case.']);
    fireEvent.click(screen.getByRole('button', { name: 'Remove host-c.jsonl' }));
    expect(alertTexts()).toEqual([]);
    fireEvent.submit(form);
    expect(alertTexts()).toEqual(['Enter a name for the case.']);
    fireEvent.click(screen.getByRole('button', { name: 'Clear all' }));
    expect(alertTexts()).toEqual([]);
  });

  it.each([
    { name: 'no file', files: () => [], message: 'Choose at least one THOR log file first.' },
    { name: 'an empty file', files: () => [evidence('empty.jsonl', 0)], message: 'Remove empty files before starting the import.' },
    {
      name: 'a duplicate source',
      files: () => [evidence('host-a.jsonl'), evidence('host-a.jsonl.zstd')],
      message: 'Remove duplicate logical sources before starting the import.',
    },
    {
      name: 'too many files',
      files: () => Array.from({ length: 257 }, (_, index) => evidence(`host-${index}.jsonl`, 1)),
      message: 'Select no more than 256 files for one browser import.',
    },
  ])('refuses a submission with $name before checking the service', async ({ files, message }) => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    // Found before the selection: role queries over hundreds of rows are slow.
    const submit = importButton();
    const nameInput = caseNameInput();
    const selection = files();
    if (selection.length) chooseFiles(...selection);
    fireEvent.change(nameInput, { target: { value: 'incident-42' } });
    expect(submit.disabled).toBe(true);
    const appStateReads = requestsTo('GET /api/app-state').length;

    fireEvent.submit(submit.closest('form')!);
    expect(alertWith(message)).toBeTruthy();
    await settle();
    expect(requestsTo('GET /api/app-state')).toHaveLength(appStateReads);
    expect(FakeXMLHttpRequest.sent).toHaveLength(0);
  });

  // With hundreds of rows, Testing Library's role and label queries are slow:
  // this test finds elements by selector and text instead.
  it('refuses more than 256 files until enough are removed', async () => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    const submit = importButton();
    const removeButton = (fileName: string) => {
      const button = document.querySelector<HTMLButtonElement>(`button[aria-label="Remove ${fileName}"]`);
      if (!button) throw new Error(`no remove button for ${fileName}`);
      return button;
    };
    const limitAlert = (excess: number) => alertWith(
      `A browser import can contain at most 256 files. Remove ${excess} before importing this case.`,
    );
    const alertCount = () => submit.closest('form')!.querySelectorAll('[role="alert"]').length;
    const firstSelectedFile = () => document
      .querySelector('[aria-label="Files selected for this case"] [role="listitem"] p[title]')
      ?.getAttribute('title');

    chooseFiles(...Array.from({ length: 258 }, (_, index) => evidence(`host-${index}.jsonl`, 1)));
    expect(screen.getByText('258 files selected')).toBeTruthy();
    expect(limitAlert(2)).toBeTruthy();
    expect(alertCount()).toBe(1);
    expect(submit.disabled).toBe(true);

    fireEvent.click(removeButton('host-0.jsonl'));
    expect(limitAlert(1)).toBeTruthy();
    expect(alertCount()).toBe(1);
    fireEvent.click(removeButton('host-1.jsonl'));
    expect(alertCount()).toBe(0);
    expect(screen.getByText('256 files selected')).toBeTruthy();
    expect(firstSelectedFile()).toBe('host-2.jsonl');
    expect(submit.disabled).toBe(false);
  });

  it('opens the file chooser and takes dropped files', async () => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    const chooserOpened = vi.fn();
    fileInput().addEventListener('click', chooserOpened);
    fireEvent.click(dropzone());
    expect(chooserOpened).toHaveBeenCalledTimes(1);

    const zone = dropzone();
    fireEvent.dragEnter(zone, { dataTransfer: { files: [] } });
    expect(zone.getAttribute('data-active')).toBe('true');
    const dragOver = { dropEffect: 'none', files: [] };
    fireEvent.dragOver(zone, { dataTransfer: dragOver });
    expect(dragOver.dropEffect).toBe('copy');

    // Moving onto the zone's own text keeps it active; leaving it does not.
    fireEvent(zone, new MouseEvent('dragleave', {
      bubbles: true,
      relatedTarget: within(zone).getByText('Choose a log or drop it here'),
    }));
    expect(zone.getAttribute('data-active')).toBe('true');
    fireEvent(zone, new MouseEvent('dragleave', { bubbles: true, relatedTarget: document.body }));
    expect(zone.getAttribute('data-active')).toBeNull();

    fireEvent.dragEnter(zone, { dataTransfer: { files: [] } });
    fireEvent.drop(zone, { dataTransfer: { files: [evidence('host-a.jsonl'), evidence('host-b.jsonl')] } });
    expect(zone.getAttribute('data-active')).toBeNull();
    expect(selectedFileNames()).toEqual(['host-a.jsonl', 'host-b.jsonl']);
    expect(caseNameInput().value).toBe('host-a');
  });

  it('keeps the selection but takes no files and no edits while a case is active', async () => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    chooseFiles(evidence('host-a.jsonl'));
    route('GET /api/app-state', () => json(readyState('other')));
    fireEvent.click(importButton());
    await screen.findByText(/Import is paused while case/);

    expect(screen.getByText(
      'Your 1 selected file is still here. Closing the case will not start the import automatically.',
    )).toBeTruthy();
    expect(fileInput().disabled).toBe(true);
    expect(dropzone().disabled).toBe(true);
    expect(caseNameInput().disabled).toBe(true);
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Advanced settings' }).disabled).toBe(true);
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Clear all' }).disabled).toBe(true);
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Remove host-a.jsonl' }).disabled).toBe(true);
    expect(importButton().disabled).toBe(true);

    const zone = dropzone();
    fireEvent.dragEnter(zone, { dataTransfer: { files: [] } });
    expect(zone.getAttribute('data-active')).toBeNull();
    const dragOver = { dropEffect: 'copy', files: [] };
    fireEvent.dragOver(zone, { dataTransfer: dragOver });
    expect(dragOver.dropEffect).toBe('none');
    fireEvent.drop(zone, { dataTransfer: { files: [evidence('host-b.jsonl')] } });
    chooseFiles(evidence('host-c.jsonl'));
    expect(selectedFileNames()).toEqual(['host-a.jsonl']);
    expect(caseNameInput().value).toBe('host-a');
  });
});

describe('SetupPage import progress', () => {
  // The value of a summary metric, below its label.
  const metric = (label: string) => screen.getAllByText(label)
    .find((element) => element.tagName === 'P')?.nextElementSibling?.textContent;
  const progressMetrics = [
    'Records read',
    'Assessments with timeline time',
    'Detection-bearing assessments',
    'Timeline points generated',
    'Diagnostics',
  ];

  it('shows the upload and the import of several files with their counters', async () => {
    renderSetupPage();
    await screen.findByRole('button', { name: 'Import and create case' });
    chooseFiles(evidence('host-a.jsonl', 600), evidence('host-b.jsonl', 400));
    fireEvent.click(importButton());

    await screen.findByRole('heading', { name: 'Uploading 2 files' });
    expect(screen.getByText('Creating case host-a')).toBeTruthy();
    expect(screen.getByText(`${formatBytes(0)} / ${formatBytes(1000)}`)).toBeTruthy();
    expect(screen.getByText(
      'Keep this window open while THOR Lens processes the selected files as one case. Large or compressed logs can take a while.',
    )).toBeTruthy();
    expect(progressMetrics.map(metric)).toEqual(['0', '—', '—', '0', '0']);

    // Accepted: the job names no current file yet.
    const job = importJob({
      file_name: '',
      file_names: ['host-a.jsonl', 'host-b.jsonl'],
      file_count: 2,
    });
    const firstPoll = heldReply();
    route('GET /api/imports/job-1', () => firstPoll.promise);
    await act(async () => lastUpload().respond(201, 'Created', job));
    await screen.findByRole('heading', { name: 'Importing 2 files' });
    expect(screen.getByText('Creating case host-a')).toBeTruthy();
    expect(screen.queryByRole('button', { name: 'Cancel upload' })).toBeNull();

    const secondPoll = heldReply();
    route('GET /api/imports/job-1', () => secondPoll.promise);
    await act(async () => firstPoll.resolve(json({
      ...job,
      status: 'importing',
      phase: 'reading_records',
      processed_bytes: 750,
      current_file: '/evidence/host-b.jsonl',
      current_file_index: 2,
      input_lines: 1234,
      assessment_source_records: 100,
      timed_assessment_records: 90,
      detection_bearing_source_records: 7,
      timeline_timed_rows: 80,
      diagnostics: 3,
    })));
    await screen.findByRole('heading', { name: 'Importing host-b.jsonl' });
    expect(screen.getByText('File 2 of 2 · Creating case host-a')).toBeTruthy();
    expect(screen.getByRole('progressbar', { name: 'Reading records: 75 percent' })).toBeTruthy();
    expect(screen.getByText(`${formatBytes(750)} / ${formatBytes(1000)}`)).toBeTruthy();
    expect(progressMetrics.map(metric)).toEqual([formatCount(1234), '90 / 100', '7', '80', '3']);

    // A file position the job cannot have is left out.
    await act(async () => secondPoll.resolve(json({
      ...job,
      status: 'activating',
      processed_bytes: 1000,
      current_file: 'host-b.jsonl',
      current_file_index: 3,
    })));
    await screen.findByRole('progressbar', { name: 'Opening the case: 100 percent' });
    expect(screen.getByText('Creating case host-a')).toBeTruthy();
  });

  it('shows a failed import without a reason from the service', async () => {
    renderSetupPage({ initialImport: importJob({ status: 'failed' }) });
    await screen.findByRole('heading', { name: 'Import failed' });
    expect(screen.getByText('No incomplete case was opened. You can correct the problem and try again.')).toBeTruthy();
    expect(alertTexts()).toEqual(['The import stopped before it could be completed.']);
    expect(screen.queryByRole('progressbar')).toBeNull();
    expect(requestsTo('GET /api/imports/job-1')).toHaveLength(0);
  });

  describe('announcements', () => {
    // The one status line a screen reader hears about the import. The
    // progress view itself is no live region: its figures change at every
    // poll.
    const importStatus = () => screen.getByRole('status', { name: 'Import status' });
    const cleanResult = {
      input_lines: 10,
      source_records: 10,
      imported_normally: 10,
      imported_with_warnings: 0,
      unparsed: 0,
      lost: 0,
      timeline_rows: 10,
      untimed_rows: 0,
      diagnostics: 0,
      duration_ms: 1500,
      file_results: [],
    };

    // Polls the job as often as the sequence has answers and returns each
    // text the status line took, without repeats.
    async function heardDuringPolls(polls: number, heard: string[] = []) {
      const listen = () => {
        const text = importStatus().textContent ?? '';
        if (heard[heard.length - 1] !== text) heard.push(text);
      };
      listen();
      for (let poll = 0; poll < polls; poll += 1) {
        act(() => {
          vi.advanceTimersByTime(750);
        });
        await settle();
        listen();
      }
      return heard;
    }

    it('speaks at the upload and import milestones only, then moves the focus to the summary', async () => {
      route('GET /api/app-state', () => json(setupState));
      renderSetupPage();
      const upload = await startUpload();
      expect(screen.getByRole('progressbar').closest('[aria-live]')).toBeNull();
      const heard: string[] = [];
      for (const loaded of [0, 100, 240, 260, 400, 520, 760, 1000]) {
        act(() => upload.progress(loaded, 1000));
        const text = importStatus().textContent ?? '';
        if (heard[heard.length - 1] !== text) heard.push(text);
      }

      routeSequence(
        'GET /api/imports/job-1',
        ...[120, 180, 260, 300, 490].map((processed) => () => json(importJob({
          status: 'importing',
          phase: 'processing',
          processed_bytes: processed,
        }))),
        () => json(importJob({ status: 'importing', phase: 'finalizing', processed_bytes: 1000 })),
        () => {
          route('GET /api/app-state', () => json(readyState('host-a')));
          return json(importJob({ status: 'completed', processed_bytes: 1000, result: cleanResult }));
        },
      );
      await act(async () => upload.respond(202, 'Accepted', importJob({ status: 'importing', phase: 'processing' })));
      await settle();
      await heardDuringPolls(8, heard);

      expect(heard).toEqual([
        'Uploading the evidence',
        'Uploading the evidence: 25 percent',
        'Uploading the evidence: 50 percent',
        'Uploading the evidence: 75 percent',
        'Uploading the evidence: 100 percent',
        'Importing records',
        'Importing records: 25 percent',
        'Finishing the timeline files: 100 percent',
        'Import completed: case host-a is ready.',
      ]);
      const heading = screen.getByRole('heading', { name: 'Import completed' });
      expect(document.activeElement).toBe(heading);
    });

    it('says that the import failed and moves the focus to the failure', async () => {
      routeSequence(
        'GET /api/imports/job-1',
        () => json(importJob({ status: 'importing', phase: 'processing', processed_bytes: 400 })),
        () => json(importJob({ status: 'failed', processed_bytes: 400, error: 'disk full' })),
      );
      renderSetupPage({ initialImport: importJob({ status: 'importing', phase: 'processing', processed_bytes: 400 }) });
      await screen.findByRole('progressbar', { name: 'Importing records: 40 percent' });

      expect(await heardDuringPolls(2)).toEqual(['Importing records: 25 percent', 'Import failed.']);
      expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Import failed' }));
      expect(alertTexts()).toEqual(['disk full']);
    });

    it('says that the import was cancelled and moves the focus to the form', async () => {
      routeSequence(
        'GET /api/imports/job-1',
        () => json(importJob({ status: 'importing', processed_bytes: 250, cancel_requested: true })),
        () => json(importJob({ status: 'cancelled', phase: 'cancelled', processed_bytes: 250, cancel_requested: true })),
      );
      renderSetupPage({ initialImport: importJob({ status: 'importing', processed_bytes: 250, cancel_requested: true }) });
      await screen.findByRole('progressbar', { name: 'Cancelling: 25 percent' });

      expect(await heardDuringPolls(2)).toEqual(['Cancelling the import', 'Import cancelled.']);
      expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Import THOR evidence' }));
    });

    it('says that the upload was cancelled', async () => {
      renderSetupPage();
      const upload = await startUpload();
      act(() => upload.progress(300, 1000));
      fireEvent.click(screen.getByRole('button', { name: 'Cancel upload' }));
      await screen.findByRole('heading', { name: 'Import THOR evidence' });
      expect(importStatus().textContent).toBe('Upload cancelled.');
      expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Import THOR evidence' }));
    });
  });

  it('shows a clean import as ready', async () => {
    route('GET /api/app-state', () => json(readyState('host-a')));
    renderSetupPage({
      initialImport: importJob({
        status: 'completed',
        result: {
          input_lines: 10,
          source_records: 10,
          imported_normally: 10,
          imported_with_warnings: 0,
          unparsed: 0,
          lost: 0,
          timeline_rows: 10,
          untimed_rows: 0,
          diagnostics: 0,
          duration_ms: 65_000,
          file_results: [],
        },
      }),
    });
    const heading = await screen.findByRole('heading', { name: 'Import completed' });
    const summary = heading.closest<HTMLElement>('[role="tabpanel"]')!;
    expect(within(summary).getByText('Ready')).toBeTruthy();
    expect(summary.textContent).toContain('Case host-a is ready.');
    expect(metric('Records lost')).toBe('0');
    expect(metric('Duration')).toBe('1m 5s');
    expect(screen.queryByText('Records that need attention')).toBeNull();
    expect(screen.queryByText('Imported files')).toBeNull();
    expect(requestsTo('GET /api/imports/job-1/diagnostics')).toHaveLength(0);
  });

  it('explains a diagnostic preview that could not be loaded', async () => {
    const preview = heldReply();
    route('GET /api/imports/job-1/diagnostics', () => preview.promise);
    route('GET /api/app-state', () => json(readyState('host-a')));
    renderSetupPage({ initialImport: importJob({ status: 'completed', diagnostics: 3 }) });

    await screen.findByRole('heading', { name: 'Import completed with warnings' });
    expect(screen.getByText('Review suggested')).toBeTruthy();
    expect(screen.getByText('Records that need attention')).toBeTruthy();
    expect(screen.getByText('Loading diagnostic preview…')).toBeTruthy();

    await act(async () => preview.resolve(apiFailure(500, 'Internal Server Error', 'diagnostics unavailable')));
    await screen.findByText('API error: 500 Internal Server Error: diagnostics unavailable');
    expect(screen.queryByText('Loading diagnostic preview…')).toBeNull();
    expect(alertTexts()).toEqual(['API error: 500 Internal Server Error: diagnostics unavailable']);
  });

  it('shows the first diagnostics of a long preview with their raw input', async () => {
    route('GET /api/imports/job-1/diagnostics', () => json({
      total: 250,
      items: [
        {
          source_file: 'host-a.jsonl.gz',
          format: 'jsonl',
          line: 7,
          kind: 'parse_error',
          error: 'unexpected end of JSON input',
          preserved: false,
          fallback: false,
          raw_sha256: 'sha',
          raw_line: '{"broken":',
          raw_truncated: true,
        },
        {
          source_file: '',
          format: 'jsonl',
          line: 0,
          kind: 'missing_time',
          error: 'no timestamp',
          preserved: true,
          fallback: true,
          raw_sha256: 'sha2',
        },
      ],
    }));
    route('GET /api/app-state', () => json(readyState('host-a')));
    renderSetupPage({ initialImport: importJob({ status: 'completed', diagnostics: 250 }) });

    await screen.findByText('host-a.jsonl.gz · line 7');
    expect(screen.getByText('Source record')).toBeTruthy();
    expect(screen.getByText('parse error')).toBeTruthy();
    expect(screen.getByText('Not preserved')).toBeTruthy();
    expect(screen.getByText('missing time')).toBeTruthy();
    expect(screen.getByText('Preserved')).toBeTruthy();
    expect(screen.getByLabelText('Raw input for line 7').textContent).toBe('{"broken":');
    expect(screen.getByText('Raw input shortened for this preview.')).toBeTruthy();
    expect(screen.getByText('Showing the first 2 of 250 diagnostics.')).toBeTruthy();
  });

  it('says so when a preview lists no diagnostics', async () => {
    route('GET /api/imports/job-1/diagnostics', () => json({ total: 0, items: [] }));
    route('GET /api/app-state', () => json(readyState('host-a')));
    renderSetupPage({ initialImport: importJob({ status: 'completed', diagnostics: 1 }) });

    await screen.findByText('No diagnostic details are available.');
    expect(screen.getByRole('heading', { name: 'Import completed with warnings' })).toBeTruthy();
  });
});
