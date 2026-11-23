import type { ReactNode } from 'react';
import { tourAnchor, type TourAnchor } from '../tour/tours';
import { APP_VERSION } from '../version';
import thorLensLogo from '../assets/thor-lens-logo.png';
import thorLensLogoRetina from '../assets/thor-lens-logo@2x.png';
import './WindowFrame.css';

// The pieces of the window's frame, which the start page and the views of a
// case share: the toolbar with the brand, the status bar, and the dot that
// shows a state. The frame keeps one grey and the content another
// (theme.ts), so that a view never frames itself.

// The colours a state is reported in (mcpStatus, receiverPresentation).
type StateTone = 'green' | 'blue' | 'orange' | 'red' | 'gray';

const TONES = new Set<string>(['green', 'blue', 'orange', 'red', 'gray']);

function stateTone(color: string | undefined): StateTone {
  return color && TONES.has(color) ? (color as StateTone) : 'gray';
}

// A state's colour as a dot. The state's name stands beside it as text.
export function StateDot({ color }: { color: string | undefined }) {
  return <span className="lens-dot" data-tone={stateTone(color)} aria-hidden="true" />;
}

// The brand and the version on the left of a toolbar.
export function ToolbarBrand() {
  return (
    <div className="lens-toolbar-brand">
      <img
        src={thorLensLogo}
        srcSet={`${thorLensLogo} 1x, ${thorLensLogoRetina} 2x`}
        width={302}
        height={94}
        alt="THOR Lens"
      />
      <span className="lens-version">{APP_VERSION}</span>
    </div>
  );
}

export function ToolbarSeparator() {
  return <span className="lens-toolbar-separator" aria-hidden="true" />;
}

export interface StatusBarItem {
  key: string;
  // The state's colour, when the item reports a state.
  color?: string;
  // What the item is about, in place of the dot and in the state's colour.
  icon?: ReactNode;
  text: string;
  // An address or a name, in the monospace font.
  detail?: string;
  // Makes the item a button, with what it opens as its title.
  onClick?: () => void;
  title?: string;
  // The place a step of the guided tours points at: tourAnchor('…').
  tour?: { 'data-tour': TourAnchor };
}

// The item's icon in the colour of its state, or the dot of that state.
function StatusMark({ item }: { item: StatusBarItem }) {
  if (item.icon) {
    return <span className="lens-status-icon" data-tone={item.color ? stateTone(item.color) : undefined} aria-hidden="true">{item.icon}</span>;
  }
  return item.color ? <StateDot color={item.color} /> : null;
}

// The line at the bottom of the window: what the service does right now,
// whichever view is open. With onShowTour its right end has "Tour", which
// shows the guided tour of the open view again.
export function StatusBar({ items, end, onShowTour }: {
  items: StatusBarItem[];
  end?: ReactNode;
  onShowTour?: () => void;
}) {
  return (
    <footer className="lens-statusbar" aria-label="Status" {...tourAnchor('statusbar')}>
      {items.map((item) => (
        item.onClick ? (
          <button
            key={item.key}
            type="button"
            className="lens-status-item lens-status-button"
            title={item.title}
            onClick={item.onClick}
            {...item.tour}
          >
            <StatusMark item={item} />
            <span>{item.text}</span>
          </button>
        ) : (
          <span key={item.key} className="lens-status-item" {...item.tour}>
            <StatusMark item={item} />
            <span>{item.text}</span>
            {item.detail ? <span className="lens-status-detail">{item.detail}</span> : null}
          </span>
        )
      ))}
      <span className="lens-status-end">
        {onShowTour ? (
          <button
            type="button"
            className="lens-status-item lens-status-button"
            title="Show the guided tour of this view"
            onClick={onShowTour}
          >
            Tour
          </button>
        ) : null}
        <span className="lens-status-version">{end ?? `THOR Lens ${APP_VERSION}`}</span>
      </span>
    </footer>
  );
}
