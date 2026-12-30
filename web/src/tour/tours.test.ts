import { describe, expect, it } from 'vitest';
import { FRAME_STEPS, TOURS, TOUR_ANCHORS, toursOfView, type TourView } from './tours';

// The source of the interface, to find where each place of a step stands.
const sources = import.meta.glob<string>(['../**/*.tsx', '!../**/*.test.tsx'], {
  query: '?raw',
  import: 'default',
  eager: true,
});

const placed = new Set(
  Object.values(sources).flatMap((source) => [...source.matchAll(/tourAnchor\('([a-z-]+)'\)/g)].map(([, name]) => name)),
);

const ALL_STEPS = [FRAME_STEPS.first, ...TOURS.flatMap((tour) => tour.steps), FRAME_STEPS.last];
const VIEWS: TourView[] = ['start', 'timeline', 'case', 'system', 'rules', 'agents', 'operations'];

const words = (text: string) => text.split(/\s+/).filter(Boolean).length;

describe('the guided tours', () => {
  it('point only at places an element of the interface takes', () => {
    for (const step of ALL_STEPS) {
      expect(placed, `no element takes the place "${step.anchor}" of the step "${step.title}"`).toContain(step.anchor);
    }
  });

  it('use every place the interface marks', () => {
    const used = new Set(ALL_STEPS.map((step) => step.anchor));
    expect([...placed].filter((name) => !used.has(name as never))).toEqual([]);
    expect(TOUR_ANCHORS.filter((name) => !used.has(name))).toEqual([]);
  });

  it('have a tour for the start page and for every view of a case', () => {
    for (const view of VIEWS) {
      const [own] = toursOfView(view);
      expect(own?.id, `the view "${view}" has no tour of its own`).toBe(view);
    }
  });

  it('show the tour of a view before the tours of its parts', () => {
    expect(toursOfView('timeline').map((tour) => tour.id)).toEqual(['timeline', 'details', 'muted-rules']);
    expect(toursOfView('system').map((tour) => tour.id)).toEqual(['system', 'details', 'muted-rules']);
    expect(toursOfView('rules').map((tour) => tour.id)).toEqual(['rules', 'details', 'muted-rules']);
    expect(toursOfView('operations').map((tour) => tour.id)).toEqual(['operations', 'live']);
    expect(toursOfView('start').map((tour) => tour.id)).toEqual(['start']);
  });

  it('have one name, one version and one tour for each section', () => {
    expect(new Set(TOURS.map((tour) => tour.id)).size).toBe(TOURS.length);
    expect(new Set(TOURS.map((tour) => tour.name)).size).toBe(TOURS.length);
    for (const tour of TOURS) {
      expect(Number.isInteger(tour.version) && tour.version >= 1, tour.id).toBe(true);
      expect(tour.views.length, tour.id).toBeGreaterThan(0);
    }
  });

  it('stay short: a handful of steps of a few sentences each', () => {
    for (const tour of TOURS) {
      expect(tour.steps.length, tour.id).toBeGreaterThanOrEqual(2);
      expect(tour.steps.length, tour.id).toBeLessThanOrEqual(5);
    }
    for (const step of ALL_STEPS) {
      expect(words(step.title), step.title).toBeLessThanOrEqual(7);
      expect(words(step.text), step.title).toBeLessThanOrEqual(45);
      expect(step.text.endsWith('.'), step.title).toBe(true);
    }
  });

  it('start at a place of their own steps', () => {
    for (const tour of TOURS) {
      if (tour.startsAt) expect(tour.steps.map((step) => step.anchor), tour.id).toContain(tour.startsAt);
    }
    // The status bar shows "Muted rules" in every view, so the tour that ends
    // there has to wait for the finding it begins with.
    expect(TOURS.find((tour) => tour.id === 'muted-rules')?.startsAt).toBe('reason-mute');
  });

  it('point at one place only once within a tour', () => {
    for (const tour of TOURS) {
      const anchors = tour.steps.map((step) => step.anchor);
      expect(new Set(anchors).size, tour.id).toBe(anchors.length);
    }
  });
});
