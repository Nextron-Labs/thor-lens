import { Badge, Box, Button, Group, Text, TextInput } from '@mantine/core';
import { IconChevronDown, IconChevronRight, IconSearch } from '@tabler/icons-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, ProcessTreeNode, ProcessTreeResponse } from '../api/types';
import { isAbortError } from '../utils/abort';
import { formatUtcDateTime } from '../utils/eventTime';
import {
  expandedProcesses,
  filterProcessTree,
  listenPortsLabel,
  processLabel,
  processRowTitle,
  type ProcessFlags,
} from '../utils/processTree';
import { getThorScoreColor, getThorScoreLabel, minScoreFilterLabel } from '../utils/thorScore';
import { useTreeColumnWidths, type TreeColumn } from '../hooks/useTreeColumnWidths';
import { MinScoreControl } from './MinScoreControl';
import { FilteredEmpty } from './FilteredEmpty';
import type { SystemUserHandler } from './SystemUserMenu';
import { ResizableTreeTh, TreeFillerTh } from './TreeColumns';
import { tourAnchor } from '../tour/tours';

// The tree of the scan that the process event `anchor` belongs to.
type TreeState =
  | { anchor: string; status: 'ready'; tree: ProcessTreeResponse }
  | { anchor: string; status: 'error'; message: string };

// The columns, which the analyst can widen: the tree, then what THOR
// recorded about each process.
const COLUMNS: TreeColumn[] = [
  { id: 'process', label: 'Process', width: 380, minWidth: 160, className: 'process-view-name' },
  { id: 'pid', label: 'PID', width: 62, className: 'process-view-number' },
  { id: 'user', label: 'User', width: 200, className: 'process-view-user' },
  { id: 'session', label: 'Session', width: 96, className: 'process-view-session' },
  { id: 'started', label: 'Started (UTC)', width: 150, className: 'process-view-started' },
  { id: 'network', label: 'Network', width: 160, className: 'process-view-network' },
  {
    id: 'memory',
    label: 'Memory',
    width: 72,
    className: 'process-view-number process-view-memory',
    title: "What PE-Sieve reported for the process's memory: implanted, replaced, patched or hooked modules",
  },
  { id: 'score', label: 'Score', width: 58, className: 'process-view-score' },
];

// The flags the toolbar offers; the account comes from the system.
type FlagKey = 'network' | 'memory';

const FLAGS: Array<{ flag: FlagKey; label: string; title: string }> = [
  { flag: 'network', label: 'Network', title: 'Processes that listen on a port or hold a connection to a remote address' },
  { flag: 'memory', label: 'Memory findings', title: 'Processes for whose memory PE-Sieve reported something' },
];

function hasFlag(node: ProcessTreeNode, flag: FlagKey): boolean {
  if (flag === 'network') return Boolean(node.listen_ports?.length || node.remote_connections);
  return Boolean(node.memory_findings);
}

// The sockets of a process in one cell: the ports it listens on and the
// number of its connections to a remote address.
function networkCell(node: ProcessTreeNode): string {
  const remote = node.remote_connections
    ? `${node.remote_connections} remote`
    : '';
  return [listenPortsLabel(node.listen_ports), remote].filter(Boolean).join(' · ');
}

// The start time without the zone, which the column's heading names.
function startedCell(created: string): string {
  return formatUtcDateTime(created).replace(/ UTC$/, '');
}

function ProcessTableRow({
  node,
  selected,
  collapsible,
  collapsed,
  opening,
  onOpen,
  onToggle,
  onUser,
  selectedRef,
}: {
  node: ProcessTreeNode;
  selected: boolean;
  // A filter shows its matches whatever is collapsed, so it offers no toggle.
  collapsible: boolean;
  collapsed: boolean;
  opening: boolean;
  onOpen: (node: ProcessTreeNode) => void;
  onToggle: (node: ProcessTreeNode) => void;
  onUser?: SystemUserHandler;
  selectedRef: (row: HTMLTableRowElement | null) => void;
}) {
  const label = processLabel(node);
  const linked = Boolean(node.event_id);
  const className = [
    'process-view-row',
    selected ? 'process-view-row--selected' : '',
    linked ? 'process-view-row--linked' : 'process-view-row--unlogged',
  ].filter(Boolean).join(' ');
  const network = networkCell(node);

  return (
    <tr
      ref={selected ? selectedRef : undefined}
      className={className}
      title={processRowTitle(node)}
      onClick={linked && !opening ? () => onOpen(node) : undefined}
    >
      <td className="process-view-name" style={{ paddingLeft: 6 + node.depth * 14 }}>
        {collapsible && node.child_count > 0 ? (
          <button
            type="button"
            className="process-view-toggle"
            aria-expanded={!collapsed}
            aria-label={`${collapsed ? 'Expand' : 'Collapse'} ${label}`}
            onClick={(click) => {
              click.stopPropagation();
              onToggle(node);
            }}
          >
            {collapsed ? <IconChevronRight size={12} /> : <IconChevronDown size={12} />}
          </button>
        ) : (
          <span className="process-view-toggle" aria-hidden="true" />
        )}
        {linked ? (
          <button
            type="button"
            className="process-view-open"
            data-process-id={node.id}
            aria-current={selected ? 'true' : undefined}
            aria-busy={opening || undefined}
            disabled={opening}
            onClick={(click) => {
              click.stopPropagation();
              onOpen(node);
            }}
          >
            {label}
          </button>
        ) : (
          <span className="process-view-open">{label}</span>
        )}
        {node.source !== 'object' ? <span className="process-tree-tag">not logged</span> : null}
      </td>
      <td className="process-view-number">{node.pid ?? ''}</td>
      <td className="process-view-user">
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
      <td className="process-view-session">{node.session ?? ''}</td>
      <td className="process-view-started">{node.created ? startedCell(node.created) : ''}</td>
      <td className="process-view-network" title={network || undefined}>{network}</td>
      <td className="process-view-number process-view-memory">{node.memory_findings || ''}</td>
      <td className="process-view-score">
        {node.score > 0 ? (
          <Badge
            size="xs"
            variant="filled"
            className="process-tree-score"
            title={getThorScoreLabel(node.score)}
            style={{ backgroundColor: getThorScoreColor(node.score, 'css'), color: '#000' }}
          >
            {Math.round(node.score)}
          </Badge>
        ) : null}
      </td>
    </tr>
  );
}

// The processes of one system's scan as a tree: what ran when THOR scanned,
// who started what, which process listens or connects, and what PE-Sieve and
// the signatures found. A row opens the process in the evidence details.
export function ProcessesView({
  systemKey,
  scanEventId,
  focusEventId,
  user = null,
  onUser,
  onClearUser,
  initialMinScore = 0,
  onMinScoreChange,
  onSelectProcess,
  onTreeScan,
}: {
  // The minimum score the view starts with, and a change of it by the
  // analyst.
  initialMinScore?: number;
  onMinScoreChange?: (minScore: number) => void;
  // The key of the chosen system's scan, and the process event that opens
  // its tree; null for a scan without process objects.
  systemKey: string | null;
  scanEventId: string | null;
  // The process event the view is about: its scan is shown, whatever system
  // is chosen, and its row is marked.
  focusEventId: string | null;
  // The account the system is narrowed to: only its processes are kept,
  // with the processes that started them.
  user?: string | null;
  // An account was chosen in the User column.
  onUser?: SystemUserHandler;
  // Shows every account again.
  onClearUser?: () => void;
  // A process was chosen: its event, to show in the evidence details.
  onSelectProcess: (event: EventDetail) => void | Promise<void>;
  // The shown tree is that of another scan than the chosen system's.
  onTreeScan: (scanKey: string) => void;
}) {
  const [treeState, setTreeState] = useState<TreeState | null>(null);
  // The process event the analyst asked for by a focus, and the one that
  // turned out to open no tree.
  const [chosenAnchor, setChosenAnchor] = useState<string | null>(focusEventId);
  const [rejectedAnchor, setRejectedAnchor] = useState<string | null>(null);
  const [seenFocus, setSeenFocus] = useState(focusEventId);
  const [seenSystem, setSeenSystem] = useState(systemKey);
  const [query, setQuery] = useState('');
  const [flags, setFlags] = useState<ProcessFlags>({});
  const [minScore, setMinScore] = useState(initialMinScore);
  const changeMinScore = (value: number) => {
    setMinScore(value);
    onMinScoreChange?.(value);
  };
  const [collapsed, setCollapsed] = useState<ReadonlySet<number>>(new Set());
  const [openingId, setOpeningId] = useState<number | null>(null);
  const [openError, setOpenError] = useState<string | null>(null);
  const tableRef = useRef<HTMLTableElement>(null);
  const columns = useTreeColumnWidths('processes', COLUMNS);

  const tree = treeState?.status === 'ready' ? treeState.tree : null;

  // A new focus outside the shown tree shows its scan.
  if (focusEventId !== seenFocus) {
    setSeenFocus(focusEventId);
    if (focusEventId && !tree?.nodes.some((node) => node.event_id === focusEventId)) {
      setChosenAnchor(focusEventId);
    }
  }
  // Another system was chosen: its own tree replaces the one a focus opened.
  if (systemKey !== seenSystem) {
    setSeenSystem(systemKey);
    if (tree?.scan_key !== systemKey) setChosenAnchor(null);
  }

  // An event that is no process, such as one an address names, opens no
  // tree: the chosen system's takes its place.
  const anchor = chosenAnchor && chosenAnchor !== rejectedAnchor ? chosenAnchor : scanEventId;

  useEffect(() => {
    if (!anchor) return;
    const controller = new AbortController();
    api.getProcessTree(anchor, controller.signal)
      .then((loaded) => {
        setTreeState({ anchor, status: 'ready', tree: loaded });
        setCollapsed(new Set());
      })
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        setTreeState({
          anchor,
          status: 'error',
          message: error instanceof Error ? error.message : 'The process tree could not be loaded',
        });
        setRejectedAnchor(anchor);
      });
    return () => controller.abort();
  }, [anchor]);

  // A focus can open the tree of another scan than the chosen system's.
  const shownScanKey = treeState?.status === 'ready' && treeState.anchor === anchor ? treeState.tree.scan_key : null;
  useEffect(() => {
    if (shownScanKey && shownScanKey !== systemKey) onTreeScan(shownScanKey);
  }, [onTreeScan, shownScanKey, systemKey]);

  const filtered = useMemo(
    () => filterProcessTree(tree?.nodes ?? [], query, { ...flags, minScore, owner: user }),
    [tree, query, flags, minScore, user],
  );
  const filtering = Boolean(query.trim() || flags.network || minScore > 0 || flags.memory || user);
  // A filter shows its matches whatever is collapsed.
  const rows = useMemo(
    () => (filtering ? filtered.nodes : expandedProcesses(filtered.nodes, collapsed)),
    [collapsed, filtered, filtering],
  );
  const flagCounts = useMemo(() => {
    const counts: Record<FlagKey, number> = { network: 0, memory: 0 };
    for (const node of tree?.nodes ?? []) {
      for (const { flag } of FLAGS) {
        if (hasFlag(node, flag)) counts[flag] += 1;
      }
    }
    return counts;
  }, [tree]);

  const openProcess = useCallback(async (node: ProcessTreeNode) => {
    if (!node.event_id) return;
    setOpeningId(node.id);
    setOpenError(null);
    try {
      await onSelectProcess(await api.getEventDetail(node.event_id));
    } catch (error) {
      setOpenError(error instanceof Error ? error.message : 'The process could not be opened');
    } finally {
      setOpeningId(null);
    }
  }, [onSelectProcess]);

  const toggle = useCallback((node: ProcessTreeNode) => {
    setCollapsed((previous) => {
      const next = new Set(previous);
      if (!next.delete(node.id)) next.add(node.id);
      return next;
    });
  }, []);

  // Brings the marked process into view when the tree or the focus changes.
  const scrolledFor = useRef<string | null>(null);
  const selectedRef = useCallback((row: HTMLTableRowElement | null) => {
    const key = `${treeState?.anchor ?? ''}:${focusEventId ?? ''}`;
    if (!row || scrolledFor.current === key) return;
    scrolledFor.current = key;
    row.scrollIntoView?.({ block: 'nearest' });
  }, [focusEventId, treeState?.anchor]);

  // Up and Down move between the processes; Left and Right collapse and
  // expand the one with the focus.
  const handleKeyDown = (press: React.KeyboardEvent<HTMLTableElement>) => {
    const button = press.target instanceof HTMLElement
      ? press.target.closest<HTMLButtonElement>('button[data-process-id]')
      : null;
    if (!button || press.altKey || press.ctrlKey || press.metaKey) return;
    if (press.key === 'ArrowDown' || press.key === 'ArrowUp') {
      const buttons = Array.from(
        tableRef.current?.querySelectorAll<HTMLButtonElement>('button[data-process-id]') ?? [],
      );
      const next = buttons[buttons.indexOf(button) + (press.key === 'ArrowDown' ? 1 : -1)];
      if (next) {
        press.preventDefault();
        next.focus();
      }
      return;
    }
    if (press.key !== 'ArrowLeft' && press.key !== 'ArrowRight') return;
    const node = tree?.nodes.find((candidate) => String(candidate.id) === button.dataset.processId);
    if (!node || node.child_count === 0 || filtering) return;
    if (collapsed.has(node.id) === (press.key === 'ArrowRight')) {
      press.preventDefault();
      toggle(node);
    }
  };

  const loadingTree = Boolean(anchor) && treeState?.anchor !== anchor;
  const shownTree = anchor ? tree : null;

  let body: React.ReactNode;
  if (!anchor) {
    body = (
      <Box p="md" maw={560}>
        <Text size="sm" fw={600}>The log of this system has no process objects.</Text>
        <Text size="sm" c="dimmed" mt={4}>
          THOR logs the processes that ran during a scan when its process check is on.
        </Text>
      </Box>
    );
  } else if (treeState?.status === 'error' && !loadingTree) {
    body = <Text size="sm" c="red" role="alert" p="md">{treeState.message}</Text>;
  } else if (!shownTree) {
    body = <Text size="sm" c="dimmed" p="md" aria-busy="true">Loading the processes…</Text>;
  } else {
    body = (
      <Box className="process-view-scroll" aria-busy={loadingTree || undefined} {...tourAnchor('system-rows')}>
        <table
          ref={tableRef}
          className="process-view-table"
          // A window narrower than the columns scrolls sideways.
          style={{ minWidth: columns.total }}
          onKeyDown={handleKeyDown}
        >
          <thead>
            <tr>
              {COLUMNS.map((column) => (
                <ResizableTreeTh key={column.id} column={column} columns={columns} />
              ))}
              <TreeFillerTh />
            </tr>
          </thead>
          <tbody>
            {rows.map((node) => (
              <ProcessTableRow
                key={node.id}
                node={node}
                selected={Boolean(focusEventId) && node.event_id === focusEventId}
                collapsible={!filtering}
                collapsed={collapsed.has(node.id)}
                opening={openingId === node.id}
                onOpen={(opened) => void openProcess(opened)}
                onToggle={toggle}
                onUser={onUser}
                selectedRef={selectedRef}
              />
            ))}
          </tbody>
        </table>
        {rows.length === 0 ? (
          <FilteredEmpty
            message="No process matches."
            filters={[
              ...(query.trim() ? [`the text “${query.trim()}”`] : []),
              ...FLAGS.filter(({ flag }) => flags[flag]).map(({ label }) => label),
              ...(minScore > 0 ? [minScoreFilterLabel(minScore)] : []),
              ...(user ? [`the account ${user}`] : []),
            ]}
            onClear={() => {
              setQuery('');
              setFlags({});
              changeMinScore(0);
              onClearUser?.();
            }}
          />
        ) : null}
      </Box>
    );
  }

  return (
    <Box component="section" className="process-view" aria-label="Processes">
      <Group className="process-view-toolbar" gap="xs" wrap="wrap" {...tourAnchor('system-tools')}>
        <TextInput
          size="xs"
          className="process-view-filter"
          value={query}
          onChange={(change) => setQuery(change.currentTarget.value)}
          placeholder="Filter by name, path, command line, user, PID or port"
          aria-label="Filter processes"
          leftSection={<IconSearch size={14} />}
          disabled={!tree}
        />
        <Group gap={4} wrap="nowrap">
          {FLAGS.map(({ flag, label, title }) => (
            <Button
              key={flag}
              size="xs"
              variant={flags[flag] ? 'light' : 'subtle'}
              color={flags[flag] ? 'forensicBlue' : 'gray'}
              title={title}
              aria-pressed={Boolean(flags[flag])}
              disabled={!tree || (flagCounts[flag] === 0 && !flags[flag])}
              onClick={() => setFlags((previous) => ({ ...previous, [flag]: !previous[flag] }))}
            >
              {label}
              <Text span size="xs" c="dimmed" ml={5}>{flagCounts[flag]}</Text>
            </Button>
          ))}
          <MinScoreControl
            value={minScore}
            onChange={changeMinScore}
            disabled={!tree}
            title="Keep the processes that have this score or a higher one, with their parents"
          />
        </Group>
        {tree ? (
          <Text
            size="xs"
            c="dimmed"
            ml="auto"
            aria-live="polite"
            title="Not logged: a parent THOR names without an object of its own"
          >
            {filtering
              ? `${filtered.matches} of ${tree.nodes.length} match`
              : `${tree.process_count} ${tree.process_count === 1 ? 'process' : 'processes'}`}
            {!filtering && tree.nodes.length > tree.process_count
              ? ` · ${tree.nodes.length - tree.process_count} more not logged`
              : ''}
          </Text>
        ) : null}
      </Group>
      {tree?.truncated ? (
        <Text size="xs" c="dimmed" px="sm" pb={4}>
          This scan has more process rows than one tree reads, so processes may be missing.
        </Text>
      ) : null}
      {openError ? <Text size="xs" c="red" role="alert" px="sm" pb={4}>{openError}</Text> : null}
      {body}
    </Box>
  );
}
