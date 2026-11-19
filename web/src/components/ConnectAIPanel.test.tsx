// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi, type Mock } from 'vitest';
import type { MCPInfo } from '../api/types';
import { theme } from '../theme';
import { ConnectAIPanel } from './ConnectAIPanel';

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

const info: MCPInfo = {
  enabled: true,
  available: true,
  endpoint: 'http://127.0.0.1:8080/mcp',
  transport: 'streamable-http',
  local_only: true,
  authentication: 'none',
  server_name: 'THOR Lens MCP',
  version: '1.0.0',
  tool_count: 30,
  resource_count: 2,
  active_case: 'alpha',
};

let writeText: Mock<(text: string) => Promise<void>>;

// Without a clipboard, navigator has no clipboard property at all, as in a
// browser outside a secure context.
function setClipboard(clipboard: { writeText: (text: string) => Promise<void> } | undefined) {
  if (clipboard) {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: clipboard });
  } else {
    delete (navigator as { clipboard?: unknown }).clipboard;
  }
}

beforeEach(() => {
  writeText = vi.fn(async () => {});
  setClipboard({ writeText });
});

afterEach(() => {
  cleanup();
  setClipboard(undefined);
  vi.restoreAllMocks();
});

function renderPanel(overrides: Partial<MCPInfo> = {}) {
  render(
    <MantineProvider theme={theme} env="test">
      <ConnectAIPanel info={{ ...info, ...overrides }} />
    </MantineProvider>,
  );
}

function openRemoteGuide() {
  fireEvent.click(screen.getByRole('button', { name: 'Connect from another system' }));
}

function type(label: string, value: string) {
  fireEvent.change(screen.getByRole('textbox', { name: label }), { target: { value } });
}

// The copy control sits next to the text it copies. The first match in
// document order is the one outside the collapsed remote guide.
function copyControlFor(text: string | RegExp): HTMLButtonElement {
  return within(screen.getAllByText(text)[0].parentElement!).getByRole('button') as HTMLButtonElement;
}

const SSH_COMMAND = /^ssh -N /;
const SSH_CONFIG = /^Host thor-lens/;

describe('ConnectAIPanel without an open case', () => {
  // A failed activation is an alert, which a screen reader reads at once;
  // the other reasons are status messages, read when the user is idle.
  it.each<[MCPInfo['status_reason'], string, string]>([
    [
      'activation_failed',
      'alert',
      'THOR Lens could not open the receiver case automatically. Review the service log before relying on AI queries.',
    ],
    [
      'waiting_for_first_batch',
      'status',
      'The receiver is waiting for its first committed batch. THOR Lens will open that case for MCP automatically; no browser action is required.',
    ],
    [
      'deactivated',
      'status',
      'The case was closed, so MCP has no data source. Open a case to restore access. Automatic receiver following stays paused until THOR Lens restarts.',
    ],
    [
      'waiting_for_service_case',
      'status',
      'Open or import a case first. Connection details are available now, but evidence tools need an open case.',
    ],
  ])('explains %s with the %s role', (statusReason, role, message) => {
    renderPanel({ active_case: '', available: false, status_reason: statusReason });
    expect(screen.getByText(message).closest('[role]')?.getAttribute('role')).toBe(role);
  });
});

describe('ConnectAIPanel SSH tunnel', () => {
  it('keeps the SSH command and config uncopyable until the user and host are entered', async () => {
    renderPanel();
    openRemoteGuide();

    expect(screen.getByText(SSH_COMMAND).textContent).toContain('<SSH_USER>@<THOR_LENS_HOST>');
    expect(copyControlFor(SSH_COMMAND).disabled).toBe(true);

    type('SSH user', 'analyst');
    expect(screen.getByText(SSH_COMMAND).textContent).toContain('analyst@<THOR_LENS_HOST>');
    expect(copyControlFor(SSH_COMMAND).disabled).toBe(true);

    fireEvent.click(screen.getByRole('radio', { name: 'SSH config' }));
    expect(screen.getByText(SSH_CONFIG).textContent).toContain('HostName <THOR_LENS_HOST>');
    expect(copyControlFor(SSH_CONFIG).disabled).toBe(true);

    type('THOR Lens host or IP', 'thorlens-host');
    expect(copyControlFor(SSH_CONFIG).disabled).toBe(false);
    fireEvent.click(screen.getByRole('radio', { name: 'One-time command' }));
    expect(copyControlFor(SSH_COMMAND).disabled).toBe(false);
    await act(async () => {
      fireEvent.click(copyControlFor(SSH_COMMAND));
    });
    expect(writeText).toHaveBeenCalledWith(
      'ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8080:127.0.0.1:8080 analyst@thorlens-host',
    );
  });

  it('gives the client setup command for the tunnel endpoint', () => {
    renderPanel();
    openRemoteGuide();
    type('Local tunnel port', '18080');

    // The local client keeps the server endpoint; the remote client gets the tunnel.
    expect(screen.getByText('codex mcp add thor-lens --url http://127.0.0.1:8080/mcp')).toBeTruthy();
    expect(screen.getByText('codex mcp add thor-lens --url http://127.0.0.1:18080/mcp')).toBeTruthy();

    fireEvent.click(screen.getByRole('radio', { name: 'Claude Code' }));
    expect(screen.getByText(
      'claude mcp add --transport http --scope project thor-lens http://127.0.0.1:18080/mcp',
    )).toBeTruthy();
  });

  it('removes the brackets of an IPv6 host, which ssh would keep', () => {
    renderPanel();
    openRemoteGuide();
    type('SSH user', 'analyst');
    type('THOR Lens host or IP', '[2001:db8::1]');

    expect(screen.getByText(SSH_COMMAND).textContent).toMatch(/ analyst@2001:db8::1$/);
    expect(copyControlFor(SSH_COMMAND).disabled).toBe(false);
    fireEvent.click(screen.getByRole('radio', { name: 'SSH config' }));
    expect(screen.getByText(SSH_CONFIG).textContent).toContain('HostName 2001:db8::1\n');
  });

  it('refuses a bracket inside a host name', () => {
    renderPanel();
    openRemoteGuide();
    type('SSH user', 'analyst');
    type('THOR Lens host or IP', 'thor]lens');

    expect(screen.getByText('Enter a hostname or IP address without spaces')).toBeTruthy();
    expect(copyControlFor(SSH_COMMAND).disabled).toBe(true);
  });
});

describe('ConnectAIPanel with an access token', () => {
  it('gives every client the token as a bearer token from the environment', () => {
    renderPanel({ authentication: 'token' });

    expect(screen.getByText('Access token')).toBeTruthy();
    expect(screen.getAllByText(
      'codex mcp add thor-lens --url http://127.0.0.1:8080/mcp --bearer-token-env-var THORLENS_AUTH_TOKEN',
    ).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole('radio', { name: 'Claude Code' }));
    expect(screen.getAllByText(
      "claude mcp add --transport http --scope project thor-lens http://127.0.0.1:8080/mcp --header 'Authorization: Bearer ${THORLENS_AUTH_TOKEN}'",
    ).length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole('radio', { name: 'Other client' }));
    const generic = JSON.parse(screen.getAllByText(/"mcpServers"/)[0].textContent!);
    expect(generic.mcpServers['thor-lens']).toEqual({
      type: 'http',
      url: 'http://127.0.0.1:8080/mcp',
      headers: { Authorization: 'Bearer ${THORLENS_AUTH_TOKEN}' },
    });
    // Step 1 says where the token comes from and shows the command that sets it.
    expect(screen.getByRole('region', { name: 'Step 1: Put the access token into your terminal' }).textContent)
      .toContain("export THORLENS_AUTH_TOKEN='<access token>'");
    expect(screen.getByRole('region', { name: 'Step 3: Check the connection' }).textContent)
      .toContain('run the command of step 1 there and start the client again');
  });

  it('sends no header and shows no token note without a token', () => {
    renderPanel();

    expect(screen.getAllByText('codex mcp add thor-lens --url http://127.0.0.1:8080/mcp').length).toBeGreaterThan(0);
    expect(screen.queryByText(/Set the environment variable/)).toBeNull();
  });

  it('gives the tunnel command the token as well', () => {
    renderPanel({ authentication: 'token' });
    openRemoteGuide();
    type('Local tunnel port', '18080');

    expect(screen.getAllByText(
      'codex mcp add thor-lens --url http://127.0.0.1:18080/mcp --bearer-token-env-var THORLENS_AUTH_TOKEN',
    ).length).toBeGreaterThan(0);
  });
});

describe('ConnectAIPanel reached over the network', () => {
  const originalLocation = window.location;

  afterEach(() => {
    Object.defineProperty(window, 'location', { configurable: true, value: originalLocation });
  });

  function openedAt(url: string) {
    Object.defineProperty(window, 'location', { configurable: true, value: new URL(url) });
  }

  it('names the endpoint by the host this page was opened under', () => {
    openedAt('http://lens.example.org:8080/');
    renderPanel({ local_only: false, authentication: 'token' });

    expect(screen.getAllByText('http://lens.example.org:8080/mcp').length).toBeGreaterThan(0);
    expect(screen.getByText('Network reachable')).toBeTruthy();
    expect(screen.getByText(
      'codex mcp add thor-lens --url http://lens.example.org:8080/mcp --bearer-token-env-var THORLENS_AUTH_TOKEN',
    )).toBeTruthy();
  });

  it('keeps the port of a separate MCP listener', () => {
    openedAt('http://lens.example.org:8080/');
    renderPanel({ local_only: false, endpoint: 'http://127.0.0.1:9091/mcp' });

    expect(screen.getAllByText('http://lens.example.org:9091/mcp').length).toBeGreaterThan(0);
  });

  it('keeps the loopback endpoint of a service that only this system reaches', () => {
    openedAt('http://lens.example.org:8080/');
    renderPanel({ local_only: true });

    expect(screen.getAllByText('http://127.0.0.1:8080/mcp').length).toBeGreaterThan(0);
  });

  it('keeps the loopback endpoint when the page itself was opened on loopback', () => {
    renderPanel({ local_only: false });

    expect(screen.getAllByText('http://127.0.0.1:8080/mcp').length).toBeGreaterThan(0);
  });
});

describe('ConnectAIPanel copy feedback', () => {
  it('confirms a copied endpoint', async () => {
    renderPanel();
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy MCP endpoint' }));
    });
    expect(writeText).toHaveBeenCalledWith('http://127.0.0.1:8080/mcp');
    expect(screen.getByRole('button', { name: 'MCP endpoint copied' })).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('reports an endpoint the browser refused to copy', async () => {
    writeText.mockRejectedValue(new DOMException('Write permission denied.', 'NotAllowedError'));
    renderPanel();
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Copy MCP endpoint' }));
    });
    await waitFor(() => expect(screen.getByRole('alert').textContent)
      .toBe('The MCP endpoint could not be copied automatically. Select and copy it manually.'));
  });

  it('reports a setup command that cannot be copied outside a secure context', async () => {
    // Plain HTTP on a non-loopback host has no navigator.clipboard.
    setClipboard(undefined);
    renderPanel();
    await act(async () => {
      fireEvent.click(copyControlFor('codex mcp add thor-lens --url http://127.0.0.1:8080/mcp'));
    });
    await waitFor(() => expect(screen.getByRole('alert').textContent)
      .toMatch(/could not be copied automatically\. Select and copy it manually\.$/));
  });
});

describe('ConnectAIPanel MCP status', () => {
  // The badges beside the panel title.
  function headerBadges(): Array<[string, string | undefined]> {
    const title = screen.getByRole('heading', { name: 'Connect an AI assistant' });
    const header = title.closest('.mantine-Group-root')!.parentElement!;
    return [...header.querySelectorAll('.mantine-Badge-root')].map((badge) => [
      badge.textContent ?? '',
      /--badge-color:\s*var\(--mantine-color-([a-zA-Z]+)/.exec(badge.getAttribute('style') ?? '')?.[1],
    ]);
  }

  // The lines below a fact's label.
  function fact(label: string): string[] | undefined {
    const element = screen.queryByText(label, { selector: 'p' });
    return element
      ? [...element.parentElement!.children].slice(1).map((line) => line.textContent ?? '')
      : undefined;
  }

  it.each([
    {
      name: 'no MCP status',
      mcp: undefined,
      status: ['Status unknown', 'gray'],
      binding: ['Current case'],
      source: ['No case open'],
    },
    {
      name: 'MCP disabled',
      mcp: { enabled: false },
      status: ['Disabled', 'gray'],
    },
    {
      name: 'a failed activation',
      mcp: { active_case: '', available: false, status_reason: 'activation_failed', binding_mode: 'receiver' },
      status: ['Opening failed', 'red'],
      binding: ['Follows receiver'],
      source: ['No case open'],
    },
    {
      name: 'a deactivated receiver binding',
      mcp: { active_case: '', available: false, status_reason: 'deactivated', binding_mode: 'receiver' },
      status: ['Case closed', 'orange'],
      binding: ['Receiver following paused'],
      source: ['No case open'],
    },
    {
      name: 'MCP ready',
      mcp: { binding_mode: 'manual', active_requests: 2, active_agent_runs: 1 },
      status: ['Ready', 'green'],
      binding: ['Follows the open case'],
      source: ['alpha', '2 active MCP requests · 1 running AI worker'],
    },
    {
      name: 'an active case MCP does not serve',
      mcp: { available: false, active_requests: 1, active_agent_runs: 0 },
      status: ['Check connection', 'orange'],
      binding: ['Current case'],
      source: ['alpha', '1 active MCP request · 0 running AI workers'],
    },
    {
      name: 'the first receiver batch',
      mcp: { active_case: '', available: false, status_reason: 'waiting_for_first_batch', binding_mode: 'receiver' },
      status: ['Waiting for receiver data', 'blue'],
      binding: ['Follows receiver'],
      source: ['No case open'],
    },
    {
      name: 'no open case',
      mcp: { active_case: '', available: false, status_reason: 'waiting_for_service_case', binding_mode: 'manual' },
      status: ['Waiting for a case', 'gray'],
      binding: ['Follows the open case'],
      source: ['No case open'],
    },
  ])('shows $name', ({ mcp, status, binding, source }) => {
    render(
      <MantineProvider theme={theme} env="test">
        <ConnectAIPanel info={mcp ? { ...info, ...mcp } as MCPInfo : undefined} />
      </MantineProvider>,
    );

    expect({
      status: headerBadges().slice(-1)[0],
      binding: fact('Case binding'),
      source: fact('MCP data source'),
    }).toEqual({ status, binding, source });
  });
});
