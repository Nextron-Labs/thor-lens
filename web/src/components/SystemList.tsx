import { ActionIcon, Badge, Box, Button, Group, Text, TextInput } from '@mantine/core';
import { IconArrowDown, IconArrowUp, IconBinaryTree, IconSearch, IconUserSearch } from '@tabler/icons-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, SystemListColumn, SystemListResponse, SystemListRow } from '../api/types';
import { useTreeColumnWidths, type TreeColumn } from '../hooks/useTreeColumnWidths';
import { isAbortError } from '../utils/abort';
import { formatUtcDateTime } from '../utils/eventTime';
import { formatCount } from '../utils/format';
import { fileTreePathOf, sameAccount } from '../utils/systemTree';
import { getThorScoreColor, getThorScoreLabel, minScoreFilterLabel } from '../utils/thorScore';
import { MinScoreControl } from './MinScoreControl';
import { FilteredEmpty } from './FilteredEmpty';
import type { SystemUserHandler } from './SystemUserMenu';
import { ResizableTreeTh, TreeFillerTh } from './TreeColumns';
import { tourAnchor } from '../tour/tours';

type ListState =
  | { key: string; status: 'ready'; list: SystemListResponse }
  | { key: string; status: 'error'; message: string };

// The order of a list: a column and its direction, or the server's, which is
// the highest score first.
interface Order {
  column: number;
  descending: boolean;
}

// The rows of one page of a list (internal/storage/system_lists.go).
const PAGE_ROWS = 5000;
// The first column names the row, so it starts wider than its values need.
const FIRST_COLUMN_MIN_WIDTH = 200;
// A column is as wide as its longest value among the first rows, within
// these bounds; a character of the table's font is about 6.7 px wide.
const MIN_DEFAULT_WIDTH = 64;
const MAX_DEFAULT_WIDTH = 340;
const SAMPLED_ROWS = 300;
const CHARACTER_WIDTH = 6.7;
const CELL_PADDING = 18;

function defaultWidth(column: SystemListColumn, index: number, rows: SystemListRow[]): number {
  let longest = column.label.length + 2;
  for (const row of rows.slice(0, SAMPLED_ROWS)) {
    longest = Math.max(longest, cellText(column, row.cells[index]).length);
  }
  return Math.round(Math.min(MAX_DEFAULT_WIDTH, Math.max(MIN_DEFAULT_WIDTH, longest * CHARACTER_WIDTH + CELL_PADDING)));
}
const SCORE_COLUMN: TreeColumn = { id: '~score', label: 'Score', width: 58, className: 'process-view-score' };
const TYPE_COLUMN: TreeColumn = { id: '~type', label: 'Logged as', width: 150 };

// A time as THOR wrote it, in UTC, or the text itself when it is no time.
function cellText(column: SystemListColumn, value: string | null): string {
  if (value === null) return '';
  if (column.kind !== 'time') return value;
  const time = new Date(value);
  // THOR writes the year 1 or 1899 for "never".
  if (Number.isNaN(time.getTime()) || time.getUTCFullYear() < 1971) return '';
  return formatUtcDateTime(value).replace(/ UTC$/, '');
}

function compareCells(column: SystemListColumn, left: string | null, right: string | null): number {
  if (left === right) return 0;
  // A row without the value comes last, whatever the direction.
  if (left === null) return 1;
  if (right === null) return -1;
  if (column.kind === 'number') return Number(left) - Number(right);
  if (column.kind === 'time') return new Date(left).getTime() - new Date(right).getTime();
  return left.localeCompare(right, undefined, { numeric: true, sensitivity: 'base' });
}

// One list of a system, such as its services or network connections: a row
// for each object THOR logged, with the fields of its type. A row opens the
// object in the evidence details.
export function SystemList({
  system,
  list: listId,
  label,
  user = null,
  onUser,
  onClearUser,
  initialMinScore = 0,
  onMinScoreChange,
  onShowPath,
  onSelectEvent,
}: {
  // The minimum score the list starts with, and a change of it by the
  // analyst.
  initialMinScore?: number;
  onMinScoreChange?: (minScore: number) => void;
  // The key of the system's scan, and the ID and name of the list.
  system: string;
  list: string;
  label: string;
  // The account the system is narrowed to: a list that names accounts keeps
  // the rows of this one.
  user?: string | null;
  // An account was chosen in a column of accounts, and a path in a column of
  // file paths.
  onUser?: SystemUserHandler;
  onShowPath?: (displayPath: string) => void;
  // Shows every account again.
  onClearUser?: () => void;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const key = `${system}|${listId}`;
  const [state, setState] = useState<ListState | null>(null);
  const [query, setQuery] = useState('');
  const [minScore, setMinScore] = useState(initialMinScore);
  const changeMinScore = (value: number) => {
    setMinScore(value);
    onMinScoreChange?.(value);
  };
  const [order, setOrder] = useState<Order | null>(null);
  const [selectedRow, setSelectedRow] = useState<number | null>(null);
  const [opening, setOpening] = useState<number | null>(null);
  const [openError, setOpenError] = useState<string | null>(null);
  const [loadingMore, setLoadingMore] = useState(false);
  const [moreError, setMoreError] = useState<string | null>(null);
  const tableRef = useRef<HTMLTableElement>(null);

  // The parent keys the list by system and list, so it starts empty.
  useEffect(() => {
    const controller = new AbortController();
    api.getSystemList(system, listId, 0, controller.signal)
      .then((list) => setState({ key, status: 'ready', list }))
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        setState({ key, status: 'error', message: error instanceof Error ? error.message : 'The list could not be loaded' });
      });
    return () => controller.abort();
  }, [key, listId, system]);

  const list = state?.key === key && state.status === 'ready' ? state.list : null;
  // A list of several object types says which one a row is.
  const mixed = useMemo(
    () => new Set(list?.rows.map((row) => row.object_type)).size > 1,
    [list],
  );
  // The columns as the table has them: the name, the score beside it, in
  // view however wide the list is, then the other values.
  const sized = useMemo<TreeColumn[]>(() => [
    ...(list ? [{
      id: `~first:${list.columns[0].id}`,
      label: list.columns[0].label,
      width: Math.max(FIRST_COLUMN_MIN_WIDTH, defaultWidth(list.columns[0], 0, list.rows) + 24),
      minWidth: 120,
      className: 'process-view-name',
    }] : []),
    SCORE_COLUMN,
    ...(list?.columns.slice(1) ?? []).map((column, index) => ({
      id: column.id,
      label: column.label,
      width: defaultWidth(column, index + 1, list?.rows ?? []),
      className: column.kind === 'number' ? 'process-view-number' : undefined,
    })),
    ...(mixed ? [TYPE_COLUMN] : []),
  ], [list, mixed]);
  const columns = useTreeColumnWidths(`list:${listId}`, sized);

  // The columns that hold an account: a list that has one follows the
  // account the system is narrowed to.
  const userColumns = useMemo(
    () => (list?.columns ?? []).flatMap((column, index) => (column.link === 'user' ? [index] : [])),
    [list],
  );
  const narrowed = Boolean(user) && userColumns.length > 0;

  // Each row with its place in the list, which names it while the list is
  // filtered and sorted.
  const rows = useMemo(() => {
    if (!list) return [];
    const needle = query.trim().toLowerCase();
    let shown = list.rows.map((row, index) => ({ row, index }));
    if (minScore > 0) shown = shown.filter(({ row }) => row.score >= minScore);
    if (user && userColumns.length > 0) {
      shown = shown.filter(({ row }) => userColumns.some((column) => sameAccount(row.cells[column], user)));
    }
    if (needle) {
      shown = shown.filter(({ row }) => row.object_type.toLowerCase().includes(needle)
        || row.cells.some((cell) => cell?.toLowerCase().includes(needle)));
    }
    if (order) {
      const column = list.columns[order.column];
      shown = [...shown].sort((left, right) => {
        const leftCell = left.row.cells[order.column];
        const rightCell = right.row.cells[order.column];
        const compared = compareCells(column, leftCell, rightCell);
        // A missing value stays last in either direction.
        if (leftCell === null || rightCell === null) return compared || left.index - right.index;
        return (order.descending ? -compared : compared) || left.index - right.index;
      });
    }
    return shown;
  }, [list, minScore, order, query, user, userColumns]);

  const open = useCallback(async (row: SystemListRow, index: number) => {
    setOpening(index);
    setOpenError(null);
    setSelectedRow(index);
    try {
      await onSelectEvent(await api.getEventDetail(row.event_id));
    } catch (error) {
      setOpenError(error instanceof Error ? error.message : 'The entry could not be opened');
    } finally {
      setOpening(null);
    }
  }, [onSelectEvent]);

  // The next page continues the list where the loaded rows end.
  const loadMore = useCallback(async () => {
    if (!list) return;
    setLoadingMore(true);
    setMoreError(null);
    try {
      const page = await api.getSystemList(system, listId, list.rows.length);
      setState((previous) => (previous?.key === key && previous.status === 'ready'
        ? { ...previous, list: { ...previous.list, rows: [...previous.list.rows, ...page.rows], total: page.total || previous.list.total } }
        : previous));
    } catch (error) {
      setMoreError(error instanceof Error ? error.message : 'The rows could not be loaded');
    } finally {
      setLoadingMore(false);
    }
  }, [key, list, listId, system]);

  // A click on a heading sorts by it, a second one the other way round, a
  // third one returns to the highest score first.
  const sortBy = (column: number) => setOrder((previous) => {
    if (previous?.column !== column) return { column, descending: false };
    return previous.descending ? null : { column, descending: true };
  });
  const sortButton = (column: number, columnLabel: string) => {
    const active = order?.column === column;
    return (
      <button
        type="button"
        className="system-list-sort"
        aria-label={`Sort by ${columnLabel}`}
        aria-pressed={active}
        onClick={() => sortBy(column)}
      >
        {columnLabel}
        {active ? (order.descending ? <IconArrowDown size={11} /> : <IconArrowUp size={11} />) : null}
      </button>
    );
  };

  // The way from a path to the file tree, for a value that is one.
  const pathLink = (value: string) => (onShowPath && fileTreePathOf(value) ? (
    <ActionIcon
      size="xs"
      variant="subtle"
      color="gray"
      className="system-path-link"
      aria-label={`Show ${value} in the file tree`}
      title="Show in the file tree"
      onClick={(click) => {
        click.stopPropagation();
        onShowPath(value);
      }}
    >
      <IconBinaryTree size={12} />
    </ActionIcon>
  ) : null);
  // The first column opens its row, so an account there has an icon for the
  // ways to its other traces.
  const userLink = (value: string) => (onUser ? (
    <ActionIcon
      size="xs"
      variant="subtle"
      color="gray"
      className="system-path-link"
      aria-label={`Where else ${value} appears in this system`}
      title="Processes, files and other traces of this account"
      onClick={(click) => {
        click.stopPropagation();
        onUser(value, { x: click.clientX, y: click.clientY });
      }}
    >
      <IconUserSearch size={12} />
    </ActionIcon>
  ) : null);
  // A cell of accounts opens the ways to that account's other traces, and
  // a cell of paths the file tree.
  const linked = (column: SystemListColumn, value: string) => {
    if (!value) return value;
    if (column.link === 'user' && onUser) {
      return (
        <button
          type="button"
          className="system-link"
          title={`Where else ${value} appears in this system`}
          onClick={(click) => {
            click.stopPropagation();
            onUser(value, { x: click.clientX, y: click.clientY });
          }}
        >
          {value}
        </button>
      );
    }
    if (column.link === 'path') {
      const link = pathLink(value);
      return link ? <span className="system-path-cell"><span>{value}</span>{link}</span> : value;
    }
    return value;
  };

  // Up and Down move between the rows.
  const handleKeyDown = (press: React.KeyboardEvent<HTMLTableElement>) => {
    const button = press.target instanceof HTMLElement
      ? press.target.closest<HTMLButtonElement>('button[data-list-row]')
      : null;
    if (!button || press.altKey || press.ctrlKey || press.metaKey) return;
    if (press.key !== 'ArrowDown' && press.key !== 'ArrowUp') return;
    const buttons = Array.from(tableRef.current?.querySelectorAll<HTMLButtonElement>('button[data-list-row]') ?? []);
    const next = buttons[buttons.indexOf(button) + (press.key === 'ArrowDown' ? 1 : -1)];
    if (next) {
      press.preventDefault();
      next.focus();
    }
  };

  let body: React.ReactNode;
  if (state?.key === key && state.status === 'error') {
    body = <Text size="sm" c="red" role="alert" p="md">{state.message}</Text>;
  } else if (!list) {
    body = <Text size="sm" c="dimmed" p="md" aria-busy="true">Loading…</Text>;
  } else if (list.rows.length === 0) {
    body = <Text size="sm" c="dimmed" p="md">The log of this system has no such objects.</Text>;
  } else {
    const first = list.columns[0];
    body = (
      <Box className="process-view-scroll" {...tourAnchor('system-rows')}>
        <table
          ref={tableRef}
          className="process-view-table system-list-table"
          // A window narrower than the columns scrolls sideways.
          style={{ minWidth: columns.total }}
          onKeyDown={handleKeyDown}
        >
          <thead>
            <tr>
              <ResizableTreeTh column={sized[0]} columns={columns}>{sortButton(0, first.label)}</ResizableTreeTh>
              <ResizableTreeTh column={SCORE_COLUMN} columns={columns} />
              {list.columns.slice(1).map((column, index) => (
                <ResizableTreeTh key={column.id} column={sized[index + 2]} columns={columns}>
                  {sortButton(index + 1, column.label)}
                </ResizableTreeTh>
              ))}
              {mixed ? <ResizableTreeTh column={TYPE_COLUMN} columns={columns} /> : null}
              <TreeFillerTh />
            </tr>
          </thead>
          <tbody>
            {rows.map(({ row, index }) => {
              const selected = index === selectedRow;
              const name = cellText(first, row.cells[0]) || '(unnamed)';
              return (
                <tr
                  key={index}
                  className={`process-view-row process-view-row--linked${selected ? ' process-view-row--selected' : ''}`}
                  onClick={opening === null ? () => void open(row, index) : undefined}
                >
                  <td className="process-view-name" title={name}>
                    <button
                      type="button"
                      className="process-view-open system-tree-path"
                      data-list-row={index}
                      aria-current={selected ? 'true' : undefined}
                      aria-busy={opening === index || undefined}
                      disabled={opening === index}
                      onClick={(click) => {
                        click.stopPropagation();
                        void open(row, index);
                      }}
                    >
                      {name}
                    </button>
                    {first.link === 'path' ? pathLink(name) : null}
                    {first.link === 'user' && row.cells[0] ? userLink(name) : null}
                  </td>
                  <td className="process-view-score">
                    {row.score > 0 ? (
                      <Badge
                        size="xs"
                        variant="filled"
                        className="process-tree-score"
                        title={getThorScoreLabel(row.score)}
                        style={{ backgroundColor: getThorScoreColor(row.score, 'css'), color: '#000' }}
                      >
                        {Math.round(row.score)}
                      </Badge>
                    ) : null}
                  </td>
                  {list.columns.slice(1).map((column, cell) => {
                    const value = cellText(column, row.cells[cell + 1]);
                    return (
                      <td
                        key={column.id}
                        className={column.kind === 'number' ? 'process-view-number' : undefined}
                        title={value || undefined}
                      >
                        {linked(column, value)}
                      </td>
                    );
                  })}
                  {mixed ? <td>{row.object_type}</td> : null}
                </tr>
              );
            })}
          </tbody>
        </table>
        {rows.length === 0 ? (
          <FilteredEmpty
            message="No row matches."
            filters={[
              ...(query.trim() ? [`the text “${query.trim()}”`] : []),
              ...(minScore > 0 ? [minScoreFilterLabel(minScore)] : []),
              ...(narrowed ? [`the account ${user}`] : []),
            ]}
            onClear={() => {
              setQuery('');
              changeMinScore(0);
              if (narrowed) onClearUser?.();
            }}
          />
        ) : null}
        {list.total > list.rows.length ? (
          <Group gap="sm" p="sm" wrap="wrap">
            <Text size="xs" c="dimmed">
              The {formatCount(list.rows.length)} rows with the highest score of {formatCount(list.total)}. The
              filter and the order cover the loaded rows.
            </Text>
            <Button size="compact-xs" variant="default" loading={loadingMore} onClick={() => void loadMore()}>
              Load {formatCount(Math.min(PAGE_ROWS, list.total - list.rows.length))} more
            </Button>
            {moreError ? <Text size="xs" c="red" role="alert">{moreError}</Text> : null}
          </Group>
        ) : null}
      </Box>
    );
  }

  const filtering = Boolean(query.trim() || minScore > 0 || narrowed);
  return (
    <Box component="section" className="process-view" aria-label={label}>
      <Group className="process-view-toolbar" gap="xs" wrap="wrap" {...tourAnchor('system-tools')}>
        <TextInput
          size="xs"
          className="process-view-filter"
          value={query}
          onChange={(change) => setQuery(change.currentTarget.value)}
          placeholder={`Filter ${label.toLowerCase()}`}
          aria-label={`Filter ${label.toLowerCase()}`}
          leftSection={<IconSearch size={14} />}
          disabled={!list}
        />
        <MinScoreControl
          value={minScore}
          onChange={changeMinScore}
          disabled={!list}
          title="Keep the rows that have this score or a higher one"
        />
        {list ? (
          <Text size="xs" c="dimmed" ml="auto" aria-live="polite">
            {filtering
              ? `${formatCount(rows.length)} of ${formatCount(list.rows.length)}${list.total > list.rows.length ? ' loaded' : ''} match`
              : `${formatCount(list.total)} rows`}
          </Text>
        ) : null}
      </Group>
      <Text size="xs" c="dimmed" px="sm" py={5} className="system-tree-limits">
        Only what the log names is shown: one row for each object THOR logged.
      </Text>
      {openError ? <Text size="xs" c="red" role="alert" px="sm" pb={4}>{openError}</Text> : null}
      {body}
    </Box>
  );
}
