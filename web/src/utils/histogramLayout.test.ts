import { describe, expect, it } from 'vitest';
import { bucketIndexAtX, histogramBarsWidth, histogramBarWidth, maxBarsForWidth } from './histogramLayout';

describe('maxBarsForWidth', () => {
  it.each([
    [800, 264],
    [13, 2],
    [12, 1],
    [8, 1],
    [0, 1],
  ])('fits %d px with bars of 2 px and gaps of 1 px: %d', (width, bars) => {
    expect(maxBarsForWidth(width)).toBe(bars);
  });
});

describe('histogramBarWidth', () => {
  it.each([
    [4, 800, 24],
    [48, 800, (792 - 47) / 48],
    [400, 800, 2],
    [4, 0, 2],
    [0, 800, 16],
  ])('sizes %d bars in %d px to %d px', (count, width, barWidth) => {
    expect(histogramBarWidth(count, width)).toBe(barWidth);
  });
});

describe('histogramBarsWidth', () => {
  it.each([
    [4, 24, 99],
    [1, 24, 24],
    [0, 16, 0],
  ])('spans %d bars of %d px over %d px', (count, barWidth, width) => {
    expect(histogramBarsWidth(count, barWidth)).toBe(width);
  });
});

describe('bucketIndexAtX', () => {
  // Four bars of 24 px with 1 px gaps, centred in 800 px: the first starts
  // at 4 + (792 - 99) / 2 = 350.5 px.
  it.each([
    [350.5, 0],
    [375.4, 0],
    [375.5, 1],
    [449.4, 3],
    [0, 0],
    [800, 3],
  ])('finds the bar at %d px: %d', (x, index) => {
    expect(bucketIndexAtX(x, 800, 4, 24)).toBe(index);
  });

  it('reads bars that fill the chart from its padding', () => {
    const barWidth = histogramBarWidth(48, 800);

    expect(bucketIndexAtX(4, 800, 48, barWidth)).toBe(0);
    expect(bucketIndexAtX(4 + 10 * (barWidth + 1), 800, 48, barWidth)).toBe(10);
    expect(bucketIndexAtX(796, 800, 48, barWidth)).toBe(47);
  });

  // One bar of 24 px, centred in 800 px, starts at 4 + (792 - 24) / 2 = 388 px.
  it.each([
    [388, 0],
    [400, 0],
    [0, 0],
    [800, 0],
  ])('finds the single bar from %d px', (x, index) => {
    expect(bucketIndexAtX(x, 800, 1, 24)).toBe(index);
  });

  it('reads as many bars as fit the chart', () => {
    const count = maxBarsForWidth(800);
    const barWidth = histogramBarWidth(count, 800);

    expect(histogramBarsWidth(count, barWidth)).toBeCloseTo(792);
    expect(bucketIndexAtX(4, 800, count, barWidth)).toBe(0);
    expect(bucketIndexAtX(4 + 100 * (barWidth + 1) + 1, 800, count, barWidth)).toBe(100);
    expect(bucketIndexAtX(795.9, 800, count, barWidth)).toBe(count - 1);
  });

  // More bars than fit keep their 2 px and overflow both edges of the chart
  // alike, because the chart centres them: 400 bars span 1,199 px, so the
  // first starts at 4 + (792 - 1199) / 2 = -199.5 px.
  it.each([
    [4, 67],
    [400, 199],
    [796, 331],
    [-1000, 0],
    [2000, 399],
  ])('finds the bar at %d px when the bars overflow the chart: %d', (x, index) => {
    expect(bucketIndexAtX(x, 800, 400, histogramBarWidth(400, 800))).toBe(index);
  });
});
