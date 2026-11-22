import { Badge, Box, Button, Group, Modal, Text, TextInput, ThemeIcon } from '@mantine/core';
import { IconBinaryTree, IconSearch } from '@tabler/icons-react';
import { useCallback, useEffect, useMemo, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, ProcessTreeNode, ProcessTreeResponse } from '../api/types';
import { isAbortError } from '../utils/abort';
import { formatUtcDateTime } from '../utils/eventTime';
import {
  filterProcessTree,
  processLabel,
  processLineage,
  unloggedProcessNote,
} from '../utils/processTree';
import { getThorScoreColor, getThorScoreLabel } from '../utils/thorScore';

// The children the section lists before "Show all".
const SHOWN_CHILDREN = 8;

// CompactDetailDrawer, which holds the pane in a narrow window, is at 400.
const FULL_TREE_Z_INDEX = 450;

type TreeState =
  | { status: 'loading' }
  | { status: 'ready'; tree: ProcessTreeResponse }
  | { status: 'error'; message: string };

// What a row says on hover: the command line or image, why the process has
// no event, and what its parent link rests on.
function processRowTitle(node: ProcessTreeNode): string {
  return [
    node.command || node.image,
    unloggedProcessNote(node),
    node.parent_inferred
      ? 'Placed under its parent by THOR\'s process chain: the log has no PID that links them.'
      : undefined,
  ].filter(Boolean).join('\n\n');
}

function processRowLabel(node: ProcessTreeNode): string {
  return [
    processLabel(node),
    node.pid !== undefined ? `PID ${node.pid}` : undefined,
    node.score > 0 ? `score ${Math.round(node.score)}` : undefined,
    node.source !== 'object' ? 'not logged' : undefined,
  ].filter(Boolean).join(', ');
}

function ProcessRow({
  node,
  depth,
  detailed = false,
  opening,
  onOpen,
  rowRef,
}: {
  node: ProcessTreeNode;
  // The indentation, which the section counts from the oldest ancestor shown.
  depth: number;
  // Adds the start time, as the full tree has room for it.
  detailed?: boolean;
  opening: boolean;
  onOpen: (node: ProcessTreeNode) => void;
  rowRef?: (element: HTMLElement | null) => void;
}) {
  const pivot = node.relation === 'pivot';
  const linked = Boolean(node.event_id) && !pivot;
  const className = [
    'process-tree-row',
    pivot ? 'process-tree-row--pivot' : '',
    node.source !== 'object' ? 'process-tree-row--unlogged' : '',
  ].filter(Boolean).join(' ');
  const content = (
    <>
      {depth > 0 ? (
        <span
          className={`process-tree-connector${node.parent_inferred ? ' process-tree-connector--inferred' : ''}`}
          aria-hidden="true"
        >
          └
        </span>
      ) : null}
      <span className="process-tree-name">{processLabel(node)}</span>
      {node.pid !== undefined && (node.name || node.image) ? (
        <span className="process-tree-pid">PID {node.pid}</span>
      ) : null}
      {node.source !== 'object' ? <span className="process-tree-tag">not logged</span> : null}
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
      {detailed && node.created ? (
        <span className="process-tree-created">{formatUtcDateTime(node.created)}</span>
      ) : null}
      {node.owner ? <span className="process-tree-owner">{node.owner}</span> : null}
    </>
  );
  const style = { paddingLeft: 7 + depth * 14 };

  if (!linked) {
    return (
      <div
        ref={rowRef}
        role="listitem"
        className={className}
        style={style}
        title={processRowTitle(node)}
        aria-current={pivot ? 'true' : undefined}
        aria-label={processRowLabel(node)}
      >
        {content}
      </div>
    );
  }
  return (
    <div role="listitem">
      <button
        ref={rowRef}
        type="button"
        className={className}
        style={style}
        title={processRowTitle(node)}
        aria-label={`Open ${processRowLabel(node)}`}
        aria-busy={opening || undefined}
        disabled={opening}
        onClick={() => onOpen(node)}
      >
        {content}
      </button>
    </div>
  );
}

// The process tree of a process event: what started the process, what it
// started and what ran beside it, from the processes THOR logged in the same
// scan. A row opens that process's event; the full tree lists every process.
export function ProcessTreeSection({
  eventId,
  onSelectEvent,
}: {
  eventId: string;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const [state, setState] = useState<TreeState>({ status: 'loading' });
  const [showAllChildren, setShowAllChildren] = useState(false);
  const [showSiblings, setShowSiblings] = useState(false);
  const [fullOpened, setFullOpened] = useState(false);
  const [query, setQuery] = useState('');
  const [openingId, setOpeningId] = useState<number | null>(null);
  const [openError, setOpenError] = useState<string | null>(null);

  // The pane keys the section by event, so it starts in "loading".
  useEffect(() => {
    const controller = new AbortController();
    api.getProcessTree(eventId, controller.signal)
      .then((tree) => setState({ status: 'ready', tree }))
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        setState({
          status: 'error',
          message: error instanceof Error ? error.message : 'The process tree could not be loaded',
        });
      });
    return () => controller.abort();
  }, [eventId]);

  const tree = state.status === 'ready' ? state.tree : null;
  const lineage = useMemo(
    () => (tree ? processLineage(tree.nodes, tree.pivot_node_id) : null),
    [tree],
  );
  const filtered = useMemo(
    () => filterProcessTree(tree?.nodes ?? [], query),
    [tree, query],
  );

  const openProcess = useCallback(async (node: ProcessTreeNode) => {
    if (!node.event_id) return;
    setOpeningId(node.id);
    setOpenError(null);
    try {
      await onSelectEvent(await api.getEventDetail(node.event_id));
      setFullOpened(false);
    } catch (error) {
      setOpenError(error instanceof Error ? error.message : 'The process could not be opened');
    } finally {
      setOpeningId(null);
    }
  }, [onSelectEvent]);

  // Shows where the pivot is in a tree of a few hundred rows.
  const scrollToPivot = useCallback((element: HTMLElement | null) => {
    element?.scrollIntoView?.({ block: 'center' });
  }, []);

  const heading = (
    <Group className="structured-view-heading" gap="xs" wrap="nowrap">
      <ThemeIcon variant="light" color="forensicBlue" size="md">
        <IconBinaryTree size={15} />
      </ThemeIcon>
      <Group gap="xs" style={{ minWidth: 0, flex: 1 }} wrap="nowrap">
        <Text size="xs" fw={700} style={{ whiteSpace: 'nowrap' }}>Process tree</Text>
        {tree ? (
          <Text size="xs" c="dimmed" truncate>
            {tree.process_count} {tree.process_count === 1 ? 'process' : 'processes'} in this scan
          </Text>
        ) : null}
      </Group>
      {tree && tree.nodes.length > 1 ? (
        <Button
          size="compact-xs"
          variant="subtle"
          color="gray"
          style={{ flexShrink: 0 }}
          onClick={() => setFullOpened(true)}
        >
          Open full tree
        </Button>
      ) : null}
    </Group>
  );

  if (state.status === 'loading') {
    return (
      <Box component="section" aria-label="Process tree" aria-busy="true">
        {heading}
        <Text size="xs" c="dimmed" mt={6}>Loading the process tree…</Text>
      </Box>
    );
  }
  if (state.status === 'error' || !tree || !lineage) {
    return (
      <Box component="section" aria-label="Process tree">
        {heading}
        <Text size="xs" c="red" role="alert" mt={6}>
          {state.status === 'error' ? state.message : 'The process tree does not contain this process.'}
        </Text>
      </Box>
    );
  }

  const { ancestors, pivot, children, siblings } = lineage;
  const pivotDepth = ancestors.length;
  const shownChildren = showAllChildren ? children : children.slice(0, SHOWN_CHILDREN);
  const parent = ancestors[ancestors.length - 1];
  const rowProps = (node: ProcessTreeNode) => ({
    node,
    opening: openingId === node.id,
    onOpen: (opened: ProcessTreeNode) => void openProcess(opened),
  });

  return (
    <Box component="section" aria-label="Process tree">
      {heading}
      <Box className="process-tree" role="list" mt={6}>
        {ancestors.map((node, index) => (
          <ProcessRow key={node.id} depth={index} {...rowProps(node)} />
        ))}
        <ProcessRow depth={pivotDepth} {...rowProps(pivot)} />
        {shownChildren.map((node) => (
          <ProcessRow key={node.id} depth={pivotDepth + 1} {...rowProps(node)} />
        ))}
        {children.length > shownChildren.length ? (
          <button
            type="button"
            className="process-tree-more"
            style={{ paddingLeft: 7 + (pivotDepth + 1) * 14 }}
            onClick={() => setShowAllChildren(true)}
          >
            Show all {children.length} child processes
          </button>
        ) : null}
        {siblings.length > 0 ? (
          <>
            <button
              type="button"
              className="process-tree-more"
              style={{ paddingLeft: 7 + pivotDepth * 14 }}
              aria-expanded={showSiblings}
              onClick={() => setShowSiblings((shown) => !shown)}
            >
              {siblings.length} other {siblings.length === 1 ? 'process' : 'processes'} started
              by {parent ? processLabel(parent) : 'the same parent'}
            </button>
            {showSiblings ? siblings.map((node) => (
              <ProcessRow key={node.id} depth={pivotDepth} {...rowProps(node)} />
            )) : null}
          </>
        ) : null}
      </Box>
      {tree.truncated ? (
        <Text size="xs" c="dimmed" mt={4}>
          This scan has more process rows than one tree reads, so processes may be missing.
        </Text>
      ) : null}
      {openError ? <Text size="xs" c="red" role="alert" mt={4}>{openError}</Text> : null}

      <Modal
        opened={fullOpened}
        onClose={() => setFullOpened(false)}
        size="xl"
        // Above the drawer that holds the pane in a narrow window.
        zIndex={FULL_TREE_Z_INDEX}
        // Escape closes this dialog only: the drawer leaves a key press alone
        // that was already handled.
        onKeyDown={(press) => {
          if (press.key === 'Escape') press.preventDefault();
        }}
        title={(
          <Group gap="xs">
            <IconBinaryTree size={18} />
            <Text fw={600}>Process tree</Text>
            <Text size="sm" c="dimmed">
              {tree.process_count} {tree.process_count === 1 ? 'process' : 'processes'}
            </Text>
          </Group>
        )}
        closeButtonProps={{ 'aria-label': 'Close process tree' }}
      >
        <TextInput
          size="xs"
          value={query}
          onChange={(change) => setQuery(change.currentTarget.value)}
          placeholder="Filter by name, path, command line, user or PID"
          aria-label="Filter processes"
          leftSection={<IconSearch size={14} />}
          data-autofocus
        />
        <Text size="xs" c="dimmed" mt={6} mb={6} aria-live="polite">
          {query.trim()
            ? `${filtered.matches} ${filtered.matches === 1 ? 'process matches' : 'processes match'}, shown with the processes that started them.`
            : 'The processes that ran when THOR scanned. A process marked "not logged" has no event of its own: THOR names it only as a parent.'}
        </Text>
        <Box className="process-tree process-tree--full" role="list">
          {filtered.nodes.map((node) => (
            <ProcessRow
              key={node.id}
              depth={node.depth}
              detailed
              rowRef={node.relation === 'pivot' ? scrollToPivot : undefined}
              {...rowProps(node)}
            />
          ))}
          {filtered.nodes.length === 0 ? (
            <Text size="xs" c="dimmed" px={7} py={6}>No process matches.</Text>
          ) : null}
        </Box>
        {openError ? <Text size="xs" c="red" role="alert" mt={6}>{openError}</Text> : null}
      </Modal>
    </Box>
  );
}
