import { FRAME_STEPS, TOURS, toursOfView, type Tour, type TourStep, type TourView } from './tours';

// Which tours this browser has shown, by name with the version shown. The
// browser keeps it, not the service: a workstation has no login, so the
// service does not know who looks at it.
export const SEEN_TOURS_KEY = 'thor-lens:tours-seen:v1';

// The names under which the two steps about the window's frame are kept.
const FRAME_FIRST = 'frame:toolbar';
const FRAME_LAST = 'frame:statusbar';

export type SeenTours = Record<string, number>;

// The stored record, or null while the browser refuses storage. Without
// storage nothing can be remembered, so no tour starts by itself: it would
// start again with every page load.
export function readSeenTours(): SeenTours | null {
  try {
    const stored: unknown = JSON.parse(window.localStorage.getItem(SEEN_TOURS_KEY) ?? '{}');
    if (!stored || typeof stored !== 'object' || Array.isArray(stored)) return {};
    const seen: SeenTours = {};
    for (const [name, version] of Object.entries(stored)) {
      if (typeof version === 'number') seen[name] = version;
    }
    return seen;
  } catch {
    return null;
  }
}

// Remembers the names as seen. Blocked or full storage is ignored.
export function markToursSeen(names: SeenTours): void {
  const seen = readSeenTours();
  if (!seen) return;
  try {
    window.localStorage.setItem(SEEN_TOURS_KEY, JSON.stringify({ ...seen, ...names }));
  } catch {
    // Nothing is remembered.
  }
}

// "Skip all tours": every tour and both frame steps count as seen.
export function markAllToursSeen(): void {
  markToursSeen({
    ...Object.fromEntries(TOURS.map((tour) => [tour.id, tour.version])),
    [FRAME_FIRST]: 1,
    [FRAME_LAST]: 1,
  });
}

export function tourIsSeen(tour: Tour, seen: SeenTours): boolean {
  return (seen[tour.id] ?? 0) >= tour.version;
}

// The name a step is remembered under by itself, for the frame's two steps.
export function frameStepName(step: TourStep): string | null {
  if (step === FRAME_STEPS.first) return FRAME_FIRST;
  if (step === FRAME_STEPS.last) return FRAME_LAST;
  return null;
}

// The steps of a tour that starts by itself in `view`. The tour of a case's
// view leads with the toolbar and ends with the status bar, each until it was
// shown once. The start page has no views to name and its own last step.
export function stepsOfFirstVisit(tour: Tour, view: TourView, seen: SeenTours): TourStep[] {
  if (tour.id !== view || view === 'start') return tour.steps;
  return [
    ...(seen[FRAME_FIRST] ? [] : [FRAME_STEPS.first]),
    ...tour.steps,
    ...(seen[FRAME_LAST] ? [] : [FRAME_STEPS.last]),
  ];
}

// The steps "Tour" shows for a view: the view's tour, the tours of the parts
// that open in it (their steps are left out while the part is closed), and
// the frame's steps around them.
export function stepsOnRequest(view: TourView): TourStep[] {
  const steps = toursOfView(view).flatMap((tour) => tour.steps);
  return view === 'start' ? steps : [FRAME_STEPS.first, ...steps, FRAME_STEPS.last];
}
