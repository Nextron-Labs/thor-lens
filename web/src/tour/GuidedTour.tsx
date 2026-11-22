import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { Button, CloseButton } from '@mantine/core';
import { anchorRect, nextStepOnScreen, placeCallout, type Rect, type Size } from './placement';
import {
  frameStepName,
  markAllToursSeen,
  markToursSeen,
  readSeenTours,
  stepsOfFirstVisit,
  stepsOnRequest,
  tourIsSeen,
  type SeenTours,
} from './seenTours';
import { toursOfView, type Tour, type TourAnchor, type TourId, type TourStep, type TourView } from './tours';
import './GuidedTour.css';

// The tour of a section: a small explanation beside one element after the
// other. It never takes the interface away: clicks reach what is behind it,
// every step can be left, and Escape closes it.

interface Run {
  view: TourView;
  // The heading: the name of the tour that runs.
  name: string;
  steps: TourStep[];
  index: number;
  // Started with "Tour", not by a first visit.
  requested: boolean;
}

interface Layout {
  // The outline around the step's place, absent while the place is not on screen.
  ring: Rect | null;
  left: number;
  top: number;
  // "2 of 5", counted over the steps whose place is on screen.
  position: number;
  total: number;
  // A dialog or a menu is open: the tour steps aside until it closes.
  covered: boolean;
}

// How often the page is looked at for a section that appeared, and for how
// many looks in a row a section must be there before its tour starts: a view
// that is still arranging itself gets that time.
export const WATCH_MS = 350;
const SETTLED_LOOKS = 2;
// The outline stands this far outside its place and is this wide.
const RING_MARGIN = 3;
const RING_WIDTH = 2;
// The steps on screen are counted again every so many frames.
const COUNT_EVERY_FRAMES = 10;

// The outline of a place: a little outside it, and inside the window.
function ringAround(target: Rect, window_: Size): Rect {
  const left = Math.max(target.left - RING_MARGIN, RING_WIDTH);
  const top = Math.max(target.top - RING_MARGIN, RING_WIDTH);
  const right = Math.min(target.left + target.width + RING_MARGIN, window_.width - RING_WIDTH);
  const bottom = Math.min(target.top + target.height + RING_MARGIN, window_.height - RING_WIDTH);
  return { left, top, width: right - left, height: bottom - top };
}

const viewport = (): Size => ({ width: window.innerWidth, height: window.innerHeight });
const onScreen = (anchor: TourAnchor) => anchorRect(anchor, viewport()) !== null;
// The part a tour belongs to is on screen: the place it starts at, or any
// place of its steps.
const tourOnScreen = (tour: Tour) => (
  tour.startsAt ? onScreen(tour.startsAt) : tour.steps.some((step) => onScreen(step.anchor))
);

// A dialog or a menu has the keyboard and the user's attention.
const modalOpen = () => document.querySelector('[aria-modal="true"], [role="menu"]') !== null;

const isTextEntry = (element: Element | null) => (
  element instanceof HTMLElement
  && (element.matches('input, textarea, select') || element.isContentEditable)
);

export interface GuidedTour {
  // Shows the tour of the view from its first step, whether seen or not.
  start: () => void;
  // The explanation, to render once anywhere in the page.
  element: ReactNode;
}

// The tours of `view`, which is what the window shows now. A tour starts by
// itself the first time the browser shows its section: the view's own tour
// when the view appears, the tour of a part such as the details of an event
// when that part opens.
export function useGuidedTour(view: TourView | null): GuidedTour {
  const [run, setRun] = useState<Run | null>(null);
  const [layout, setLayout] = useState<Layout | null>(null);
  const calloutRef = useRef<HTMLElement>(null);
  const primaryRef = useRef<HTMLButtonElement>(null);
  const returnFocusRef = useRef<Element | null>(null);
  const titleId = useId();
  const textId = useId();
  // A tour ends with its view.
  const active = run && run.view === view ? run : null;
  const opened = active !== null;
  const openedRef = useRef(opened);
  useEffect(() => {
    openedRef.current = opened;
  }, [opened]);

  const begin = useCallback((next: Omit<Run, 'index'>, seen: SeenTours) => {
    const index = nextStepOnScreen(next.steps, 0, 1, onScreen);
    if (index === null) return false;
    returnFocusRef.current = document.activeElement;
    openedRef.current = true;
    setLayout(null);
    setRun({ ...next, index });
    markToursSeen(seen);
    return true;
  }, []);

  const end = useCallback(() => {
    setRun(null);
    const previous = returnFocusRef.current;
    returnFocusRef.current = null;
    // Only a focus the tour took goes back.
    if (calloutRef.current?.contains(document.activeElement) && previous instanceof HTMLElement && previous.isConnected) {
      previous.focus({ preventScroll: true });
    }
  }, []);

  const move = useCallback((direction: 1 | -1) => {
    if (!active) return;
    const index = nextStepOnScreen(active.steps, active.index + direction, direction, onScreen);
    if (index !== null) setRun({ ...active, index });
    else if (direction === 1) end();
  }, [active, end]);

  const start = useCallback(() => {
    if (!view) return;
    const tours = toursOfView(view);
    // The view's tour, and the tour of each part that is open, count as seen.
    const shown = tours.filter((tour) => tour.id === view || tourOnScreen(tour));
    begin(
      { view, name: tours[0].name, steps: stepsOnRequest(view), requested: true },
      Object.fromEntries(shown.map((tour) => [tour.id, tour.version])),
    );
  }, [begin, view]);

  // The first visit. The page is looked at for as long as the view has a
  // tour the browser has not shown.
  useEffect(() => {
    if (!view) return undefined;
    const tours = toursOfView(view);
    const looks = new Map<TourId, number>();
    // The tour of a part waits for the part to open. A part that was open
    // while another tour ran has to close and open again, so that one tour
    // does not follow the other.
    const held = new Set<TourId>();
    const timer = window.setInterval(() => {
      const seen = readSeenTours();
      const unseen = seen ? tours.filter((tour) => !tourIsSeen(tour, seen)) : [];
      if (!seen || unseen.length === 0) {
        window.clearInterval(timer);
        return;
      }
      const busy = openedRef.current;
      const mayStart = !busy && !modalOpen() && document.visibilityState !== 'hidden';
      for (const tour of unseen) {
        if (!tourOnScreen(tour)) {
          looks.delete(tour.id);
          held.delete(tour.id);
          continue;
        }
        if (busy && tour.id !== view) held.add(tour.id);
        const settled = (looks.get(tour.id) ?? 0) + 1;
        looks.set(tour.id, settled);
        if (!mayStart || settled < SETTLED_LOOKS || held.has(tour.id)) continue;
        const started = begin(
          { view, name: tour.name, steps: stepsOfFirstVisit(tour, view, seen), requested: false },
          { [tour.id]: tour.version },
        );
        if (started) break;
      }
    }, WATCH_MS);
    return () => window.clearInterval(timer);
  }, [begin, view]);

  const step = active ? active.steps[active.index] : null;

  // A step about the frame counts as seen once it was shown.
  useEffect(() => {
    const name = step ? frameStepName(step) : null;
    if (name) markToursSeen({ [name]: 1 });
  }, [step]);

  // Keep the outline and the explanation with the step's place while the
  // window, the panels and the lists move. A new step is measured before it
  // is painted, so that it never stands at the place of the step before it.
  useLayoutEffect(() => {
    if (!active) return undefined;
    const current = active.steps[active.index];
    let frame = 0;
    let frames = 0;
    let lastKey = '';
    let position = 1;
    let total = 1;
    const measure = () => {
      const callout = calloutRef.current;
      if (!callout) return;
      const window_ = viewport();
      const target = anchorRect(current.anchor, window_);
      // A panel that opens or folds away changes the count of the steps.
      if (frames % COUNT_EVERY_FRAMES === 0) {
        const shown = active.steps.filter((candidate) => candidate === current || anchorRect(candidate.anchor, window_));
        position = shown.indexOf(current) + 1;
        total = shown.length;
      }
      frames += 1;
      const size = { width: callout.offsetWidth, height: callout.offsetHeight };
      const covered = modalOpen();
      const key = JSON.stringify([target, size, window_, position, total, covered]);
      if (key === lastKey) return;
      lastKey = key;
      setLayout({
        ring: target && ringAround(target, window_),
        ...placeCallout(target, size, window_, current.side),
        position,
        total,
        covered,
      });
    };
    const tick = () => {
      frame = window.requestAnimationFrame(tick);
      measure();
    };
    measure();
    frame = window.requestAnimationFrame(tick);
    return () => window.cancelAnimationFrame(frame);
  }, [active]);

  // The keyboard reaches the tour as soon as it stands, unless the user types.
  const placed = opened && layout !== null;
  useEffect(() => {
    if (placed && !isTextEntry(document.activeElement)) primaryRef.current?.focus({ preventScroll: true });
  }, [placed]);

  // Escape closes the tour wherever the focus is. In the tour the arrow keys
  // step, and no key reaches the shortcuts of the view behind it.
  useEffect(() => {
    if (!opened) return undefined;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.isComposing) return;
      const inTour = event.target instanceof Node && calloutRef.current?.contains(event.target) === true;
      if (event.key === 'Escape') {
        if (!inTour && modalOpen()) return;
        event.preventDefault();
        event.stopPropagation();
        end();
        return;
      }
      if (!inTour) return;
      event.stopPropagation();
      if (event.key === 'ArrowRight') {
        event.preventDefault();
        move(1);
      } else if (event.key === 'ArrowLeft') {
        event.preventDefault();
        move(-1);
      }
    };
    // The window hears a key before the document does, where the views listen.
    window.addEventListener('keydown', onKeyDown, true);
    return () => window.removeEventListener('keydown', onKeyDown, true);
  }, [end, move, opened]);

  let element: ReactNode = null;
  if (active && step) {
    const first = layout === null || layout.position <= 1;
    const last = layout !== null && layout.position >= layout.total;
    // In the body, beside the dialogs, so that no view clips it. The portal
    // is there with the first render, so that the first step is measured
    // before it is painted.
    element = createPortal(
      (
        <div className="lens-tour" data-covered={layout?.covered || undefined}>
          {layout?.ring ? <div className="lens-tour-ring" aria-hidden="true" style={layout.ring} /> : null}
          <section
            ref={calloutRef}
            className="lens-tour-callout"
            role="dialog"
            aria-modal="false"
            aria-labelledby={titleId}
            aria-describedby={textId}
            style={layout
              ? { left: layout.left, top: layout.top }
              : { left: 0, top: 0, visibility: 'hidden' }}
          >
            <div className="lens-tour-head">
              <span className="lens-tour-name">{active.name} tour</span>
              {layout ? <span>{layout.position} of {layout.total}</span> : null}
              <CloseButton size="sm" aria-label="Close the tour" title="Close the tour (Esc)" onClick={end} />
            </div>
            <h2 id={titleId} className="lens-tour-title">{step.title}</h2>
            <p id={textId} className="lens-tour-text" aria-live="polite">{step.text}</p>
            <div className="lens-tour-actions">
              <span className="lens-tour-leave">
                {last ? null : (
                  <Button variant="subtle" color="gray" size="compact-xs" onClick={end}>Skip tour</Button>
                )}
                {first && !active.requested ? (
                  <Button
                    variant="subtle"
                    color="gray"
                    size="compact-xs"
                    title="Show no tour by itself any more. “Tour” in the status bar still shows the tour of a view."
                    onClick={() => {
                      markAllToursSeen();
                      end();
                    }}
                  >
                    Skip all tours
                  </Button>
                ) : null}
              </span>
              {first ? null : (
                <Button variant="default" size="xs" onClick={() => move(-1)}>Back</Button>
              )}
              <Button ref={primaryRef} size="xs" onClick={() => move(1)}>{last ? 'Done' : 'Next'}</Button>
            </div>
          </section>
        </div>
      ),
      document.body,
    );
  }

  return { start, element };
}
