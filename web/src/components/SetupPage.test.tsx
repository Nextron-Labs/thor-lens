// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import type { ComponentProps } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CaseSummary, ImportJob, MCPInfo, ServerAppState } from '../api/types';
import { theme } from '../theme';
import { formatBytes, formatCount } from '../utils/format';
import { SetupPage } from './SetupPage';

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

function renderSetupPage(props: Partial<ComponentProps<typeof SetupPage>> = {}) {
  const onReady = vi.fn();
  render(
    <MantineProvider theme={theme} env="test">
      <SetupPage onReady={onReady} {...props} />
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

function statusTexts(): string[] {
  return screen.queryAllByRole('status').map((element) => element.textContent ?? '');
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
    await screen.findByRole('progressbar', { name: 'reading records: 40 percent' });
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
    // Only the two service-case notices, no form error.
    expect({ alerts: alertTexts(), statuses: statusTexts() }).toEqual({
      alerts: [],
      statuses: [
        expect.stringMatching(/^Active service caseCase other remains available/),
        expect.stringMatching(/^Import is paused while case other is the active service case/),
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
        'The active service-case status could not be refreshed. Controls reflect the last known state. '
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
  async function renderCaseList(cases: CaseSummary[] = [alpha, bravo]) {
    route('GET /api/cases', () => json(cases));
    const rendered = renderSetupPage({ initialTab: 'cases' });
    await screen.findByRole('list', { name: 'Available cases' });
    return rendered;
  }

  it('lists the stored cases', async () => {
    await renderCaseList();
    const rows = within(screen.getByRole('list', { name: 'Available cases' })).getAllByRole('listitem');
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText('alpha')).toBeTruthy();
    expect(within(rows[0]).getByText('File import')).toBeTruthy();
    expect(rows[0].textContent).toContain('120 records → 80 timeline points');
    expect(within(rows[0]).getByText('alpha.jsonl')).toBeTruthy();
    expect(screen.getByRole('tab', { name: /Open case/ }).textContent).toContain('2');
  });

  it('floors the assessment time coverage of a listed case', async () => {
    await renderCaseList([
      { name: 'gamma', removal_token: 'token-gamma', assessment_source_records: 10_000, timed_assessment_records: 9_999 },
      { name: 'delta', removal_token: 'token-delta', assessment_source_records: 8, timed_assessment_records: 2 },
    ]);
    const rows = within(screen.getByRole('list', { name: 'Available cases' })).getAllByRole('listitem');
    expect(rows.map((row) => within(row).getByText(/assessments timed/).textContent)).toEqual([
      `${formatCount(9_999)} / ${formatCount(10_000)} assessments timed (99.9%)`,
      '2 / 8 assessments timed (25.0%)',
    ]);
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
    await screen.findByRole('button', { name: 'Case live is bound to the network receiver and cannot be removed' });
    expect(screen.getByRole<HTMLButtonElement>(
      'button',
      { name: 'Case live is bound to the network receiver and cannot be removed' },
    ).disabled).toBe(true);

    expect(within(sealedRow).getByText('Sealed · host coverage complete')).toBeTruthy();
    expect(within(sealedRow).getByText('1 incomplete attempt retained')).toBeTruthy();
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Remove case sealed' }).disabled).toBe(false);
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
      message: 'Case “other” is the active service case. Return to its analysis or deactivate it before activating another case.',
    },
    {
      name: 'another case became active',
      before: () => json(setupState),
      activate: () => apiFailure(409, 'Conflict', 'a case is already active'),
      after: () => json(readyState('other')),
      message: 'Case “other” became the active service case. Return to its analysis or deactivate it before activating another case.',
    },
    {
      name: 'a conflict ended before the state was read',
      before: () => json(setupState),
      activate: () => apiFailure(409, 'Conflict', 'a case is already active'),
      after: () => json(setupState),
      message: 'Another case was active when this request started. Review the service state and try again.',
    },
    {
      name: 'the server did not activate the case',
      before: () => json(setupState),
      activate: () => json(setupState),
      after: null,
      message: 'The server did not activate the selected case.',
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

  async function confirmRemoval(caseName = 'alpha') {
    fireEvent.click(screen.getByRole('button', { name: `Remove case ${caseName}` }));
    const dialog = await screen.findByRole('dialog', { name: 'Permanently remove case?' });
    expect(within(dialog).getByText(caseName)).toBeTruthy();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Permanently remove case' }));
    await settle();
  }

  function caseNames(): string[] {
    const list = screen.queryByRole('list', { name: 'Available cases' });
    if (!list) return [];
    return within(list).getAllByRole('listitem').map((row) => row.querySelector('p[title]')?.getAttribute('title') ?? '');
  }

  it('removes a case with its confirmation token', async () => {
    await renderCaseList();
    route('DELETE /api/cases/alpha', () => json({ removed_case: 'alpha' }));
    await confirmRemoval();

    const [removal] = requestsTo('DELETE /api/cases/alpha');
    expect(removal.headers.get('If-Match')).toBe('"token-alpha"');
    expect(removal.headers.get('X-THOR-Lens-Request')).toBe('1');
    expect(screen.queryByRole('dialog')).toBeNull();
    expect({ alerts: alertTexts(), statuses: statusTexts() }).toEqual({
      alerts: [],
      statuses: ['Case “alpha” was permanently removed.'],
    });
    expect(document.activeElement).toBe(statusWith('Case “alpha” was permanently removed.'));
    expect(caseNames()).toEqual(['bravo']);
    expect(requestsTo('GET /api/cases')).toHaveLength(1);
  });

  it.each([
    {
      reply: [500, 'Internal Server Error', 'case changed during removal and could not be restored automatically'],
      notice: 'Case “alpha” changed during removal and could not be restored to the case list. Its original files may remain hidden in the cases folder and require manual cleanup. Review the refreshed list before taking further action.',
      listed: ['alpha', 'bravo'],
    },
    {
      reply: [428, 'Precondition Required', 'case removal requires a current case-list confirmation token; refresh the case list and try again'],
      notice: 'Case “alpha” changed after the list was loaded. Nothing was removed. Review the updated case and confirm again.',
      listed: ['alpha', 'bravo'],
    },
    {
      reply: [412, 'Precondition Failed', 'case changed after it was listed; refresh the case list and confirm removal again'],
      notice: 'Case “alpha” changed after the list was loaded. Nothing was removed. Review the updated case and confirm again.',
      listed: ['alpha', 'bravo'],
    },
    {
      reply: [409, 'Conflict', 'case changed while removal was being prepared; no case data was deleted'],
      notice: 'Case “alpha” changed after the list was loaded. Nothing was removed. Review the updated case and confirm again.',
      listed: ['alpha', 'bravo'],
    },
    {
      reply: [500, 'Internal Server Error', 'case was removed from the case list, but some files could not be deleted; manual cleanup may be required'],
      notice: 'Case “alpha” was removed from the list, but some files could not be deleted. Manual cleanup of the cases folder may be required.',
      listed: ['bravo'],
    },
  ] as const)('reports "$reply.2" as a notice and reloads the list', async ({ reply, notice, listed }) => {
    await renderCaseList();
    route('DELETE /api/cases/alpha', () => apiFailure(reply[0], reply[1], reply[2]));
    route('GET /api/cases', () => json(listed.map((name) => (name === 'alpha' ? alpha : bravo))));
    await confirmRemoval();

    expect(screen.queryByRole('dialog')).toBeNull();
    expect({ alerts: alertTexts(), statuses: statusTexts() }).toEqual({ alerts: [], statuses: [notice] });
    expect(document.activeElement).toBe(statusWith(notice));
    expect(requestsTo('GET /api/cases')).toHaveLength(2);
    expect(caseNames()).toEqual(listed);
  });

  it('keeps the dialog open with the reason for any other failure', async () => {
    await renderCaseList();
    route('DELETE /api/cases/alpha', () => apiFailure(409, 'Conflict', 'a case import is currently running'));
    await confirmRemoval();

    const dialog = screen.getByRole('dialog', { name: 'Permanently remove case?' });
    expect(within(dialog).getAllByRole('alert').map((alert) => alert.textContent)).toEqual([
      'This action cannot be undone.',
      'The case could not be removed: API error: 409 Conflict: a case import is currently running',
    ]);
    expect(requestsTo('GET /api/cases')).toHaveLength(1);
    expect(caseNames()).toEqual(['alpha', 'bravo']);

    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('asks for a fresh confirmation when the listed case has no removal token', async () => {
    await renderCaseList([{ name: 'alpha' }, bravo]);
    await confirmRemoval();

    expect(requestsTo('DELETE /api/cases/alpha')).toHaveLength(0);
    expect(screen.queryByRole('dialog')).toBeNull();
    expect({ alerts: alertTexts(), statuses: statusTexts() }).toEqual({
      alerts: [],
      statuses: ['The case list was out of date. Nothing was removed. Review the updated case and confirm again.'],
    });
    expect(requestsTo('GET /api/cases')).toHaveLength(2);
  });

  // The receiver fills a case while no service case is active. Each launcher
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
    await renderCaseList([host, bravo]);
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
    await renderCaseList([alpha, bravo]);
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

describe('SetupPage active service case', () => {
  const activeCase: CaseSummary = { name: 'alpha' };
  const activeMCP = mcpInfo({
    available: true,
    active_case: 'alpha',
    case_activation_id: 'activation-1',
    active_requests: 2,
    active_agent_runs: 1,
  });

  it('deactivates the service case after confirmation', async () => {
    route('GET /api/app-state', () => json({ mode: 'ready', active_case: activeCase, mcp: activeMCP }));
    const { onReady } = renderSetupPage({ initialActiveCase: activeCase, initialMCP: activeMCP });
    await settle();
    // The launcher reports the active case once.
    expect(onReady).toHaveBeenCalledTimes(1);
    expect(onReady).toHaveBeenCalledWith('alpha', 'timeline');
    expect(screen.getByText(/Import is paused while case/)).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Deactivate service case…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Deactivate the active service case?' });
    await settle();
    expect(within(dialog).getByText('2 active MCP requests')).toBeTruthy();
    expect(within(dialog).getByText('1 running AI worker')).toBeTruthy();

    route('POST /api/case/close', () => json({ mode: 'setup', mcp: mcpInfo() }));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Deactivate service case' }));
    await settle();

    expect(requestsTo('POST /api/case/close')[0].headers.get('If-Match')).toBe('"activation-1"');
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.queryByText(/Import is paused while case/)).toBeNull();
    expect(screen.getByRole('heading', { name: 'Start or continue an investigation' })).toBeTruthy();
  });

  it('keeps the dialog open when the service refuses to deactivate', async () => {
    route('GET /api/app-state', () => json({ mode: 'ready', active_case: activeCase, mcp: activeMCP }));
    renderSetupPage({ initialActiveCase: activeCase, initialMCP: activeMCP });
    await settle();

    fireEvent.click(screen.getByRole('button', { name: 'Deactivate service case…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Deactivate the active service case?' });
    route('POST /api/case/close', () => apiFailure(412, 'Precondition Failed', 'the active case changed'));
    fireEvent.click(within(dialog).getByRole('button', { name: 'Deactivate service case' }));
    await settle();

    expect(within(dialog).getByText(
      'The active case could not be closed: API error: 412 Precondition Failed: the active case changed',
    )).toBeTruthy();
    fireEvent.click(within(dialog).getByRole('button', { name: 'Keep service case active' }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.getByText(/Import is paused while case/)).toBeTruthy();
  });

  it('refuses to deactivate a service case that changed after the dialog opened', async () => {
    route('GET /api/app-state', () => json({ mode: 'ready', active_case: activeCase, mcp: activeMCP }));
    renderSetupPage({ initialActiveCase: activeCase, initialMCP: activeMCP });
    await settle();

    const refresh = heldReply();
    route('GET /api/app-state', () => refresh.promise);
    fireEvent.click(screen.getByRole('button', { name: 'Deactivate service case…' }));
    const dialog = await screen.findByRole('dialog', { name: 'Deactivate the active service case?' });
    expect(within(dialog).getByText('Refreshing active MCP requests and AI workers…')).toBeTruthy();
    expect(within(dialog).getByRole<HTMLButtonElement>('button', { name: 'Deactivate service case' }).disabled).toBe(false);

    await act(async () => refresh.resolve(json({
      mode: 'ready',
      active_case: activeCase,
      mcp: { ...activeMCP, case_activation_id: 'activation-2' },
    })));
    await settle();
    expect(within(dialog).queryByText('Refreshing active MCP requests and AI workers…')).toBeNull();
    expect(within(dialog).getByText(/The active service case changed after this confirmation opened/)).toBeTruthy();
    expect(within(dialog).queryByText('2 active MCP requests')).toBeNull();
    expect(within(dialog).getByRole<HTMLButtonElement>('button', { name: 'Deactivate service case' }).disabled).toBe(true);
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
});

describe('SetupPage Connect AI tab', () => {
  it.each([
    { name: 'no MCP status', mcp: undefined, status: ['Status unknown', 'gray'] },
    { name: 'MCP disabled', mcp: { enabled: false }, status: ['Disabled', 'gray'] },
    {
      name: 'a failed activation',
      mcp: { status_reason: 'activation_failed', binding_mode: 'receiver' },
      status: ['Activation failed', 'red'],
    },
    {
      name: 'a deactivated receiver binding',
      mcp: { status_reason: 'deactivated', binding_mode: 'receiver' },
      status: ['Deactivated', 'orange'],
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
      name: 'no service case',
      mcp: { status_reason: 'waiting_for_service_case', binding_mode: 'manual' },
      status: ['Waiting for service case', 'gray'],
    },
  ] as Array<{ name: string; mcp?: Partial<MCPInfo>; status: string[] }>)('labels $name', async ({ mcp, status }) => {
    route('GET /api/app-state', () => json({ ...setupState, mcp: mcp && mcpInfo(mcp) }));
    renderSetupPage({ initialMCP: mcp && mcpInfo(mcp) });
    await settle();

    const badge = screen.getByRole('tab', { name: /Connect AI/ }).querySelector('.mantine-Badge-root')!;
    expect([
      badge.textContent,
      /--badge-color:\s*var\(--mantine-color-([a-zA-Z]+)/.exec(badge.getAttribute('style') ?? '')?.[1],
    ]).toEqual(status);
  });
});
