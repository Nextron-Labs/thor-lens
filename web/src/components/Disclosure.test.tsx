// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import { theme } from '../theme';
import { Disclosure } from './Disclosure';

beforeAll(() => {
  // Mantine needs a browser API that jsdom does not implement.
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: false,
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
    }),
  });
});

afterEach(cleanup);

function renderDisclosure(props: Partial<React.ComponentProps<typeof Disclosure>> = {}) {
  render(
    <MantineProvider theme={theme} env="test">
      <Disclosure label="Details" {...props}>
        <p>Figures</p>
      </Disclosure>
    </MantineProvider>,
  );
  return screen.getByRole('button', { name: 'Details' });
}

describe('Disclosure', () => {
  it('starts closed, names what it controls and opens on a click', () => {
    const control = renderDisclosure();
    const content = screen.getByText('Figures');
    const region = document.getElementById(control.getAttribute('aria-controls')!);
    // A closed section is not shown, to a screen reader either.
    const hidden = () => region?.getAttribute('aria-hidden') === 'true' && region.style.visibility === 'hidden';
    expect(region?.contains(content)).toBe(true);
    expect({ expanded: control.getAttribute('aria-expanded'), hidden: hidden() })
      .toEqual({ expanded: 'false', hidden: true });

    fireEvent.click(control);
    expect({ expanded: control.getAttribute('aria-expanded'), hidden: hidden() })
      .toEqual({ expanded: 'true', hidden: false });

    fireEvent.click(control);
    expect(control.getAttribute('aria-expanded')).toBe('false');
  });

  it('starts open on request and keeps its actions beside the control', () => {
    const control = renderDisclosure({ defaultOpen: true, actions: <button type="button">Open section</button> });
    expect(control.getAttribute('aria-expanded')).toBe('true');
    expect(screen.getByText('Figures')).toBeTruthy();
    expect(control.parentElement?.contains(screen.getByRole('button', { name: 'Open section' }))).toBe(true);
  });
});
