// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { tokenAssignment } from '../utils/tokenAssignment';
import { AccessTokenField } from './AccessTokenField';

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

function renderField() {
  render(
    <MantineProvider env="test">
      <AccessTokenField variable="THORLENS_AUTH_TOKEN" />
    </MantineProvider>,
  );
}

describe('tokenAssignment', () => {
  it('quotes the token for the shell', () => {
    expect(tokenAssignment('posix', 'THORLENS_AUTH_TOKEN', 'abc-DEF_123')).toBe("export THORLENS_AUTH_TOKEN='abc-DEF_123'");
    expect(tokenAssignment('powershell', 'THORLENS_AUTH_TOKEN', 'abc-DEF_123')).toBe("$env:THORLENS_AUTH_TOKEN = 'abc-DEF_123'");
    // A token someone chose may hold characters a shell reads.
    expect(tokenAssignment('posix', 'T', "it's$HOME`x`")).toBe("export T='it'\\''s$HOME`x`'");
    expect(tokenAssignment('powershell', 'T', "it's$HOME")).toBe("$env:T = 'it''s$HOME'");
  });
});

describe('AccessTokenField', () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it('loads the token only when asked and offers the command for either shell', async () => {
    const send = vi.fn<(input: RequestInfo | URL) => Promise<Response>>(async () => new Response(
      JSON.stringify({ token: 'test-access-token-0001', variable: 'THORLENS_AUTH_TOKEN' }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    ));
    vi.stubGlobal('fetch', send);
    renderField();
    expect(send).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Show access token' }));
    expect(await screen.findByText('test-access-token-0001')).toBeTruthy();
    expect(send.mock.calls[0][0]).toBe('/api/access-token');
    expect(screen.getByText("export THORLENS_AUTH_TOKEN='test-access-token-0001'")).toBeTruthy();

    fireEvent.click(screen.getByRole('radio', { name: 'PowerShell' }));
    expect(screen.getByText("$env:THORLENS_AUTH_TOKEN = 'test-access-token-0001'")).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Hide' }));
    expect(screen.queryByText('test-access-token-0001')).toBeNull();
  });

  it('says why the token could not be shown', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      JSON.stringify({ error: 'this THOR Lens service has no access token' }),
      { status: 404, statusText: 'Not Found', headers: { 'Content-Type': 'application/json' } },
    )));
    renderField();

    fireEvent.click(screen.getByRole('button', { name: 'Show access token' }));
    expect((await screen.findByRole('alert')).textContent).toContain('this THOR Lens service has no access token');
  });
});
