// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import { theme } from '../theme';
import { HistogramResizeHandle } from './HistogramResizeHandle';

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

afterEach(() => {
  cleanup();
});

describe('HistogramResizeHandle', () => {
  // WCAG 2.5.8 asks for 24 px. jsdom lays nothing out, so the sizes are the
  // ones the handle declares: a 24 px target around the 4 px line, which
  // takes no more room under the chart than before.
  it('gives the height handle a 24 px target around its line', () => {
    render(
      <MantineProvider theme={theme} defaultColorScheme="dark">
        <HistogramResizeHandle histogramHeight={120} setHistogramHeight={() => {}} />
      </MantineProvider>,
    );
    const { style } = screen.getByRole('separator', { name: 'Resize timeline height' });
    const px = (value: string) => Number.parseFloat(value || '0');

    expect(px(style.height)).toBe(24);
    expect(px(style.height) - px(style.paddingTop) - px(style.paddingBottom)).toBe(4);
    expect(px(style.height) + px(style.marginTop) + px(style.marginBottom)).toBe(6);
  });
});
