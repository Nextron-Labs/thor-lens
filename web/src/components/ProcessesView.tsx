import { Badge, Box, Button, Group, Select, Text, TextInput } from '@mantine/core';
import { IconChevronDown, IconChevronRight, IconSearch } from '@tabler/icons-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, ProcessScan, ProcessTreeNode, ProcessTreeResponse } from '../api/types';
import { isAbortError } from '../utils/abort';
import { formatUtcDateTime } from '../utils/eventTime';
import {
  expandedProcesses,
  filterProcessTree,
  listenPortsLabel,
  processLabel,
  processRowTitle,
  processScanLabel,
  type ProcessFlags,
} from '../utils/processTree';
import { getThorScoreColor, getThorScoreLabel } from '../utils/thorScore';

type ScansState =
  | { status: 'loading' }
  | { status: 'ready'; scans: ProcessScan[]; truncated: boolean }
  | { status: 'error'; message: string };

// The tree of the scan that the process event `anchor` belongs to.
type TreeState =
  | { anchor: string; status: 'ready'; tree: ProcessTreeResponse }
  | { anchor: string; status: 'error'; message: string };

const FLAGS: Array<{ flag: keyof ProcessFlags; label: string; title: string }> = [
  { flag: 'network', label: 'Network', title: 'Processes that listen on a port or hold a connection to a remote address' },
  { flag: 'scored', label: 'Scored', title: 'Processes THOR gave a score' },
  { flag: 'memory', label: 'Memory findings', title: 'Processes for whose memory PE-Sieve reported something' },
];

function hasFlag(node: ProcessTreeNode, flag: keyof ProcessFlags): boolean {
  if (flag === 'network') return Boolean(node.listen_ports?.length || node.remote_connections);
  if (flag === 'scored') return node.score > 0;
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
      <td className="process-view-user">{node.owner ?? ''}</td>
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

// The processes of one scan as a tree: what ran when THOR scanned, who
// started what, which process listens or connects, and what PE-Sieve and the
// signatures found. A row opens the process in the evidence details.
export function ProcessesView({
  focusEventId,
  visit = 0,
  onSelectProcess,
}: {
  // Counts how often the view was opened. It stays mounted while another
  // view is shown, and each visit lists the scans again: a receiver adds
  // scans to an open case.
  visit?: number;
  // The process event the view is about: its scan is shown and its row is
  // marked. Without one the view shows the scan with the highest score.
  focusEventId: string | null;
  // A process was chosen: its event, to show in the evidence details.
  onSelectProcess: (event: EventDetail) => void | Promise<void>;
}) {
  const [scansState, setScansState] = useState<ScansState>({ status: 'loading' });
  const [treeState, setTreeState] = useState<TreeState | null>(null);
  // The process event whose scan the analyst asked for, by a focus or by the
  // scan list, and the one that turned out to open no tree.
  const [chosenAnchor, setChosenAnchor] = useState<string | null>(focusEventId);
  const [rejectedAnchor, setRejectedAnchor] = useState<string | null>(null);
  const [seenFocus, setSeenFocus] = useState(focusEventId);
  const [query, setQuery] = useState('');
  const [flags, setFlags] = useState<ProcessFlags>({});
  const [collapsed, setCollapsed] = useState<ReadonlySet<number>>(new Set());
  const [openingId, setOpeningId] = useState<number | null>(null);
  const [openError, setOpenError] = useState<string | null>(null);
  const tableRef = useRef<HTMLTableElement>(null);

  const tree = treeState?.status === 'ready' ? treeState.tree : null;

  // A new focus outside the shown tree shows its scan. A scan the analyst
  // picked stays while the focus stays.
  if (focusEventId !== seenFocus) {
    setSeenFocus(focusEventId);
    if (focusEventId && !tree?.nodes.some((node) => node.event_id === focusEventId)) {
      setChosenAnchor(focusEventId);
    }
  }

  useEffect(() => {
    const controller = new AbortController();
    api.getProcessScans(controller.signal)
      .then((listed) => setScansState({ status: 'ready', scans: listed.scans, truncated: listed.truncated }))
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        // A list that was read stays when a later visit cannot renew it.
        setScansState((previous) => (previous.status === 'ready' ? previous : {
          status: 'error',
          message: error instanceof Error ? error.message : 'The scans could not be listed',
        }));
      });
    return () => controller.abort();
  }, [visit]);

  const scans = scansState.status === 'ready' ? scansState.scans : null;
  const firstScanEvent = scans?.[0]?.event_id ?? null;
  // An event that is no process, such as one an address names, opens no
  // tree: the first scan takes its place.
  const anchor = chosenAnchor && chosenAnchor !== rejectedAnchor ? chosenAnchor : firstScanEvent;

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

  const filtered = useMemo(
    () => filterProcessTree(tree?.nodes ?? [], query, flags),
    [tree, query, flags],
  );
  const filtering = Boolean(query.trim() || flags.network || flags.scored || flags.memory);
  // A filter shows its matches whatever is collapsed.
  const rows = useMemo(
    () => (filtering ? filtered.nodes : expandedProcesses(filtered.nodes, collapsed)),
    [collapsed, filtered, filtering],
  );
  const flagCounts = useMemo(() => {
    const counts: Record<keyof ProcessFlags, number> = { network: 0, scored: 0, memory: 0 };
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

  const scanOptions = useMemo(
    () => (scans ?? []).map((scan) => ({
      value: scan.key,
      label: `${processScanLabel(scan, scans ?? [])} · ${scan.process_count} ${scan.process_count === 1 ? 'process' : 'processes'}`,
    })),
    [scans],
  );
  const shownScan = scans?.find((scan) => scan.key === tree?.scan_key);
  const loadingTree = Boolean(anchor) && treeState?.anchor !== anchor;

  let body: React.ReactNode;
  if (scansState.status === 'error' && !tree) {
    body = <Text size="sm" c="red" role="alert" p="md">{scansState.message}</Text>;
  } else if (treeState?.status === 'error' && !loadingTree && treeState.anchor === anchor) {
    body = <Text size="sm" c="red" role="alert" p="md">{treeState.message}</Text>;
  } else if (!tree) {
    body = scansState.status === 'ready' && !anchor ? (
      <Box p="md" maw={560}>
        <Text size="sm" fw={600}>This case has no process objects.</Text>
        <Text size="sm" c="dimmed" mt={4}>
          THOR logs the processes that ran during a scan when its process check is on. Import or
          receive such a log to see its processes here.
        </Text>
      </Box>
    ) : (
      <Text size="sm" c="dimmed" p="md" aria-busy="true">Loading the processes…</Text>
    );
  } else {
    body = (
      <Box className="process-view-scroll" aria-busy={loadingTree || undefined}>
        <table ref={tableRef} className="process-view-table" onKeyDown={handleKeyDown}>
          <thead>
            <tr>
              <th scope="col" className="process-view-name">Process</th>
              <th scope="col" className="process-view-number">PID</th>
              <th scope="col" className="process-view-user">User</th>
              <th scope="col" className="process-view-session">Session</th>
              <th scope="col" className="process-view-started">Started (UTC)</th>
              <th scope="col" className="process-view-network">Network</th>
              <th
                scope="col"
                className="process-view-number process-view-memory"
                title="What PE-Sieve reported for the process's memory: implanted, replaced, patched or hooked modules"
              >
                Memory
              </th>
              <th scope="col" className="process-view-score">Score</th>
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
                selectedRef={selectedRef}
              />
            ))}
          </tbody>
        </table>
        {rows.length === 0 ? (
          <Text size="xs" c="dimmed" p="sm">No process matches.</Text>
        ) : null}
      </Box>
    );
  }

  return (
    <Box component="section" className="process-view" aria-label="Processes">
      <Group className="process-view-toolbar" gap="xs" wrap="wrap">
        {scanOptions.length > 1 ? (
          <Select
            size="xs"
            w={280}
            aria-label="Scan"
            data={scanOptions}
            value={tree?.scan_key ?? null}
            onChange={(key) => {
              const scan = scans?.find((candidate) => candidate.key === key);
              if (scan) setChosenAnchor(scan.event_id);
            }}
            searchable
            allowDeselect={false}
            placeholder="Choose a scan"
            nothingFoundMessage="No scan matches"
            comboboxProps={{ withinPortal: true }}
          />
        ) : shownScan ? (
          <Text size="xs" fw={600} className="process-view-scan" title={shownScan.source_file || shownScan.scan_id}>
            {processScanLabel(shownScan, scans ?? [])}
          </Text>
        ) : null}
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
      {scansState.status === 'ready' && scansState.truncated ? (
        <Text size="xs" c="dimmed" px="sm" pb={4}>
          The case has more scans with processes than the list holds. Open a process from the
          Timeline to see its scan.
        </Text>
      ) : null}
      {openError ? <Text size="xs" c="red" role="alert" px="sm" pb={4}>{openError}</Text> : null}
      {body}
    </Box>
  );
}
