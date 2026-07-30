import { useRef, useEffect, useState, useCallback } from 'react';
import { Box, Table, Text, Badge, ScrollArea, Center, Loader, Menu, Button, Checkbox, Group } from '@mantine/core';
import { IconStarFilled, IconColumns, IconChevronDown, IconLoader, IconMessageCircle } from '@tabler/icons-react';
import type { EventSummary, ExclusionFilter } from '../api/types';
import type { Filters } from '../hooks/useAppState';
import { getObjectTypeColor } from '../theme';
import { formatEventTime } from '../utils/eventTime';
import { ActiveFilterSummary } from './ActiveFilterSummary';

const MIN_COLUMN_WIDTH = 50;

// Available columns with default widths - adjusted for better fit
const ALL_COLUMNS = [
  { id: 'score', label: 'Score', defaultVisible: true, defaultWidth: MIN_COLUMN_WIDTH },
  { id: 'level', label: 'Level', defaultVisible: false, defaultWidth: 55 },
  { id: 'time', label: 'Time (UTC)', defaultVisible: true, defaultWidth: 115 },
  { id: 'hostname', label: 'Host', defaultVisible: false, defaultWidth: 110 },
  { id: 'type', label: 'Type', defaultVisible: true, defaultWidth: 90 },
  { id: 'time_kind', label: 'Time Kind', defaultVisible: true, defaultWidth: 65 },
  { id: 'title', label: 'Title', defaultVisible: true, defaultWidth: 220 },
  { id: 'entity', label: 'Entity', defaultVisible: true, defaultWidth: 450 },
  { id: 'tags', label: 'Tags', defaultVisible: false, defaultWidth: 90 },
] as const;

type ColumnId = typeof ALL_COLUMNS[number]['id'];

// Default column widths
const DEFAULT_COLUMN_WIDTHS: Record<ColumnId, number> = Object.fromEntries(
  ALL_COLUMNS.map(c => [c.id, c.defaultWidth])
) as Record<ColumnId, number>;

// Get color for score value (0 = gray, higher = warmer colors)
// INFO (< 40) = green, NOTICE (40-59) = blue
function getScoreColor(score: number): string {
  if (score === 0) return 'var(--mantine-color-dark-4)';
  if (score < 40) return 'var(--mantine-color-forensicGreen-4)';  // INFO level
  if (score < 60) return 'var(--mantine-color-forensicBlue-4)';   // NOTICE level
  if (score < 70) return 'var(--mantine-color-forensicYellow-4)';
  if (score < 85) return 'var(--mantine-color-forensicYellow-6)';
  return 'var(--mantine-color-forensicRed-5)';
}

// Get color for THOR severity level
function getLevelColor(level: string): string {
  switch (level) {
    case 'Alert': return 'var(--mantine-color-forensicRed-5)';
    case 'Warning': return 'var(--mantine-color-forensicYellow-4)';
    case 'Notice': return 'var(--mantine-color-forensicBlue-4)';
    case 'Info': return 'var(--mantine-color-dark-3)';
    default: return 'var(--mantine-color-dark-4)';
  }
}

interface EventTableProps {
  events: EventSummary[];
  selectedEventId: string | null;
  loading: boolean;
  loadingMore: boolean;
  hasMore: boolean;
  filters: Filters;
  exclusionFilters: ExclusionFilter[];
  onSelectEvent: (event: EventSummary) => void;
  onLoadMore: () => void;
  onOpenContextMenu?: (event: EventSummary, position: { x: number; y: number }) => void;
}

export function EventTable({
  events,
  selectedEventId,
  loading,
  loadingMore,
  hasMore,
  filters,
  exclusionFilters,
  onSelectEvent,
  onLoadMore,
  onOpenContextMenu,
}: EventTableProps) {
  const selectedRef = useRef<HTMLTableRowElement>(null);
  const viewportRef = useRef<HTMLDivElement>(null);
  const [visibleColumns, setVisibleColumns] = useState<Set<ColumnId>>(
    new Set(ALL_COLUMNS.filter(c => c.defaultVisible).map(c => c.id))
  );
  const [columnWidths, setColumnWidths] = useState<Record<ColumnId, number>>(DEFAULT_COLUMN_WIDTHS);
  const [resizingColumn, setResizingColumn] = useState<ColumnId | null>(null);

  // Handle column resize
  const handleResizeStart = useCallback((columnId: ColumnId, e: React.MouseEvent) => {
    e.preventDefault();
    e.stopPropagation();
    const startX = e.clientX;
    const startWidth = columnWidths[columnId];

    const handleMouseMove = (moveEvent: MouseEvent) => {
      const delta = moveEvent.clientX - startX;
      const newWidth = Math.max(MIN_COLUMN_WIDTH, startWidth + delta);
      setColumnWidths(prev => ({ ...prev, [columnId]: newWidth }));
    };

    const handleMouseUp = () => {
      setResizingColumn(null);
      document.removeEventListener('mousemove', handleMouseMove);
      document.removeEventListener('mouseup', handleMouseUp);
    };

    setResizingColumn(columnId);
    document.addEventListener('mousemove', handleMouseMove);
    document.addEventListener('mouseup', handleMouseUp);
  }, [columnWidths]);

  const selectedEventIndex = selectedEventId
    ? events.findIndex(event => event.event_id === selectedEventId)
    : -1;

  // Center the selected row after a filter reload. Depending on the selected
  // index avoids jumping back when infinite scrolling merely appends rows.
  useEffect(() => {
    if (!loading && selectedEventIndex >= 0 && selectedRef.current) {
      selectedRef.current.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
  }, [selectedEventId, selectedEventIndex, loading]);

  // Infinite scroll: load more when near bottom
  const handleScroll = useCallback(() => {
    const viewport = viewportRef.current;
    if (!viewport || loadingMore || !hasMore) return;
    
    const { scrollTop, scrollHeight, clientHeight } = viewport;
    // Load more when within 200px of bottom
    if (scrollHeight - scrollTop - clientHeight < 200) {
      onLoadMore();
    }
  }, [loadingMore, hasMore, onLoadMore]);

  // Attach scroll listener
  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    
    viewport.addEventListener('scroll', handleScroll);
    return () => viewport.removeEventListener('scroll', handleScroll);
  }, [handleScroll]);

  const toggleColumn = (columnId: ColumnId) => {
    setVisibleColumns(prev => {
      const next = new Set(prev);
      if (next.has(columnId)) {
        next.delete(columnId);
      } else {
        next.add(columnId);
      }
      return next;
    });
  };

  if (loading) {
    return (
      <Center h="100%" style={{ background: 'var(--mantine-color-dark-8)' }}>
        <Loader size="sm" color="forensicBlue" />
      </Center>
    );
  }

  if (events.length === 0) {
    return (
      <Box style={{ flex: 1, background: 'var(--mantine-color-dark-8)', display: 'flex', flexDirection: 'column' }}>
        <TableHeader visibleColumns={visibleColumns} onToggleColumn={toggleColumn} />
        <Center style={{ flex: 1, padding: 'var(--mantine-spacing-lg)' }}>
          <Box style={{ textAlign: 'center' }}>
            <Text size="sm" fw={600} mb="md">
              No events found.
            </Text>
            <ActiveFilterSummary filters={filters} exclusionFilters={exclusionFilters} />
          </Box>
        </Center>
      </Box>
    );
  }

  return (
    <Box style={{ flex: 1, background: 'var(--mantine-color-dark-8)', display: 'flex', flexDirection: 'column', minHeight: 0 }}>
      <TableHeader visibleColumns={visibleColumns} onToggleColumn={toggleColumn} />
      <ScrollArea viewportRef={viewportRef} style={{ flex: 1 }} scrollbarSize={8}>
        <Table
          highlightOnHover
          verticalSpacing={4}
          horizontalSpacing="sm"
          layout="fixed"
          styles={{
            table: {
              fontSize: 11,
              tableLayout: 'fixed',
              // Use min-width based on visible column widths to prevent elastic behavior
              minWidth: Array.from(visibleColumns).reduce((sum, colId) => sum + columnWidths[colId], 0),
            },
            thead: {
              position: 'sticky',
              top: 0,
              background: 'var(--mantine-color-dark-7)',
              zIndex: 1,
            },
            th: {
              fontSize: 10,
              fontWeight: 600,
              textTransform: 'uppercase',
              color: 'var(--mantine-color-dark-2)',
              borderBottom: '1px solid var(--mantine-color-dark-5)',
            },
            td: {
              borderBottom: '1px solid var(--mantine-color-dark-5)',
              overflow: 'hidden',
              textOverflow: 'ellipsis',
              whiteSpace: 'nowrap',
            },
            tr: {
              cursor: 'pointer',
            },
          }}
        >
          <Table.Thead>
            <Table.Tr>
              {ALL_COLUMNS.filter(col => visibleColumns.has(col.id)).map(col => (
                <Table.Th 
                  key={col.id}
                  style={{ 
                    width: columnWidths[col.id], 
                    position: 'relative',
                    userSelect: resizingColumn ? 'none' : undefined,
                  }}
                >
                  {col.label}
                  <Box
                    onMouseDown={(e) => handleResizeStart(col.id, e)}
                    style={{
                      position: 'absolute',
                      right: 0,
                      top: 0,
                      bottom: 0,
                      width: 6,
                      cursor: 'col-resize',
                      background: resizingColumn === col.id ? 'var(--mantine-color-forensicBlue-5)' : 'transparent',
                    }}
                    onMouseEnter={(e) => {
                      if (!resizingColumn) {
                        e.currentTarget.style.background = 'var(--mantine-color-dark-4)';
                      }
                    }}
                    onMouseLeave={(e) => {
                      if (!resizingColumn) {
                        e.currentTarget.style.background = 'transparent';
                      }
                    }}
                  />
                </Table.Th>
              ))}
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {events.map((event) => {
              const isSelected = event.event_id === selectedEventId;
              return (
                <Table.Tr
                  key={event.event_id}
                  ref={isSelected ? selectedRef : undefined}
                  onClick={() => onSelectEvent(event)}
                  onContextMenu={(e) => {
                    if (!onOpenContextMenu) return;
                    e.preventDefault();
                    onOpenContextMenu(event, { x: e.clientX, y: e.clientY });
                  }}
                  style={{
                    background: isSelected ? 'var(--mantine-color-dark-6)' : undefined,
                    borderLeft: isSelected ? '2px solid var(--mantine-color-forensicBlue-5)' : undefined,
                  }}
                >
                  {visibleColumns.has('score') && (
                    <Table.Td style={{ width: columnWidths.score }}>
                      {event.score > 0 ? (
                        <Badge
                          size="xs"
                          variant="filled"
                          style={{
                            backgroundColor: getScoreColor(event.score),
                            color: '#000',
                            fontWeight: 600,
                            minWidth: 32,
                            textAlign: 'center',
                          }}
                        >
                          {Math.round(event.score)}
                        </Badge>
                      ) : (
                        <Text size="xs" c="dimmed" style={{ fontSize: 10 }}>-</Text>
                      )}
                    </Table.Td>
                  )}
                  {visibleColumns.has('level') && (
                    <Table.Td style={{ width: columnWidths.level }}>
                      {event.level ? (
                        <Text size="xs" style={{ fontSize: 10, color: getLevelColor(event.level) }}>
                          {event.level}
                        </Text>
                      ) : (
                        <Text size="xs" c="dimmed" style={{ fontSize: 10 }}>-</Text>
                      )}
                    </Table.Td>
                  )}
                  {visibleColumns.has('time') && (
                    <Table.Td style={{ width: columnWidths.time }}>
                      <Text size="xs" c="dimmed" ff="monospace" style={{ fontSize: 10 }}>
                        {formatEventTime(event, true)}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('hostname') && (
                    <Table.Td style={{ width: columnWidths.hostname }}>
                      <Text size="xs" c="dimmed" ff="monospace" style={{ fontSize: 10, overflow: 'hidden', textOverflow: 'ellipsis' }}>
                        {event.hostname || '-'}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('type') && (
                    <Table.Td style={{ width: columnWidths.type }}>
                      <Badge
                        size="xs"
                        variant="filled"
                        style={{
                          backgroundColor: getObjectTypeColor(event.object_type),
                          color: '#000',
                          fontWeight: 600,
                        }}
                      >
                        {event.object_type}
                      </Badge>
                    </Table.Td>
                  )}
                  {visibleColumns.has('time_kind') && (
                    <Table.Td style={{ width: columnWidths.time_kind }}>
                      <Text size="xs" c="dimmed" style={{ fontSize: 10 }}>
                        {event.time_kind || '-'}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('title') && (
                    <Table.Td style={{ width: columnWidths.title }}>
                      <Box style={{ display: 'flex', alignItems: 'center', gap: 4, overflow: 'hidden' }}>
                        {event.bookmarked && (
                          <IconStarFilled size={12} style={{ flexShrink: 0, color: 'var(--mantine-color-forensicYellow-4)' }} />
                        )}
                        {(event.comment_count || 0) > 0 && (
                          <Badge
                            size="xs"
                            variant="light"
                            color="forensicBlue"
                            leftSection={<IconMessageCircle size={10} />}
                            style={{ flexShrink: 0, textTransform: 'none' }}
                          >
                            {event.comment_count}
                          </Badge>
                        )}
                        <Text size="xs" style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
                          {event.title}
                        </Text>
                      </Box>
                    </Table.Td>
                  )}
                  {visibleColumns.has('entity') && (
                    <Table.Td style={{ width: columnWidths.entity }} title={event.entity}>
                      <Text size="xs" c="dimmed" style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
                        {event.entity}
                      </Text>
                    </Table.Td>
                  )}
                  {visibleColumns.has('tags') && (
                    <Table.Td style={{ width: columnWidths.tags }}>
                      {event.tags && event.tags.length > 0 && (
                        <Group gap={2}>
                          {event.tags.slice(0, 2).map(tag => (
                            <Badge key={tag} size="xs" variant="light" color="forensicGreen">
                              {tag}
                            </Badge>
                          ))}
                          {event.tags.length > 2 && (
                            <Text size="xs" c="dimmed">+{event.tags.length - 2}</Text>
                          )}
                        </Group>
                      )}
                    </Table.Td>
                  )}
                </Table.Tr>
              );
            })}
          </Table.Tbody>
        </Table>
        {/* Loading more indicator */}
        {loadingMore && (
          <Center py="sm">
            <Group gap="xs">
              <IconLoader size={14} className="spin" style={{ animation: 'spin 1s linear infinite' }} />
              <Text size="xs" c="dimmed">Loading more events...</Text>
            </Group>
          </Center>
        )}
        {/* End of results indicator */}
        {!hasMore && events.length > 0 && (
          <Center py="sm">
            <Text size="xs" c="dimmed">All {events.length} events loaded</Text>
          </Center>
        )}
      </ScrollArea>
    </Box>
  );
}

// Table header with column selector
function TableHeader({ 
  visibleColumns, 
  onToggleColumn 
}: { 
  visibleColumns: Set<ColumnId>; 
  onToggleColumn: (id: ColumnId) => void;
}) {
  return (
    <Box px="sm" py={4} style={{ background: 'var(--mantine-color-dark-7)', borderBottom: '1px solid var(--mantine-color-dark-5)' }}>
      <Group justify="flex-end">
        <Menu shadow="md" width={180} position="bottom-end">
          <Menu.Target>
            <Button 
              variant="subtle" 
              size="xs" 
              color="gray"
              leftSection={<IconColumns size={14} />}
              rightSection={<IconChevronDown size={12} />}
            >
              Columns
            </Button>
          </Menu.Target>
          <Menu.Dropdown>
            <Menu.Label>Visible columns</Menu.Label>
            {ALL_COLUMNS.map(col => (
              <Menu.Item
                key={col.id}
                onClick={() => onToggleColumn(col.id)}
                closeMenuOnClick={false}
              >
                <Checkbox
                  checked={visibleColumns.has(col.id)}
                  onChange={(e) => {
                    e.stopPropagation();
                    onToggleColumn(col.id);
                  }}
                  label={col.label}
                  size="xs"
                  styles={{ input: { cursor: 'pointer' }, label: { cursor: 'pointer' } }}
                />
              </Menu.Item>
            ))}
          </Menu.Dropdown>
        </Menu>
      </Group>
    </Box>
  );
}
