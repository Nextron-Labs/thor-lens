import type { TourAnchor, TourSide, TourStep } from './tours';

export interface Rect {
  left: number;
  top: number;
  width: number;
  height: number;
}

export interface Size {
  width: number;
  height: number;
}

// The space the explanation keeps to the window's edge and to its place.
const EDGE = 8;
const GAP = 10;
// Below this width the explanation takes the window's width at its top or
// bottom edge, whichever its place does not occupy.
export const NARROW_WINDOW = 720;

// The part of an element the window shows, or null when it shows none of it:
// a hidden view, a closed drawer, an element scrolled out of the window or
// out of the pane it scrolls in.
export function visibleRect(element: Element, viewport: Size): Rect | null {
  if (element.getClientRects().length === 0) return null;
  const box = element.getBoundingClientRect();
  let left = Math.max(box.left, 0);
  let top = Math.max(box.top, 0);
  let right = Math.min(box.right, viewport.width);
  let bottom = Math.min(box.bottom, viewport.height);
  // A pane that scrolls or clips shows only what lies inside it.
  for (let pane = element.parentElement; pane; pane = pane.parentElement) {
    const { overflowX, overflowY } = window.getComputedStyle(pane);
    const clipsX = overflowX !== '' && overflowX !== 'visible';
    const clipsY = overflowY !== '' && overflowY !== 'visible';
    if ((!clipsX && !clipsY) || pane.getClientRects().length === 0) continue;
    const edge = pane.getBoundingClientRect();
    if (clipsX) {
      left = Math.max(left, edge.left);
      right = Math.min(right, edge.right);
    }
    if (clipsY) {
      top = Math.max(top, edge.top);
      bottom = Math.min(bottom, edge.bottom);
    }
  }
  if (right - left < 1 || bottom - top < 1) return null;
  return { left, top, width: right - left, height: bottom - top };
}

// The place a step points at, as far as it is on screen. Several elements may
// carry one anchor (the filters stand in a panel or in a drawer): the first
// one on screen counts.
export function anchorRect(anchor: TourAnchor, viewport: Size, root: ParentNode = document): Rect | null {
  for (const element of root.querySelectorAll(`[data-tour="${anchor}"]`)) {
    const rect = visibleRect(element, viewport);
    if (rect) return rect;
  }
  return null;
}

// The next step from `from` in `direction` whose place is on screen, or null
// when there is none: a step without its place is left out, not shown detached.
export function nextStepOnScreen(
  steps: TourStep[],
  from: number,
  direction: 1 | -1,
  onScreen: (anchor: TourAnchor) => boolean,
): number | null {
  for (let index = from; index >= 0 && index < steps.length; index += direction) {
    if (onScreen(steps[index].anchor)) return index;
  }
  return null;
}

const clamp = (value: number, low: number, high: number) => Math.max(low, Math.min(Math.max(low, high), value));

// Where the explanation of `size` stands for a place: beside it on the wanted
// side, on another side when that one has no room, and inside it, at its lower
// edge, when the place leaves no room at all (the evidence table).
export function placeCallout(
  target: Rect | null,
  size: Size,
  viewport: Size,
  side: TourSide = 'bottom',
): { left: number; top: number } {
  const maxLeft = viewport.width - size.width - EDGE;
  const maxTop = viewport.height - size.height - EDGE;
  if (!target) {
    return { left: clamp((viewport.width - size.width) / 2, EDGE, maxLeft), top: clamp(maxTop - 32, EDGE, maxTop) };
  }
  const centerX = target.left + target.width / 2;
  const centerY = target.top + target.height / 2;
  if (viewport.width <= NARROW_WINDOW) {
    return { left: EDGE, top: centerY > viewport.height / 2 ? EDGE : maxTop };
  }
  const beside: Record<TourSide, { left: number; top: number }> = {
    bottom: { left: centerX - size.width / 2, top: target.top + target.height + GAP },
    top: { left: centerX - size.width / 2, top: target.top - size.height - GAP },
    right: { left: target.left + target.width + GAP, top: centerY - size.height / 2 },
    left: { left: target.left - size.width - GAP, top: centerY - size.height / 2 },
  };
  for (const candidate of [side, 'bottom', 'top', 'right', 'left'] as const) {
    const { left, top } = beside[candidate];
    const vertical = candidate === 'top' || candidate === 'bottom';
    // Along the place the explanation may slide to stay in the window. Away
    // from it, it needs the room.
    const fits = vertical
      ? top >= EDGE && top <= maxTop
      : left >= EDGE && left <= maxLeft;
    if (fits) return { left: clamp(left, EDGE, maxLeft), top: clamp(top, EDGE, maxTop) };
  }
  return {
    left: clamp(centerX - size.width / 2, EDGE, maxLeft),
    top: clamp(target.top + target.height - size.height - GAP * 2, EDGE, maxTop),
  };
}
