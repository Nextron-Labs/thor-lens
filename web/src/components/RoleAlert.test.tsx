// @vitest-environment jsdom
import { createRef } from 'react';
import { MantineProvider } from '@mantine/core';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import { theme } from '../theme';
import { RoleAlert } from './RoleAlert';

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
});

afterEach(cleanup);

describe('RoleAlert', () => {
  it('renders the role it is given, named by its title', () => {
    const ref = createRef<HTMLDivElement>();
    render(
      <MantineProvider theme={theme} env="test">
        <RoleAlert ref={ref} role="status" title="Import paused" color="orange">
          Case bravo is active.
        </RoleAlert>
      </MantineProvider>,
    );

    const status = screen.getByRole('status', { name: 'Import paused' });
    expect({
      text: status.textContent,
      alerts: screen.queryAllByRole('alert').length,
      ref: ref.current === status,
      // Still Mantine's Alert.
      classes: status.className.includes('mantine-Alert-root'),
    }).toEqual({ text: 'Import pausedCase bravo is active.', alerts: 0, ref: true, classes: true });
  });

  it('is an alert without a role', () => {
    render(
      <MantineProvider theme={theme} env="test">
        <RoleAlert color="red">The case could not be removed.</RoleAlert>
      </MantineProvider>,
    );

    expect(screen.getByRole('alert').textContent).toBe('The case could not be removed.');
  });
});
