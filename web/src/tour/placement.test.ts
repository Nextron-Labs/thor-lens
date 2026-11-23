// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { anchorRect, nextStepOnScreen, placeCallout, visibleRect } from './placement';
import type { TourAnchor, TourStep } from './tours';

const WINDOW = { width: 1440, height: 900 };
const CALLOUT = { width: 340, height: 180 };

// jsdom lays nothing out: an element has the box the test gives it, and none
// while it is hidden.
function placeElement(anchor: string, box: { left: number; top: number; width: number; height: number } | null) {
  const element = document.createElement('div');
  element.setAttribute('data-tour', anchor);
  document.body.append(element);
  vi.spyOn(element, 'getClientRects').mockReturnValue((box ? [box] : []) as unknown as DOMRectList);
  vi.spyOn(element, 'getBoundingClientRect').mockReturnValue({
    left: box?.left ?? 0,
    top: box?.top ?? 0,
    right: (box?.left ?? 0) + (box?.width ?? 0),
    bottom: (box?.top ?? 0) + (box?.height ?? 0),
    width: box?.width ?? 0,
    height: box?.height ?? 0,
  } as DOMRect);
  return element;
}

afterEach(() => {
  document.body.replaceChildren();
  vi.restoreAllMocks();
});

describe('the place of a step', () => {
  it('is the part of the element the window shows', () => {
    const element = placeElement('toolbar', { left: -20, top: 860, width: 400, height: 100 });
    expect(visibleRect(element, WINDOW)).toEqual({ left: 0, top: 860, width: 380, height: 40 });
  });

  it('is none for a hidden element and for one outside the window', () => {
    expect(visibleRect(placeElement('toolbar', null), WINDOW)).toBeNull();
    expect(visibleRect(placeElement('toolbar', { left: 0, top: 950, width: 100, height: 40 }), WINDOW)).toBeNull();
    expect(visibleRect(placeElement('toolbar', { left: 0, top: 0, width: 0, height: 0 }), WINDOW)).toBeNull();
  });

  it('is only what the pane the element scrolls in shows', () => {
    // Two findings in the Reasons tab: the first is scrolled out at the top
    // of the pane, the second is cut by its lower edge.
    const pane = document.createElement('div');
    pane.style.overflowY = 'auto';
    document.body.append(pane);
    vi.spyOn(pane, 'getClientRects').mockReturnValue([{}] as unknown as DOMRectList);
    vi.spyOn(pane, 'getBoundingClientRect').mockReturnValue({ left: 900, top: 200, right: 1400, bottom: 800 } as DOMRect);
    const above = placeElement('reason-mute', { left: 920, top: 150, width: 120, height: 22 });
    const cut = placeElement('reason-mute', { left: 920, top: 790, width: 120, height: 22 });
    pane.append(above, cut);

    expect(visibleRect(above, WINDOW)).toBeNull();
    expect(visibleRect(cut, WINDOW)).toEqual({ left: 920, top: 790, width: 120, height: 10 });
    expect(anchorRect('reason-mute', WINDOW)).toEqual({ left: 920, top: 790, width: 120, height: 10 });
  });

  it('is the first element on screen when several carry the anchor', () => {
    // The filters stand in a closed drawer and in the panel.
    placeElement('timeline-filters', null);
    placeElement('timeline-filters', { left: 0, top: 300, width: 240, height: 500 });
    expect(anchorRect('timeline-filters', WINDOW)).toEqual({ left: 0, top: 300, width: 240, height: 500 });
    expect(anchorRect('timeline-table', WINDOW)).toBeNull();
  });
});

describe('the next step', () => {
  const steps = (['toolbar', 'timeline-histogram', 'timeline-filters', 'timeline-table'] as TourAnchor[])
    .map((anchor): TourStep => ({ anchor, title: anchor, text: anchor }));
  const without = (...missing: TourAnchor[]) => (anchor: TourAnchor) => !missing.includes(anchor);

  it('leaves out a step whose place is not on screen, forwards and backwards', () => {
    expect(nextStepOnScreen(steps, 0, 1, without())).toBe(0);
    expect(nextStepOnScreen(steps, 1, 1, without('timeline-histogram', 'timeline-filters'))).toBe(3);
    expect(nextStepOnScreen(steps, 2, -1, without('timeline-filters', 'timeline-histogram'))).toBe(0);
  });

  it('is none past the last and before the first step', () => {
    expect(nextStepOnScreen(steps, 4, 1, without())).toBeNull();
    expect(nextStepOnScreen(steps, -1, -1, without())).toBeNull();
    expect(nextStepOnScreen(steps, 3, 1, without('timeline-table'))).toBeNull();
    expect(nextStepOnScreen(steps, 0, 1, () => false)).toBeNull();
  });
});

describe('where the explanation stands', () => {
  it('stands on the wanted side, centred on its place', () => {
    const histogram = { left: 0, top: 40, width: 1440, height: 250 };
    expect(placeCallout(histogram, CALLOUT, WINDOW, 'bottom')).toEqual({ left: 550, top: 300 });
    const filters = { left: 0, top: 290, width: 240, height: 580 };
    expect(placeCallout(filters, CALLOUT, WINDOW, 'right')).toEqual({ left: 250, top: 490 });
  });

  it('takes another side when the wanted one has no room', () => {
    // The status bar at the bottom edge: below it there is nothing.
    const statusBar = { left: 0, top: 876, width: 1440, height: 24 };
    expect(placeCallout(statusBar, CALLOUT, WINDOW, 'bottom')).toEqual({ left: 550, top: 686 });
    // The table fills the width, so "left" has no room: above it has.
    const table = { left: 240, top: 290, width: 1200, height: 590 };
    expect(placeCallout(table, CALLOUT, WINDOW, 'left')).toEqual({ left: 670, top: 100 });
  });

  it('slides along its place to stay in the window', () => {
    const button = { left: 1380, top: 60, width: 50, height: 26 };
    expect(placeCallout(button, CALLOUT, WINDOW, 'bottom')).toEqual({ left: 1092, top: 96 });
  });

  it('stands inside a place that leaves no room around it', () => {
    const everything = { left: 0, top: 0, width: 1440, height: 900 };
    expect(placeCallout(everything, CALLOUT, WINDOW, 'left')).toEqual({ left: 550, top: 700 });
  });

  it('stands at the lower edge without a place', () => {
    expect(placeCallout(null, CALLOUT, WINDOW)).toEqual({ left: 550, top: 680 });
  });

  it('takes the edge of a narrow window that its place leaves free', () => {
    const narrow = { width: 400, height: 800 };
    const callout = { width: 384, height: 200 };
    expect(placeCallout({ left: 0, top: 0, width: 400, height: 40 }, callout, narrow, 'bottom'))
      .toEqual({ left: 8, top: 592 });
    expect(placeCallout({ left: 0, top: 776, width: 400, height: 24 }, callout, narrow, 'top'))
      .toEqual({ left: 8, top: 8 });
  });
});
