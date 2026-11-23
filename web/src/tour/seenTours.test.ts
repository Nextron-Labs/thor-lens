// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  SEEN_TOURS_KEY,
  frameStepName,
  markAllToursSeen,
  markToursSeen,
  readSeenTours,
  stepsOfFirstVisit,
  stepsOnRequest,
  tourIsSeen,
} from './seenTours';
import { FRAME_STEPS, TOURS, type Tour, type TourId } from './tours';

const tour = (id: TourId): Tour => TOURS.find((candidate) => candidate.id === id)!;

beforeEach(() => {
  window.localStorage.clear();
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('the tours a browser has seen', () => {
  it('starts empty and keeps what is marked', () => {
    expect(readSeenTours()).toEqual({});
    markToursSeen({ timeline: 1 });
    markToursSeen({ system: 1 });
    expect(readSeenTours()).toEqual({ timeline: 1, system: 1 });
    expect(JSON.parse(window.localStorage.getItem(SEEN_TOURS_KEY)!)).toEqual({ timeline: 1, system: 1 });
  });

  it('reads a stored value it cannot use as nothing seen', () => {
    for (const stored of ['not json', '[1, 2]', '"timeline"', 'null', '{"timeline": "yes", "case": 1}']) {
      window.localStorage.setItem(SEEN_TOURS_KEY, stored);
      const seen = readSeenTours();
      expect(seen === null || !('timeline' in seen)).toBe(true);
    }
    expect(readSeenTours()).toEqual({ case: 1 });
  });

  it('says that nothing can be remembered while the browser refuses storage', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('The operation is insecure.', 'SecurityError');
    });
    expect(readSeenTours()).toBeNull();
    expect(() => markToursSeen({ timeline: 1 })).not.toThrow();
    expect(() => markAllToursSeen()).not.toThrow();
  });

  it('ignores a storage that is full', () => {
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('Quota exceeded.', 'QuotaExceededError');
    });
    expect(() => markToursSeen({ timeline: 1 })).not.toThrow();
    expect(readSeenTours()).toEqual({});
  });

  it('shows a tour again when its version was raised', () => {
    const timeline = tour('timeline');
    expect(tourIsSeen(timeline, {})).toBe(false);
    expect(tourIsSeen(timeline, { timeline: timeline.version })).toBe(true);
    expect(tourIsSeen({ ...timeline, version: timeline.version + 1 }, { timeline: timeline.version })).toBe(false);
  });

  it('counts every tour and both frame steps as seen after "Skip all tours"', () => {
    markAllToursSeen();
    const seen = readSeenTours()!;
    for (const each of TOURS) expect(tourIsSeen(each, seen)).toBe(true);
    expect(stepsOfFirstVisit(tour('case'), 'case', seen)).toEqual(tour('case').steps);
  });
});

describe('the steps of a tour', () => {
  it('lead with the toolbar and end with the status bar on the first tour of a case', () => {
    const steps = stepsOfFirstVisit(tour('timeline'), 'timeline', {});
    expect(steps[0]).toBe(FRAME_STEPS.first);
    expect(steps[steps.length - 1]).toBe(FRAME_STEPS.last);
    expect(steps.slice(1, -1)).toEqual(tour('timeline').steps);
  });

  it('leave out a frame step that was shown', () => {
    const toolbar = frameStepName(FRAME_STEPS.first)!;
    const statusBar = frameStepName(FRAME_STEPS.last)!;
    expect(stepsOfFirstVisit(tour('system'), 'system', { [toolbar]: 1 }))
      .toEqual([...tour('system').steps, FRAME_STEPS.last]);
    expect(stepsOfFirstVisit(tour('system'), 'system', { [toolbar]: 1, [statusBar]: 1 }))
      .toEqual(tour('system').steps);
    expect(frameStepName(tour('system').steps[0])).toBeNull();
  });

  it('are the tour alone on the start page and for a part of a view', () => {
    expect(stepsOfFirstVisit(tour('start'), 'start', {})).toEqual(tour('start').steps);
    expect(stepsOfFirstVisit(tour('details'), 'timeline', {})).toEqual(tour('details').steps);
    expect(stepsOfFirstVisit(tour('live'), 'operations', {})).toEqual(tour('live').steps);
  });

  it('are the view, its parts and the frame on request', () => {
    expect(stepsOnRequest('timeline')).toEqual([
      FRAME_STEPS.first,
      ...tour('timeline').steps,
      ...tour('details').steps,
      ...tour('muted-rules').steps,
      FRAME_STEPS.last,
    ]);
    expect(stepsOnRequest('operations')).toEqual([
      FRAME_STEPS.first,
      ...tour('operations').steps,
      ...tour('live').steps,
      FRAME_STEPS.last,
    ]);
    expect(stepsOnRequest('agents')).toEqual([FRAME_STEPS.first, ...tour('agents').steps, FRAME_STEPS.last]);
    expect(stepsOnRequest('start')).toEqual(tour('start').steps);
  });
});
