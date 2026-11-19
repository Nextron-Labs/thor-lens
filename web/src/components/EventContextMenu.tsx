import { useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { Box, Kbd, Menu, Text, TextInput } from '@mantine/core';
import {
  IconClock,
  IconCopy,
  IconFile,
  IconFilter,
  IconFolder,
  IconFolderOff,
  IconKey,
  IconSearch,
  IconStar,
  IconStarFilled,
  IconTag,
  IconUser,
} from '@tabler/icons-react';
import type { EventSummary } from '../api/types';
import { SHORTCUTS, shortcutKeyName, type KeyboardHandlers } from '../hooks/shortcuts';
import { extractParentPath } from '../hooks/useKeyboard';
import { entityPath, onlyArguments } from '../utils/entityPath';
import { getEventTimeState } from '../utils/eventTime';
import { AnchoredMenu } from './AnchoredMenu';

type RelatedElementType = 'username' | 'filename' | 'registryKey';

interface RelatedElementOption {
  type: RelatedElementType;
  label: string;
  value: string;
  icon: ReactNode;
}

interface EventContextMenuProps {
  event: EventSummary | null;
  position: { x: number; y: number } | null;
  onClose: () => void;
  onShowRelatedLocation: (path: string) => void;
  onShowRelatedTime: (timestamp: string) => void;
  onShowRelatedElement: (value: string) => void;
  // What b, t, Shift+F and Shift+P do to the selected event, done to this
  // menu's event.
  onToggleBookmark: (event: EventSummary) => void;
  onTag: (event: EventSummary) => void;
  onExcludeEntity: (event: EventSummary) => void;
  onExcludePath: (event: EventSummary) => void;
}

// The key of a timeline shortcut, shown beside its menu item; in the open
// menu it acts on the menu's event.
function shortcutKey(handler: keyof KeyboardHandlers): string {
  return SHORTCUTS.find((shortcut) => shortcut.handler === handler)!.keys[0];
}

const REGISTRY_PREFIXES = ['HKEY_', 'HKLM\\', 'HKCU\\', 'HKCR\\', 'HKU\\', 'HKCC\\'];

function looksLikePath(value: string): boolean {
  return value.includes('/') || value.includes('\\');
}

function getBasename(path: string): string {
  const lastSlash = Math.max(path.lastIndexOf('/'), path.lastIndexOf('\\'));
  return lastSlash >= 0 ? path.slice(lastSlash + 1) : path;
}

function stripQuotes(value: string): string {
  if (value.length >= 2) {
    const first = value[0];
    const last = value[value.length - 1];
    if ((first === '"' && last === '"') || (first === "'" && last === "'")) {
      return value.slice(1, -1);
    }
  }
  return value;
}

function looksLikeRegistryKey(value: string): boolean {
  const upper = value.toUpperCase();
  return REGISTRY_PREFIXES.some((prefix) => upper.startsWith(prefix));
}

// The name of a process whose command line THOR kept without its program
// (ctfmon.exe's `/QuitInfo:…`): its title, when that is one word. A process
// without a name is titled by its type, a standard log's finding by its
// message.
function nameOfProcessWithoutProgram(event: EventSummary): string {
  const lowerType = event.object_type.toLowerCase();
  const title = event.title.trim();
  if (!lowerType.includes('process') || !onlyArguments(event.entity)) return '';
  return /^\S+$/.test(title) && title.toLowerCase() !== lowerType ? title : '';
}

function buildRelatedElements(event: EventSummary): RelatedElementOption[] {
  const elements: RelatedElementOption[] = [];
  const entity = event.entity?.trim();
  if (!entity) return elements;
  const lowerType = event.object_type.toLowerCase();
  const isUserType = lowerType.includes('user');
  const isFileType = lowerType.includes('file');
  const isRegistryType = lowerType.includes('registry');

  if (isUserType) {
    elements.push({
      type: 'username',
      label: 'Username',
      value: entity,
      icon: <IconUser size={14} />,
    });
  }

  if (isFileType) {
    const filename = getBasename(stripQuotes(entity));
    if (filename) {
      elements.push({
        type: 'filename',
        label: 'Filename',
        value: filename,
        icon: <IconFile size={14} />,
      });
    }
  } else {
    // The program or file a command line or detection summary names, or the
    // name of a process whose command line names neither.
    const filename = getBasename(
      (looksLikePath(entity) ? entityPath(entity) : '') || nameOfProcessWithoutProgram(event),
    );
    if (filename) {
      elements.push({
        type: 'filename',
        label: 'Filename',
        value: filename,
        icon: <IconFile size={14} />,
      });
    }
  }

  if (isRegistryType || looksLikeRegistryKey(entity)) {
    elements.push({
      type: 'registryKey',
      label: 'Registry key',
      value: entity,
      icon: <IconKey size={14} />,
    });
  }

  return elements;
}

// What a copy item copies, named as its manual-copy field is.
interface CopyTarget {
  label: string;
  value: string;
}

export function EventContextMenu({ event, position, ...props }: EventContextMenuProps) {
  if (!event || !position) {
    return null;
  }
  // A new menu starts without the copy failure of the previous one.
  return (
    <OpenEventContextMenu
      key={`${event.event_id}:${position.x}:${position.y}`}
      event={event}
      position={position}
      {...props}
    />
  );
}

function OpenEventContextMenu({
  event,
  position,
  onClose,
  onShowRelatedLocation,
  onShowRelatedTime,
  onShowRelatedElement,
  onToggleBookmark,
  onTag,
  onExcludeEntity,
  onExcludePath,
}: EventContextMenuProps & { event: EventSummary; position: { x: number; y: number } }) {
  const [copyFailure, setCopyFailure] = useState<CopyTarget | null>(null);
  const dropdownRef = useRef<HTMLDivElement>(null);
  // What had the focus when the menu opened: the row it opened on, when the
  // keyboard or a click opened it. The focus goes back there when the menu
  // closes, unless an action (Tag…) moved it on.
  const [openedFrom] = useState(() => document.activeElement);

  const close = () => {
    const focused = document.activeElement;
    const focusInMenu = !focused || focused === document.body || Boolean(dropdownRef.current?.contains(focused));
    if (focusInMenu && openedFrom instanceof HTMLElement && openedFrom.isConnected) {
      openedFrom.focus({ preventScroll: true });
    }
    onClose();
  };

  // The write can be refused, and navigator.clipboard is undefined outside a
  // secure context (plain HTTP on a non-loopback host). On failure the menu
  // stays open with the value selected in a field, to copy it by hand.
  const copy = async (target: CopyTarget) => {
    try {
      await navigator.clipboard.writeText(target.value);
    } catch {
      setCopyFailure(target);
      return;
    }
    close();
  };

  const isPath = looksLikePath(event.entity);
  const parentPath = isPath ? extractParentPath(event.entity) : '';
  const canShowLocation = Boolean(parentPath && parentPath !== event.entity);
  const relatedElements = buildRelatedElements(event);
  // As the details' ±30 min: an untimed event's ts is no time.
  const hasTimestamp = getEventTimeState(event) === 'timed';
  const bookmarked = event.bookmark_categories?.includes('human') || false;

  // The analyst's actions, each with the key that does it to the selected
  // event; the key does it to this menu's event while the menu is open.
  const actions = [
    {
      key: shortcutKey('onToggleBookmark'),
      label: bookmarked ? 'Remove bookmark' : 'Bookmark',
      icon: bookmarked
        ? <IconStarFilled size={14} color="var(--mantine-color-forensicGreen-5)" />
        : <IconStar size={14} />,
      enabled: true,
      run: () => onToggleBookmark(event),
    },
    {
      key: shortcutKey('onFocusTag'),
      label: 'Tag…',
      icon: <IconTag size={14} />,
      enabled: true,
      run: () => onTag(event),
    },
    {
      key: shortcutKey('onAddEntityToExclusion'),
      label: 'Exclude entity',
      icon: <IconFilter size={14} />,
      enabled: Boolean(event.entity),
      run: () => onExcludeEntity(event),
    },
    {
      key: shortcutKey('onAddPathToExclusion'),
      label: 'Exclude path',
      icon: <IconFolderOff size={14} />,
      enabled: canShowLocation,
      run: () => onExcludePath(event),
    },
  ];
  const [bookmarkAction, tagAction, ...exclusionActions] = actions;

  const handleKeyDown = (keyEvent: KeyboardEvent<HTMLDivElement>) => {
    if (keyEvent.ctrlKey || keyEvent.metaKey || keyEvent.altKey) return;
    if (keyEvent.target instanceof HTMLInputElement) return;
    const key = shortcutKeyName(keyEvent);
    const action = actions.find((candidate) => candidate.key === key);
    if (!action) return;
    keyEvent.preventDefault();
    if (!action.enabled) return;
    action.run();
    close();
  };

  const actionItem = (action: typeof actions[number]) => (
    <Menu.Item
      key={action.key}
      leftSection={action.icon}
      rightSection={<Kbd size="xs" aria-hidden>{action.key}</Kbd>}
      aria-keyshortcuts={action.key}
      disabled={!action.enabled}
      onClick={() => {
        if (!action.enabled) return;
        action.run();
        close();
      }}
    >
      {action.label}
    </Menu.Item>
  );

  return (
    <AnchoredMenu x={position.x} y={position.y} onClose={close} dropdownRef={dropdownRef} onKeyDown={handleKeyDown}>
      <Menu.Label>
        <Text size="xs" lineClamp={1} maw={220} title={event.title || event.entity}>
          {event.title || event.entity}
        </Text>
      </Menu.Label>
      <Menu.Divider />
      {actionItem(bookmarkAction)}
      {actionItem(tagAction)}
      <Menu.Divider />
      <Menu.Label>Show related events</Menu.Label>
      <Menu.Item
        leftSection={<IconFolder size={14} />}
        disabled={!canShowLocation}
        onClick={() => {
          if (canShowLocation) {
            onShowRelatedLocation(parentPath);
            close();
          }
        }}
      >
        Based on location
      </Menu.Item>
      <Menu.Item
        leftSection={<IconClock size={14} />}
        disabled={!hasTimestamp}
        onClick={() => {
          if (hasTimestamp) {
            onShowRelatedTime(event.ts);
            close();
          }
        }}
      >
        Based on time
      </Menu.Item>
      {relatedElements.length > 0 ? (
        relatedElements.map((element) => (
          <Menu.Item
            key={`${element.type}-${element.value}`}
            leftSection={element.icon}
            onClick={() => {
              onShowRelatedElement(element.value);
              close();
            }}
          >
            <Text size="xs" lineClamp={1} maw={220}>
              {element.label}: {element.value}
            </Text>
          </Menu.Item>
        ))
      ) : (
        <Menu.Item leftSection={<IconSearch size={14} />} disabled style={{ fontSize: 12 }}>
          Based on element (no data)
        </Menu.Item>
      )}
      <Menu.Divider />
      <Menu.Item
        leftSection={<IconCopy size={14} />}
        closeMenuOnClick={false}
        onClick={() => void copy({ label: 'event ID', value: event.event_id })}
      >
        Copy event ID
      </Menu.Item>
      <Menu.Item
        leftSection={<IconCopy size={14} />}
        closeMenuOnClick={false}
        disabled={!event.entity}
        onClick={() => void copy({ label: 'entity', value: event.entity })}
      >
        Copy entity
      </Menu.Item>
      {copyFailure ? (
        <Box px="sm" py={4} maw={240}>
          <Text size="xs" c="red" role="alert">
            Could not copy automatically. Press Ctrl+C (Cmd+C on macOS) to copy the selected {copyFailure.label}.
          </Text>
          <TextInput
            size="xs"
            mt={4}
            readOnly
            autoFocus
            aria-label={copyFailure.label.charAt(0).toUpperCase() + copyFailure.label.slice(1)}
            value={copyFailure.value}
            onFocus={(focusEvent) => focusEvent.currentTarget.select()}
          />
        </Box>
      ) : null}
      <Menu.Divider />
      {exclusionActions.map(actionItem)}
    </AnchoredMenu>
  );
}
