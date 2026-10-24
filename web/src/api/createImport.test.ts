import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createImport } from './client';

// The browser upload of createImport through a fake XMLHttpRequest that
// records what is sent and ends the way the test says.
class FakeXMLHttpRequest extends EventTarget {
  static sent: FakeXMLHttpRequest[] = [];

  readonly upload = new EventTarget();
  responseType = '';
  response: unknown = null;
  status = 0;
  statusText = '';
  aborted = false;

  open() {}

  setRequestHeader() {}

  send() {
    FakeXMLHttpRequest.sent.push(this);
  }

  // Like the browser's: abort ends the request at once, then loadend.
  abort() {
    this.aborted = true;
    this.end('abort');
  }

  respond(status: number, response: unknown) {
    this.status = status;
    this.response = response;
    this.end('load');
  }

  private end(type: 'load' | 'abort') {
    this.dispatchEvent(new Event(type));
    this.dispatchEvent(new Event('loadend'));
  }
}

const upload = (signal?: AbortSignal) => createImport({
  files: [new File(['{}'], 'host-a.jsonl')],
  caseName: 'host-a',
  logTimezone: 'UTC',
  signal,
});

beforeEach(() => {
  FakeXMLHttpRequest.sent = [];
  vi.stubGlobal('XMLHttpRequest', FakeXMLHttpRequest);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('createImport', () => {
  it('aborts the upload when its signal aborts', async () => {
    const controller = new AbortController();
    const result = upload(controller.signal);
    expect(FakeXMLHttpRequest.sent).toHaveLength(1);

    controller.abort();
    await expect(result).rejects.toMatchObject({ name: 'AbortError' });
    expect(FakeXMLHttpRequest.sent[0].aborted).toBe(true);
  });

  it('sends nothing for a signal that has already aborted', async () => {
    await expect(upload(AbortSignal.abort())).rejects.toMatchObject({ name: 'AbortError' });
    expect(FakeXMLHttpRequest.sent).toHaveLength(0);
  });

  it('lets go of the signal once the upload has ended', async () => {
    const controller = new AbortController();
    const result = upload(controller.signal);
    FakeXMLHttpRequest.sent[0].respond(202, { id: 'job-1' });
    await expect(result).resolves.toEqual({ id: 'job-1' });

    controller.abort();
    expect(FakeXMLHttpRequest.sent[0].aborted).toBe(false);
  });
});
