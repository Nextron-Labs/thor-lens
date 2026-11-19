// @vitest-environment jsdom
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { SignOutButton } from './SignOutButton';
import { TokenAccessContext } from '../utils/operatingModeContext';

beforeAll(() => {
  // Mantine needs a browser API that jsdom does not implement.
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
});

function renderButton(tokenAccess: boolean, onSignedOut = vi.fn()) {
  render(
    <MantineProvider>
      <TokenAccessContext.Provider value={tokenAccess}>
        <SignOutButton onSignedOut={onSignedOut} />
      </TokenAccessContext.Provider>
    </MantineProvider>,
  );
  return onSignedOut;
}

describe('SignOutButton', () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it('asks the service to take the cookie back and then leaves the page', async () => {
    const send = vi.fn(async () => new Response(null, { status: 200 }));
    vi.stubGlobal('fetch', send);
    const onSignedOut = renderButton(true);

    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));

    await waitFor(() => expect(onSignedOut).toHaveBeenCalledTimes(1));
    // fetch names the origin; a form on this page would post "Origin: null".
    expect(send).toHaveBeenCalledWith('/sign-out', { method: 'POST', redirect: 'manual' });
  });

  it('stays on the page and says so when the service does not answer', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(null, { status: 403, statusText: 'Forbidden' })));
    const onSignedOut = renderButton(true);

    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));

    expect(await screen.findByRole('button', { name: 'Sign out failed. Try again' })).toBeTruthy();
    expect(onSignedOut).not.toHaveBeenCalled();
  });

  it('shows nothing on a THOR Lens without an access token', () => {
    renderButton(false);
    expect(screen.queryByRole('button', { name: /Sign out/ })).toBeNull();
  });
});
