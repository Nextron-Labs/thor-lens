// @vitest-environment jsdom
import { useCallback, useRef, useState } from 'react';
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { EventDetail, ReferenceTargetResponse } from '../api/types';
import { theme } from '../theme';
import { CompactDetailDrawer } from './CompactDetailDrawer';
import { DetailPane } from './DetailPane';
import { EventContextMenu } from './EventContextMenu';

// These tests mount the evidence details the way App does: one DetailPane
// shows the top of an inspector stack, following a reference pushes the
// referenced event and Back pops it. In the compact layout the pane sits in
// CompactDetailDrawer, next to the event context menu.

function detail(eventId: string, title: string, overrides: Partial<EventDetail> = {}): EventDetail {
  return {
    event_id: eventId,
    ts: '2024-01-10T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title,
    entity: `C:\\Temp\\${title}.exe`,
    score: 70,
    hostname: 'host1',
    object_id: `object-${eventId}`,
    raw_object: '{}',
    raw_reasons: '[]',
    raw_references: '[]',
    ...overrides,
  };
}

const PAYLOAD_TARGET = 'payload-object';
const LOADER = detail('00000000000000a1', 'loader', {
  raw_references: JSON.stringify([{ target_id: PAYLOAD_TARGET, relation_name: 'drops' }]),
});
const PAYLOAD = detail('00000000000000b2', 'payload');
const DETAILS: Record<string, EventDetail> = {
  [LOADER.event_id]: LOADER,
  [PAYLOAD.event_id]: PAYLOAD,
};

interface Annotation {
  eventId: string;
  text: string;
}

let comments: Annotation[];
let tags: Annotation[];
// Answers an Add Comment click; the default saves at once.
let saveComment: (annotation: Annotation) => void | Promise<void>;

function Inspector({
  root = LOADER,
  compact = false,
  initiallyOpen = true,
}: {
  root?: EventDetail;
  compact?: boolean;
  initiallyOpen?: boolean;
}) {
  const [stack, setStack] = useState<EventDetail[]>([root]);
  const [open, setOpen] = useState(initiallyOpen);
  // Stable, like App's closeDetailPanel.
  const close = useCallback(() => setOpen(false), []);
  const [menu, setMenu] = useState<{ event: EventDetail; x: number; y: number } | null>(null);
  const tagInputRef = useRef<HTMLInputElement>(null!);
  const event = stack[stack.length - 1];
  const parentEvent = stack.length > 1 ? stack[stack.length - 2] : undefined;

  // App's annotation handlers write to the event shown when they are called.
  const pane = open ? (
    <DetailPane
      event={event}
      comparedHostnames={[]}
      tagInputRef={tagInputRef}
      onClose={close}
      onAddTag={(tag) => { tags.push({ eventId: event.event_id, text: tag }); }}
      onRemoveTag={() => {}}
      onAddComment={(comment) => saveComment({ eventId: event.event_id, text: comment })}
      onToggleBookmark={() => {}}
      onShowRelatedLocation={() => {}}
      onShowRelatedTime={() => {}}
      onShowRelatedElement={() => {}}
      parentEvent={parentEvent}
      onBack={parentEvent ? () => setStack((current) => current.slice(0, -1)) : undefined}
      onSelectRelatedEvent={(related) => setStack((current) => [...current, DETAILS[related.event_id]])}
      onOpenContextMenu={(target, position) => setMenu({ event: target, ...position })}
    />
  ) : null;

  if (!compact) return pane;
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>Open details</button>
      <CompactDetailDrawer opened={Boolean(pane)} onClose={close}>
        {pane}
      </CompactDetailDrawer>
      <EventContextMenu
        event={menu?.event || null}
        position={menu ? { x: menu.x, y: menu.y } : null}
        onClose={() => setMenu(null)}
        onShowRelatedLocation={() => {}}
        onShowRelatedTime={() => {}}
        onShowRelatedElement={() => {}}
      />
    </>
  );
}

function renderInspector(props: Parameters<typeof Inspector>[0] = {}) {
  return render(
    <MantineProvider theme={theme} defaultColorScheme="dark">
      <Inspector {...props} />
    </MantineProvider>,
  );
}

beforeAll(() => {
  // jsdom has no layout: Mantine needs these to mount.
  window.matchMedia = (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  });
  window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  Element.prototype.scrollIntoView = () => {};
  Element.prototype.scrollTo = () => {};
});

beforeEach(() => {
  comments = [];
  tags = [];
  saveComment = (annotation) => { comments.push(annotation); };
  // The only request the pane makes here resolves the loader's reference.
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const url = new URL(input instanceof Request ? input.url : String(input), window.location.origin);
    if (url.pathname === '/api/reference-targets' && url.searchParams.get('target_id') === PAYLOAD_TARGET) {
      const body: ReferenceTargetResponse = {
        target_id: PAYLOAD_TARGET,
        events: [PAYLOAD],
        has_more: false,
      };
      return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
    }
    return new Response(JSON.stringify({ error: `not found: ${url.pathname}` }), { status: 404 });
  }));
});

afterEach(() => {
  // Vitest globals are off, so Testing Library cannot register its own cleanup.
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const commentBox = () => screen.getByPlaceholderText<HTMLTextAreaElement>('Add a comment (markdown supported)...');
const tagBox = () => screen.getByPlaceholderText<HTMLInputElement>('Add tag...');
const addCommentButton = () => screen.getByRole('button', { name: 'Add Comment' });

function typeDrafts(comment: string, tag: string) {
  fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));
  fireEvent.change(commentBox(), { target: { value: comment } });
  fireEvent.change(tagBox(), { target: { value: tag } });
}

async function followReferenceToPayload() {
  fireEvent.click(screen.getByRole('tab', { name: 'Refs' }));
  fireEvent.click(screen.getByRole('button', { name: `Open referenced object ${PAYLOAD_TARGET}` }));
  await screen.findByRole('button', { name: 'Back to loader' });
  fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));
}

async function goBackToLoader() {
  fireEvent.click(screen.getByRole('button', { name: 'Back to loader' }));
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Back to loader' })).toBeNull());
  fireEvent.click(screen.getByRole('tab', { name: /Comments/ }));
}

describe('DetailPane annotation drafts', () => {
  it('keeps unsent text with the event it was typed for', async () => {
    renderInspector();
    typeDrafts('Drops the payload', 'dropper');

    await followReferenceToPayload();
    expect({ comment: commentBox().value, tag: tagBox().value }).toEqual({ comment: '', tag: '' });
    expect((addCommentButton() as HTMLButtonElement).disabled).toBe(true);

    await goBackToLoader();
    expect({ comment: commentBox().value, tag: tagBox().value })
      .toEqual({ comment: 'Drops the payload', tag: 'dropper' });
  });

  it('does not post a draft to the referenced event', async () => {
    renderInspector();
    typeDrafts('Drops the payload', 'dropper');

    await followReferenceToPayload();
    fireEvent.click(addCommentButton());
    fireEvent.keyDown(tagBox(), { key: 'Enter' });

    expect({ comments, tags }).toEqual({ comments: [], tags: [] });
  });

  it('posts each draft to its own event', async () => {
    renderInspector();
    typeDrafts('Drops the payload', 'dropper');
    await followReferenceToPayload();
    typeDrafts('Written by the loader', 'payload');

    fireEvent.click(addCommentButton());
    fireEvent.keyDown(tagBox(), { key: 'Enter' });
    await waitFor(() => expect(commentBox().value).toBe(''));
    await goBackToLoader();
    fireEvent.click(addCommentButton());
    fireEvent.keyDown(tagBox(), { key: 'Enter' });
    await waitFor(() => expect(commentBox().value).toBe(''));

    expect({ comments, tags }).toEqual({
      comments: [
        { eventId: PAYLOAD.event_id, text: 'Written by the loader' },
        { eventId: LOADER.event_id, text: 'Drops the payload' },
      ],
      tags: [
        { eventId: PAYLOAD.event_id, text: 'payload' },
        { eventId: LOADER.event_id, text: 'dropper' },
      ],
    });
    expect(tagBox().value).toBe('');
  });

  it('clears the draft of the event a comment was saved for', async () => {
    let finishSave = () => {};
    saveComment = (annotation) => new Promise<void>((resolve) => {
      finishSave = () => {
        comments.push(annotation);
        resolve();
      };
    });
    renderInspector();
    typeDrafts('Drops the payload', '');
    fireEvent.click(addCommentButton());

    // The save finishes while the referenced event is shown.
    await followReferenceToPayload();
    fireEvent.change(commentBox(), { target: { value: 'Written by the loader' } });
    finishSave();
    await waitFor(() => expect(comments).toHaveLength(1));
    expect(commentBox().value).toBe('Written by the loader');

    await goBackToLoader();
    expect(commentBox().value).toBe('');
    expect(comments).toEqual([{ eventId: LOADER.event_id, text: 'Drops the payload' }]);
  });
});

describe('DetailPane comments', () => {
  it('shows comment times in UTC', () => {
    renderInspector({
      root: detail('00000000000000c3', 'commented', {
        comments: [{
          id: 4,
          event_id: '00000000000000c3',
          comment: 'Seen on host1',
          category: 'human',
          created_at: '2024-03-05T07:08:09Z',
        }],
      }),
    });

    expect(screen.getByText('2024-03-05 07:08:09 UTC')).toBeTruthy();
  });
});

describe('CompactDetailDrawer', () => {
  const drawer = () => screen.queryByRole('dialog', { name: 'Evidence details' });

  async function openDrawer() {
    renderInspector({ compact: true, initiallyOpen: false });
    const opener = screen.getByRole('button', { name: 'Open details' });
    opener.focus();
    fireEvent.click(opener);
    const dialog = await screen.findByRole('dialog', { name: 'Evidence details' });
    // Let a deferred initial focus run before the test moves focus itself.
    await act(() => new Promise((resolve) => setTimeout(resolve, 0)));
    return { opener, dialog };
  }

  it('moves focus into the drawer and back to where it was on close', async () => {
    const { opener, dialog } = await openDrawer();
    expect(dialog.contains(document.activeElement)).toBe(true);

    fireEvent.keyDown(document.activeElement || document.body, { key: 'Escape' });

    expect(drawer()).toBeNull();
    expect(document.activeElement).toBe(opener);
  });

  it('closes on Escape outside text fields and menus', async () => {
    await openDrawer();

    fireEvent.keyDown(screen.getByRole('tab', { name: 'Overview' }), { key: 'Escape' });

    expect(drawer()).toBeNull();
  });

  it('keeps the drawer and the drafts when Escape is pressed in a text field', async () => {
    await openDrawer();
    typeDrafts('Drops the payload', 'dropper');

    fireEvent.keyDown(commentBox(), { key: 'Escape' });
    expect(drawer()).not.toBeNull();
    fireEvent.keyDown(tagBox(), { key: 'Escape' });
    expect(drawer()).not.toBeNull();

    expect({ comment: commentBox().value, tag: tagBox().value })
      .toEqual({ comment: 'Drops the payload', tag: 'dropper' });
  });

  it('closes only the open context menu on Escape', async () => {
    await openDrawer();
    fireEvent.contextMenu(screen.getByText('loader'));
    const menu = await screen.findByRole('menu');

    fireEvent.keyDown(menu, { key: 'Escape' });

    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull());
    expect(drawer()).not.toBeNull();
  });

  it('leaves an Escape that another handler already took', async () => {
    await openDrawer();
    const takeEscape = (event: KeyboardEvent) => event.preventDefault();
    document.addEventListener('keydown', takeEscape, true);

    try {
      fireEvent.keyDown(screen.getByRole('tab', { name: 'Overview' }), { key: 'Escape' });
    } finally {
      document.removeEventListener('keydown', takeEscape, true);
    }

    expect(drawer()).not.toBeNull();
  });

  // jsdom does not move focus on Tab: a key whose default action is not
  // prevented would leave the drawer in a browser.
  it('keeps Tab inside the drawer', async () => {
    await openDrawer();
    const focusedControl = () => {
      const focused = document.activeElement;
      return focused?.getAttribute('aria-label') || focused?.textContent || focused?.tagName;
    };
    const last = screen.getByRole('button', { name: 'false-positive' });

    last.focus();
    const tabLeaves = fireEvent.keyDown(last, { key: 'Tab' });
    expect({ tabLeaves, focused: focusedControl() })
      .toEqual({ tabLeaves: false, focused: 'Close evidence details' });

    const shiftTabLeaves = fireEvent.keyDown(document.activeElement || document.body, { key: 'Tab', shiftKey: true });
    expect({ shiftTabLeaves, focused: focusedControl() })
      .toEqual({ shiftTabLeaves: false, focused: 'false-positive' });
  });

  it('keeps focus in the drawer when the focused control goes away', async () => {
    const { dialog } = await openDrawer();
    fireEvent.click(screen.getByRole('tab', { name: 'Refs' }));
    const openReference = screen.getByRole('button', { name: `Open referenced object ${PAYLOAD_TARGET}` });
    openReference.focus();

    // The payload has no references, so its pane has no Refs tab.
    fireEvent.click(openReference);
    await screen.findByRole('button', { name: 'Back to loader' });
    expect(openReference.isConnected).toBe(false);
    expect(document.activeElement).toBe(dialog);

    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Close evidence details' }));
  });
});
