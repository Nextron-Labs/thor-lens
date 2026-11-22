import { ActionIcon, Badge, Box, Button, Group, Text, TextInput, VisuallyHidden } from '@mantine/core';
import { useDebouncedValue } from '@mantine/hooks';
import { IconBinaryTree, IconChevronDown, IconChevronRight, IconSearch } from '@tabler/icons-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, SystemTreeKind, SystemTreeNode } from '../api/types';
import { isAbortError } from '../utils/abort';
import { formatCount } from '../utils/format';
import {
  SYSTEM_TREE_ROOT,
  systemTreeAncestors,
  systemTreeRows,
  type SystemTreeLevelState,
} from '../utils/systemTree';
import { getThorScoreColor, getThorScoreLabel, minScoreFilterLabel } from '../utils/thorScore';
import { useTreeColumnWidths, type TreeColumn } from '../hooks/useTreeColumnWidths';
import { MinScoreControl } from './MinScoreControl';
import { FilteredEmpty } from './FilteredEmpty';
import type { SystemUserHandler } from './SystemUserMenu';
import { ResizableTreeTh, TreeFillerTh } from './TreeColumns';
import { tourAnchor } from '../tour/tours';

// An entry the tree is asked to show: it expands down to it and marks it.
// Each request has a new token.
export interface SystemTreeReveal {
  kind: SystemTreeKind;
  path: string;
  displayPath?: string;
  token: number;
}

const TEXT: Record<SystemTreeKind, {
  label: string;
  placeholder: string;
  limits: string;
  standardLog: string;
  empty: string;
}> = {
  files: {
    label: 'File system',
    placeholder: 'Search the paths of this system',
    limits: 'Only the files and folders in the log are shown. The system can hold others that THOR did not log.',
    standardLog: ' A standard log names the files with findings, not every file THOR examined.',
    empty: 'The log of this system names no file paths.',
  },
  registry: {
    label: 'Registry',
    placeholder: 'Search the keys and values of this system',
    limits: 'Only the keys and values in the log are shown. THOR logs those its modules examine, not the whole registry, and writes each key as its module reads it, so the roots are not the hives.',
    standardLog: ' A standard log names the ones with findings.',
    empty: 'The log of this system names no registry keys.',
  },
};

// The columns, which the analyst can widen. The tree and the search results
// each have a first column of their own.
const TYPES_COLUMN: TreeColumn = { id: 'types', label: 'Logged as', width: 240, className: 'system-tree-types' };
const BELOW_COLUMN: TreeColumn = {
  id: 'below',
  label: 'Below',
  width: 88,
  className: 'process-view-number system-tree-below',
  title: 'The paths below the entry that the log names',
};
const SCORE_COLUMN: TreeColumn = { id: 'score', label: 'Score', width: 58, className: 'process-view-score' };
const OWNER_COLUMN: TreeColumn = { id: 'owner', label: 'Owner', width: 190, className: 'system-tree-owner' };
// The file tree names owners; the registry has none.
const NAME_COLUMNS: Record<SystemTreeKind, TreeColumn> = {
  files: { id: 'name', label: 'Name', width: 420, minWidth: 160, className: 'process-view-name' },
  registry: { id: 'name', label: 'Key or value', width: 420, minWidth: 160, className: 'process-view-name' },
};
const PATH_COLUMN: TreeColumn = { id: 'path', label: 'Path', width: 620, minWidth: 200, className: 'process-view-name' };
const COLUMNS: Record<SystemTreeKind, TreeColumn[]> = {
  files: [NAME_COLUMNS.files, TYPES_COLUMN, OWNER_COLUMN, BELOW_COLUMN, SCORE_COLUMN],
  registry: [NAME_COLUMNS.registry, TYPES_COLUMN, BELOW_COLUMN, SCORE_COLUMN],
};
const FOUND_COLUMNS: Record<SystemTreeKind, TreeColumn[]> = {
  files: [PATH_COLUMN, TYPES_COLUMN, OWNER_COLUMN, SCORE_COLUMN],
  registry: [PATH_COLUMN, TYPES_COLUMN, SCORE_COLUMN],
};

// The pages of a level and of a search (internal/storage/system_tree.go).
const LEVEL_PAGE = 2000;
const SEARCH_PAGE = 500;
const SEARCH_MORE = '\u0000search';

const REFERENCED_TITLE = 'Other objects name this path, but the log has neither a file nor an MFT entry for it: '
  + 'the file may be gone, or THOR did not examine its folder.';

// The levels of one tree as they were asked for with one setting of Scored
// and Referenced only. A change of a setting starts a new generation, and an answer for an
// earlier one is dropped.
interface Levels {
  generation: number;
  map: ReadonlyMap<string, SystemTreeLevelState>;
}

function ScoreCell({ node }: { node: SystemTreeNode }) {
  if (node.score > 0) {
    return (
      <Badge
        size="xs"
        variant="filled"
        className="process-tree-score"
        title={getThorScoreLabel(node.score)}
        style={{ backgroundColor: getThorScoreColor(node.score, 'css'), color: '#000' }}
      >
        {Math.round(node.score)}
      </Badge>
    );
  }
  if (node.max_score > 0) {
    return (
      <Badge
        size="xs"
        variant="outline"
        className="process-tree-score"
        title={`Highest score below: ${getThorScoreLabel(node.max_score)}`}
        style={{ borderColor: getThorScoreColor(node.max_score, 'css'), color: getThorScoreColor(node.max_score, 'css') }}
      >
        {Math.round(node.max_score)}
      </Badge>
    );
  }
  return null;
}

// The file system or the registry of one system as a tree, from the paths
// its scan logged. A level is read when its entry is expanded; the search
// lists the paths that contain its text, whatever their level.
export function SystemPathTree({
  kind,
  system,
  reveal,
  owner = null,
  onUser,
  onClearUser,
  initialMinScore = 0,
  onMinScoreChange,
  standardLog = false,
  onSelectEvent,
}: {
  // The minimum score the tree starts with, and a change of it by the
  // analyst.
  initialMinScore?: number;
  onMinScoreChange?: (minScore: number) => void;
  kind: SystemTreeKind;
  // The key of the system's scan. The parent keys the tree by it, and by
  // the owner.
  system: string;
  reveal?: SystemTreeReveal | null;
  // Of a file tree: the account whose files and folders are kept.
  owner?: string | null;
  // An account was chosen in the Owner column.
  onUser?: SystemUserHandler;
  // Shows every account again.
  onClearUser?: () => void;
  standardLog?: boolean;
  // An entry was chosen: the event of its object with the highest score.
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const text = TEXT[kind];
  const revealed = reveal?.kind === kind ? reveal : null;
  const [levels, setLevels] = useState<Levels>({ generation: 0, map: new Map() });
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(
    () => new Set(revealed ? systemTreeAncestors(kind, revealed.path) : []),
  );
  const [selectedPath, setSelectedPath] = useState<string | null>(revealed?.path ?? null);
  const [pendingReveal, setPendingReveal] = useState(revealed);
  const [seenToken, setSeenToken] = useState(revealed?.token ?? null);
  const [query, setQuery] = useState('');
  const [debouncedQuery] = useDebouncedValue(query, 250);
  const [minScore, setMinScore] = useState(initialMinScore);
  const [referencedWanted, setReferencedOnly] = useState(false);
  // A standard log names the files with findings, so nearly every other path
  // in it is referenced only: there the mark and the filter say nothing.
  const marksReferenced = kind === 'files' && !standardLog;
  const referencedOnly = referencedWanted && marksReferenced;
  const [found, setFound] = useState<{ key: string; state: SystemTreeLevelState } | null>(null);
  const [openingPath, setOpeningPath] = useState<string | null>(null);
  const [openError, setOpenError] = useState<string | null>(null);
  const tableRef = useRef<HTMLTableElement>(null);
  const inFlight = useRef(new Set<string>());
  // The level, or the search (SEARCH_MORE), whose next page is being read.
  const [loadingMore, setLoadingMore] = useState<string | null>(null);
  const columns = useTreeColumnWidths(kind, COLUMNS[kind]);
  const foundColumns = useTreeColumnWidths(`${kind}:found`, FOUND_COLUMNS[kind]);
  const ownerFilter = kind === 'files' ? owner ?? undefined : undefined;
  // The entry a request could not show, because the tree has none there.
  const [missing, setMissing] = useState<string | null>(null);

  // A new request to show an entry: expand down to it, with every entry
  // shown, and leave the search.
  if (revealed && revealed.token !== seenToken) {
    setSeenToken(revealed.token);
    setPendingReveal(revealed);
    setMissing(null);
    setSelectedPath(revealed.path);
    setExpanded((previous) => new Set([...previous, ...systemTreeAncestors(kind, revealed.path)]));
    setQuery('');
    // The parent, which gave the request, forgets its minimum score itself.
    if (minScore > 0 || referencedOnly) {
      setMinScore(0);
      setReferencedOnly(false);
      setLevels((previous) => ({ generation: previous.generation + 1, map: new Map() }));
    }
  }
  // A folder with more entries than one level holds may leave the entry out:
  // the search finds it then.
  if (pendingReveal) {
    const ancestors = systemTreeAncestors(kind, pendingReveal.path);
    const parent = levels.map.get(ancestors[ancestors.length - 1] ?? SYSTEM_TREE_ROOT);
    if (parent && parent.status !== 'loading') {
      setPendingReveal(null);
      if (parent.status === 'ready' && !parent.nodes.some((node) => node.path === pendingReveal.path)) {
        if (parent.total > parent.nodes.length) {
          setQuery(pendingReveal.displayPath ?? pendingReveal.path);
        } else {
          // The log has no object there: the tree shows how far it reaches.
          setMissing(pendingReveal.displayPath ?? pendingReveal.path);
        }
      }
    }
  }

  // Reads the roots and the level of every expanded entry that is not there.
  useEffect(() => {
    const generation = levels.generation;
    for (const path of [SYSTEM_TREE_ROOT, ...expanded]) {
      const key = `${generation}|${path}`;
      if (levels.map.has(path) || inFlight.current.has(key)) continue;
      inFlight.current.add(key);
      const settle = (state: SystemTreeLevelState) => {
        inFlight.current.delete(key);
        setLevels((previous) => (
          previous.generation === generation
            ? { generation, map: new Map(previous.map).set(path, state) }
            : previous
        ));
      };
      api.getSystemTree({ kind, system, path, minScore, referencedOnly, owner: ownerFilter })
        .then((level) => settle({ status: 'ready', nodes: level.nodes, total: level.total }))
        .catch((error: unknown) => settle({
          status: 'error',
          message: error instanceof Error ? error.message : 'The entries could not be loaded',
        }));
    }
  }, [expanded, kind, levels, minScore, ownerFilter, referencedOnly, system]);

  const search = debouncedQuery.trim();
  const searchKey = `${minScore}|${referencedOnly}|${search}`;
  useEffect(() => {
    if (!search) return;
    const controller = new AbortController();
    api.getSystemTree({ kind, system, search, minScore, referencedOnly, owner: ownerFilter }, controller.signal)
      .then((level) => setFound({ key: searchKey, state: { status: 'ready', nodes: level.nodes, total: level.total } }))
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        setFound({
          key: searchKey,
          state: { status: 'error', message: error instanceof Error ? error.message : 'The search failed' },
        });
      });
    return () => controller.abort();
  }, [kind, minScore, ownerFilter, referencedOnly, search, searchKey, system]);

  const rows = useMemo(() => systemTreeRows(levels.map, expanded), [expanded, levels.map]);

  const toggle = useCallback((path: string) => {
    setExpanded((previous) => {
      const next = new Set(previous);
      if (!next.delete(path)) next.add(path);
      return next;
    });
  }, []);

  const retry = useCallback((path: string) => {
    setLevels((previous) => {
      const map = new Map(previous.map);
      map.delete(path);
      return { generation: previous.generation, map };
    });
  }, []);

  // The next page of a level continues it where its loaded entries end.
  const loadMoreOf = useCallback((path: string, loaded: number) => {
    const generation = levels.generation;
    setLoadingMore(path);
    api.getSystemTree({ kind, system, path, minScore, referencedOnly, owner: ownerFilter, offset: loaded })
      .then((page) => setLevels((previous) => {
        const level = previous.map.get(path);
        if (previous.generation !== generation || level?.status !== 'ready' || level.nodes.length !== loaded) return previous;
        return {
          generation,
          map: new Map(previous.map).set(path, { status: 'ready', nodes: [...level.nodes, ...page.nodes], total: page.total || level.total }),
        };
      }))
      .catch((error: unknown) => setOpenError(error instanceof Error ? error.message : 'The entries could not be loaded'))
      .finally(() => setLoadingMore(null));
  }, [kind, levels.generation, minScore, ownerFilter, referencedOnly, system]);

  const loadMoreFound = useCallback((loaded: number) => {
    const wanted = searchKey;
    setLoadingMore(SEARCH_MORE);
    api.getSystemTree({ kind, system, search, minScore, referencedOnly, owner: ownerFilter, offset: loaded })
      .then((page) => setFound((previous) => (
        previous?.key === wanted && previous.state.status === 'ready' && previous.state.nodes.length === loaded
          ? { key: wanted, state: { status: 'ready', nodes: [...previous.state.nodes, ...page.nodes], total: page.total || previous.state.total } }
          : previous
      )))
      .catch((error: unknown) => setOpenError(error instanceof Error ? error.message : 'The paths could not be loaded'))
      .finally(() => setLoadingMore(null));
  }, [kind, minScore, ownerFilter, referencedOnly, search, searchKey, system]);

  const open = useCallback(async (node: SystemTreeNode) => {
    if (!node.event_id) return;
    setOpeningPath(node.path);
    setOpenError(null);
    setSelectedPath(node.path);
    try {
      await onSelectEvent(await api.getEventDetail(node.event_id));
    } catch (error) {
      setOpenError(error instanceof Error ? error.message : 'The entry could not be opened');
    } finally {
      setOpeningPath(null);
    }
  }, [onSelectEvent]);

  const showInTree = useCallback((node: SystemTreeNode) => {
    setQuery('');
    setMissing(null);
    setSelectedPath(node.path);
    setPendingReveal({ kind, path: node.path, displayPath: node.display_path, token: -1 });
    setExpanded((previous) => new Set([...previous, ...systemTreeAncestors(kind, node.path)]));
    if ((minScore > 0 && !(node.max_score >= minScore)) || (referencedOnly && !node.referenced)) {
      setMinScore(0);
      onMinScoreChange?.(0);
      setReferencedOnly(false);
      setLevels((previous) => ({ generation: previous.generation + 1, map: new Map() }));
    }
  }, [kind, minScore, onMinScoreChange, referencedOnly]);

  const changeMinScore = (value: number) => {
    if (value === minScore) return;
    setMinScore(value);
    onMinScoreChange?.(value);
    setLevels((previous) => ({ generation: previous.generation + 1, map: new Map() }));
  };
  const toggleReferenced = () => {
    setReferencedOnly((previous) => !previous);
    setLevels((previous) => ({ generation: previous.generation + 1, map: new Map() }));
  };
  const referencedTag = (node: SystemTreeNode) => (marksReferenced && node.referenced ? (
    <span className="process-tree-tag" title={REFERENCED_TITLE}>referenced</span>
  ) : null);

  // Brings the marked entry into view once its row is there.
  const scrolledTo = useRef<string | null>(null);
  const selectedRef = useCallback((row: HTMLTableRowElement | null) => {
    const key = `${seenToken}|${selectedPath}`;
    if (!row || scrolledTo.current === key) return;
    scrolledTo.current = key;
    row.scrollIntoView?.({ block: 'center' });
  }, [seenToken, selectedPath]);

  // Up and Down move between the entries; Left and Right collapse and expand
  // the one with the focus.
  const handleKeyDown = (press: React.KeyboardEvent<HTMLTableElement>) => {
    const button = press.target instanceof HTMLElement
      ? press.target.closest<HTMLButtonElement>('button[data-tree-path]')
      : null;
    if (!button || press.altKey || press.ctrlKey || press.metaKey) return;
    if (press.key === 'ArrowDown' || press.key === 'ArrowUp') {
      const buttons = Array.from(
        tableRef.current?.querySelectorAll<HTMLButtonElement>('button[data-tree-path]') ?? [],
      );
      const next = buttons[buttons.indexOf(button) + (press.key === 'ArrowDown' ? 1 : -1)];
      if (next) {
        press.preventDefault();
        next.focus();
      }
      return;
    }
    if (press.key !== 'ArrowLeft' && press.key !== 'ArrowRight') return;
    const path = button.dataset.treePath ?? '';
    if (button.dataset.treeParent !== 'true') return;
    if (expanded.has(path) === (press.key === 'ArrowLeft')) {
      press.preventDefault();
      toggle(path);
    }
  };

  // The filters besides the search text, as an empty table names them.
  const activeFilters = [
    ...(minScore > 0 ? [minScoreFilterLabel(minScore)] : []),
    ...(referencedOnly ? ['Referenced only'] : []),
    ...(ownerFilter ? [`the owner ${ownerFilter}`] : []),
  ];
  const clearFilters = () => {
    if (minScore > 0 || referencedOnly) {
      setMinScore(0);
      onMinScoreChange?.(0);
      setReferencedOnly(false);
      setLevels((previous) => ({ generation: previous.generation + 1, map: new Map() }));
    }
    if (ownerFilter) onClearUser?.();
  };

  const typesCell = (node: SystemTreeNode) => node.types?.join(', ') ?? '';
  const ownerCell = (node: SystemTreeNode) => (kind === 'files' ? (
    <td className="system-tree-owner" title={node.owner}>
      {node.owner && onUser ? (
        <button
          type="button"
          className="system-link"
          title={`Where else ${node.owner} appears in this system`}
          onClick={(click) => {
            click.stopPropagation();
            onUser(node.owner ?? '', { x: click.clientX, y: click.clientY });
          }}
        >
          {node.owner}
        </button>
      ) : node.owner ?? ''}
    </td>
  ) : null);
  // The rows that stand for missing entries span the columns and the room
  // beside them.
  const span = COLUMNS[kind].length + 1;

  let body: React.ReactNode;
  if (search) {
    const state = found?.key === searchKey ? found.state : null;
    if (!state) {
      body = <Text size="sm" c="dimmed" p="md" aria-busy="true">Searching…</Text>;
    } else if (state.status === 'error') {
      body = <Text size="sm" c="red" role="alert" p="md">{state.message}</Text>;
    } else if (state.status === 'ready' && state.nodes.length === 0) {
      body = (
        <FilteredEmpty
          message={`No path of this system contains “${search}”.`}
          filters={activeFilters}
          onClear={activeFilters.length > 0 ? clearFilters : undefined}
        />
      );
    } else if (state.status === 'ready') {
      body = (
        <Box className="process-view-scroll" {...tourAnchor('system-rows')}>
          <table
          ref={tableRef}
          className="process-view-table system-tree-table"
          // A window narrower than the columns scrolls sideways.
          style={{ minWidth: foundColumns.total + 34 }}
          onKeyDown={handleKeyDown}
        >
            <thead>
              <tr>
                {FOUND_COLUMNS[kind].map((column) => (
                  <ResizableTreeTh key={column.id} column={column} columns={foundColumns} />
                ))}
                <th scope="col" className="system-tree-action"><VisuallyHidden>Show in tree</VisuallyHidden></th>
                <TreeFillerTh />
              </tr>
            </thead>
            <tbody>
              {state.nodes.map((node) => (
                <tr
                  key={node.path}
                  className={`process-view-row process-view-row--linked${node.path === selectedPath ? ' process-view-row--selected' : ''}`}
                  title={node.display_path}
                  onClick={openingPath ? undefined : () => void open(node)}
                >
                  <td className="process-view-name">
                    <button
                      type="button"
                      className="process-view-open system-tree-path"
                      data-tree-path={node.path}
                      aria-current={node.path === selectedPath ? 'true' : undefined}
                      disabled={openingPath === node.path}
                      onClick={(click) => {
                        click.stopPropagation();
                        void open(node);
                      }}
                    >
                      {node.display_path}
                    </button>
                    {referencedTag(node)}
                  </td>
                  <td className="system-tree-types">{typesCell(node)}</td>
                  {ownerCell(node)}
                  <td className="process-view-score"><ScoreCell node={node} /></td>
                  <td className="system-tree-action">
                    <ActionIcon
                      size="xs"
                      variant="subtle"
                      color="gray"
                      aria-label={`Show ${node.display_path} in the tree`}
                      title="Show in the tree"
                      onClick={(click) => {
                        click.stopPropagation();
                        showInTree(node);
                      }}
                    >
                      <IconBinaryTree size={13} />
                    </ActionIcon>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {state.total > state.nodes.length ? (
            <Group gap="sm" p="sm" wrap="wrap">
              <Text size="xs" c="dimmed">
                The {formatCount(state.nodes.length)} paths with the highest score of {formatCount(state.total)} that
                match. A longer search text narrows them.
              </Text>
              <Button
                size="compact-xs"
                variant="default"
                loading={loadingMore === SEARCH_MORE}
                onClick={() => loadMoreFound(state.nodes.length)}
              >
                Load {formatCount(Math.min(SEARCH_PAGE, state.total - state.nodes.length))} more
              </Button>
            </Group>
          ) : null}
        </Box>
      );
    }
  } else if (rows.length === 0) {
    body = activeFilters.length > 0 ? (
      <FilteredEmpty message="No entry of this tree matches." filters={activeFilters} onClear={clearFilters} />
    ) : (
      <Text size="sm" c="dimmed" p="md">{text.empty}</Text>
    );
  } else {
    body = (
      <Box className="process-view-scroll" {...tourAnchor('system-rows')}>
        <table
          ref={tableRef}
          className="process-view-table system-tree-table"
          // A window narrower than the columns scrolls sideways.
          style={{ minWidth: columns.total }}
          onKeyDown={handleKeyDown}
        >
          <thead>
            <tr>
              {COLUMNS[kind].map((column) => (
                <ResizableTreeTh key={column.id} column={column} columns={columns} />
              ))}
              <TreeFillerTh />
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => {
              const indent = { paddingLeft: 6 + row.depth * 14 };
              if (row.kind === 'loading') {
                return (
                  <tr key={`loading:${row.parent}`} className="process-view-row">
                    <td colSpan={span} style={indent} aria-busy="true">Loading…</td>
                  </tr>
                );
              }
              if (row.kind === 'error') {
                return (
                  <tr key={`error:${row.parent}`} className="process-view-row">
                    <td colSpan={span} style={indent} role="alert">
                      <span className="system-tree-error">{row.message}</span>{' '}
                      <button type="button" className="process-tree-more system-tree-inline" onClick={() => retry(row.parent)}>
                        Try again
                      </button>
                    </td>
                  </tr>
                );
              }
              if (row.kind === 'more') {
                return (
                  <tr key={`more:${row.parent}`} className="process-view-row">
                    <td colSpan={span} style={indent}>
                      The first {formatCount(row.shown)} of {formatCount(row.total)} entries.{' '}
                      <button
                        type="button"
                        className="process-tree-more system-tree-inline"
                        disabled={loadingMore === row.parent}
                        aria-busy={loadingMore === row.parent || undefined}
                        onClick={() => loadMoreOf(row.parent, row.shown)}
                      >
                        Load {formatCount(Math.min(LEVEL_PAGE, row.total - row.shown))} more
                      </button>
                      {' '}The search finds an entry directly.
                    </td>
                  </tr>
                );
              }
              const { node } = row;
              const parent = node.descendants > 0;
              const selected = node.path === selectedPath;
              const linked = Boolean(node.event_id);
              const activate = linked ? () => void open(node) : parent ? () => toggle(node.path) : undefined;
              return (
                <tr
                  key={node.path}
                  ref={selected ? selectedRef : undefined}
                  className={[
                    'process-view-row',
                    activate ? 'process-view-row--linked' : '',
                    selected ? 'process-view-row--selected' : '',
                  ].filter(Boolean).join(' ')}
                  title={node.display_path}
                  onClick={openingPath ? undefined : activate}
                >
                  <td className="process-view-name" style={indent}>
                    {parent ? (
                      <button
                        type="button"
                        className="process-view-toggle"
                        aria-expanded={row.expanded}
                        aria-label={`${row.expanded ? 'Collapse' : 'Expand'} ${node.name}`}
                        onClick={(click) => {
                          click.stopPropagation();
                          toggle(node.path);
                        }}
                      >
                        {row.expanded ? <IconChevronDown size={12} /> : <IconChevronRight size={12} />}
                      </button>
                    ) : (
                      <span className="process-view-toggle" aria-hidden="true" />
                    )}
                    <button
                      type="button"
                      className={`process-view-open${linked ? '' : ' system-tree-unlogged'}`}
                      data-tree-path={node.path}
                      data-tree-parent={parent}
                      aria-current={selected ? 'true' : undefined}
                      aria-busy={openingPath === node.path || undefined}
                      disabled={openingPath === node.path || !activate}
                      onClick={(click) => {
                        click.stopPropagation();
                        activate?.();
                      }}
                    >
                      {node.name}
                    </button>
                    {referencedTag(node)}
                  </td>
                  <td className="system-tree-types">{typesCell(node)}</td>
                  {ownerCell(node)}
                  <td className="process-view-number system-tree-below">
                    {parent ? formatCount(node.descendants) : ''}
                  </td>
                  <td className="process-view-score"><ScoreCell node={node} /></td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </Box>
    );
  }

  return (
    <Box component="section" className="process-view" aria-label={text.label}>
      <Group className="process-view-toolbar" gap="xs" wrap="wrap" {...tourAnchor('system-tools')}>
        <TextInput
          size="xs"
          className="process-view-filter"
          value={query}
          onChange={(change) => setQuery(change.currentTarget.value)}
          placeholder={text.placeholder}
          aria-label={text.placeholder}
          leftSection={<IconSearch size={14} />}
        />
        <MinScoreControl
          value={minScore}
          onChange={changeMinScore}
          title="Keep the entries that have this score or a higher one, or hold one that has"
        />
        {marksReferenced ? (
          <Button
            size="xs"
            variant={referencedOnly ? 'light' : 'subtle'}
            color={referencedOnly ? 'forensicBlue' : 'gray'}
            title={`Keep the paths that are referenced only, and the folders that lead to them. ${REFERENCED_TITLE}`}
            aria-pressed={referencedOnly}
            onClick={toggleReferenced}
          >
            Referenced only
          </Button>
        ) : null}
      </Group>
      <Text size="xs" c="dimmed" px="sm" py={5} className="system-tree-limits">
        {text.limits}
        {standardLog ? text.standardLog : ''}
      </Text>
      {openError ? <Text size="xs" c="red" role="alert" px="sm" pb={4}>{openError}</Text> : null}
      {missing ? (
        <Text size="xs" c="yellow" role="status" px="sm" py={4}>
          The log names no object at {missing}{ownerFilter ? ` that ${ownerFilter} owns` : ''}. The tree is open as far as it reaches.
        </Text>
      ) : null}
      {body}
    </Box>
  );
}
