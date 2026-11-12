// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { getAgentRun, listAgentRuns, saveAgentConfig, startAgentRun, stopAgentRun } from './agents';
import { bindCaseAPIToAppState } from './client';
import type { AgentConfig, AgentRun, MCPInfo, ServerAppState } from './types';

type Answer = Response | Error;

let answers: Answer[];
let sent: Array<{ method: string; url: string; headers: Headers }>;

function json(body: unknown, status = 200, statusText = 'OK'): Response {
  return new Response(JSON.stringify(body), {
    status,
    statusText,
    headers: { 'Content-Type': 'application/json' },
  });
}

beforeEach(() => {
  answers = [];
  sent = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    sent.push({
      method: (init.method ?? 'GET').toUpperCase(),
      url: String(input),
      headers: new Headers(init.headers),
    });
    const answer = answers.shift() ?? json({});
    if (answer instanceof Error) throw answer;
    return answer;
  }));
});

afterEach(() => {
  bindCaseAPIToAppState({ mode: 'setup' });
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('agents API client', () => {
  it('returns the JSON body of a successful request', async () => {
    const runs = [{ run_id: 'r1' }] as AgentRun[];
    answers.push(json(runs));

    await expect(listAgentRuns('running')).resolves.toEqual(runs);
    expect(sent.map(({ method, url }) => `${method} ${url}`)).toEqual(['GET /api/agents/runs?status=running']);
  });

  it('reports the status and the server error of a failed request', async () => {
    answers.push(json({ error: 'run not found' }, 404, 'Not Found'));
    await expect(getAgentRun('r1')).rejects.toThrow('API error: 404 Not Found: run not found');

    answers.push(new Response('<html>proxy error</html>', { status: 502, statusText: 'Bad Gateway' }));
    await expect(getAgentRun('r1')).rejects.toThrow(/^API error: 502 Bad Gateway$/);
  });

  it('resolves a request without a result and reports its failure', async () => {
    answers.push(new Response(null, { status: 204 }));
    await expect(stopAgentRun('r1')).resolves.toBeUndefined();

    answers.push(json({ error: 'run is not active' }, 409, 'Conflict'));
    await expect(stopAgentRun('r1')).rejects.toThrow('API error: 409 Conflict: run is not active');
    expect(sent.map(({ method, url }) => `${method} ${url}`)).toEqual([
      'POST /api/agents/runs/r1/stop',
      'POST /api/agents/runs/r1/stop',
    ]);
  });

  it('repeats a GET once after a network error, and nothing else', async () => {
    vi.useFakeTimers();
    answers.push(new TypeError('Failed to fetch'), json([]));
    const runs = listAgentRuns();
    await vi.advanceTimersByTimeAsync(150);
    await expect(runs).resolves.toEqual([]);

    answers.push(new TypeError('Failed to fetch'));
    await expect(startAgentRun({ scenario_path: 'triage.yaml' })).rejects.toThrow('Failed to fetch');
    expect(sent.map(({ method, url }) => `${method} ${url}`)).toEqual([
      'GET /api/agents/runs',
      'GET /api/agents/runs',
      'POST /api/agents/runs',
    ]);
  });

  it('sends the body and the active case binding', async () => {
    bindCaseAPIToAppState({
      mode: 'ready',
      active_case: { name: 'case1' },
      mcp: { case_activation_id: 'act-1' } as MCPInfo,
    } as ServerAppState);
    answers.push(json({ status: 'saved' }));

    await expect(saveAgentConfig({ default_provider: 'ollama' } as AgentConfig)).resolves.toEqual({ status: 'saved' });
    expect(sent[0].method).toBe('POST');
    expect(sent[0].headers.get('Content-Type')).toBe('application/json');
    expect(sent[0].headers.get('Thor-Lens-Case-Activation-ID')).toBe('act-1');
  });
});
