import { useState, type ReactNode } from 'react';
import { Box, Menu, Text, TextInput } from '@mantine/core';
import { IconClock, IconCopy, IconFile, IconFolder, IconKey, IconSearch, IconUser } from '@tabler/icons-react';
import type { EventSummary } from '../api/types';
import { extractParentPath } from '../hooks/useKeyboard';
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

function extractFilename(value: string): string {
  const trimmed = value.trim();
  if (!trimmed) return '';

  const quotedMatch = trimmed.match(/["']([^"']*[\\/][^"']+)["']/g);
  if (quotedMatch && quotedMatch.length > 0) {
    const last = quotedMatch[quotedMatch.length - 1];
    const unquoted = stripQuotes(last);
    return getBasename(unquoted);
  }

  const pathMatches = trimmed.match(/[A-Za-z]:\\[^ \t\r\n"']+|\/[^ \t\r\n"']+/g);
  if (pathMatches && pathMatches.length > 0) {
    return getBasename(pathMatches[pathMatches.length - 1]);
  }

  const spaceIndex = trimmed.indexOf(' ');
  if (spaceIndex > 0) {
    return getBasename(trimmed.slice(0, spaceIndex));
  }

  return getBasename(trimmed);
}

function looksLikeRegistryKey(value: string): boolean {
  const upper = value.toUpperCase();
  return REGISTRY_PREFIXES.some((prefix) => upper.startsWith(prefix));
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
  } else if (looksLikePath(entity)) {
    const filename = extractFilename(entity);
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
}: EventContextMenuProps & { event: EventSummary; position: { x: number; y: number } }) {
  const [copyFailure, setCopyFailure] = useState<CopyTarget | null>(null);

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
    onClose();
  };

  const isPath = looksLikePath(event.entity);
  const parentPath = isPath ? extractParentPath(event.entity) : '';
  const canShowLocation = Boolean(parentPath && parentPath !== event.entity);
  const relatedElements = buildRelatedElements(event);

  return (
    <AnchoredMenu x={position.x} y={position.y} onClose={onClose}>
      <Menu.Label>
        <Text size="xs" lineClamp={1} maw={220} title={event.title || event.entity}>
          {event.title || event.entity}
        </Text>
      </Menu.Label>
      <Menu.Divider />
      <Menu.Label>Show related events</Menu.Label>
      <Menu.Item
        leftSection={<IconFolder size={14} />}
        disabled={!canShowLocation}
        onClick={() => {
          if (canShowLocation) {
            onShowRelatedLocation(parentPath);
            onClose();
          }
        }}
      >
        Based on location
      </Menu.Item>
      <Menu.Item
        leftSection={<IconClock size={14} />}
        onClick={() => {
          onShowRelatedTime(event.ts);
          onClose();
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
              onClose();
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
    </AnchoredMenu>
  );
}
