import { Badge, Box, Button, Group, Text, ThemeIcon } from '@mantine/core';
import { IconCpu } from '@tabler/icons-react';
import { useCallback, useEffect, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, ProcessDetail, ProcessRelatedGroup } from '../api/types';
import { isAbortError } from '../utils/abort';
import { formatBytes } from '../utils/format';
import { connectionLabel, memoryFindingLabel } from '../utils/processTree';
import { getThorScoreColor, getThorScoreLabel } from '../utils/thorScore';

type FactsState =
  | { status: 'loading' }
  | { status: 'ready'; detail: ProcessDetail }
  | { status: 'error'; message: string };

// The counts that say PE-Sieve could not look, not that it found something.
const MEMORY_NOTES = new Set(['unreachable_file', 'skipped', 'errors']);

function signatureText(detail: ProcessDetail): string | null {
  if (detail.signed === undefined) return null;
  if (!detail.signed) return 'No embedded signature';
  return detail.signers?.length ? `Signed by ${detail.signers.join(', ')}` : 'Signed';
}

function Fact({ label, children, title }: { label: string; children: React.ReactNode; title?: string }) {
  return (
    <div className="process-facts-row" title={title}>
      <span className="process-facts-label">{label}</span>
      <span className="process-facts-value">{children}</span>
    </div>
  );
}

function SubHeading({ children, count, cut }: { children: string; count?: number; cut?: number }) {
  return (
    <Text size="xs" fw={700} mt={8} mb={3}>
      {children}
      {count !== undefined ? <Text span c="dimmed" fw={400}> · {count}</Text> : null}
      {cut ? <Text span c="dimmed" fw={400}> (first {cut} shown)</Text> : null}
    </Text>
  );
}

function RelatedRow({
  group,
  opening,
  onOpen,
}: {
  group: ProcessRelatedGroup;
  opening: boolean;
  onOpen: (group: ProcessRelatedGroup) => void;
}) {
  const several = group.objects > 1;
  return (
    <div role="listitem">
      <button
        type="button"
        className="process-tree-row"
        disabled={opening}
        aria-busy={opening || undefined}
        aria-label={`Open ${group.object_type}${several ? `, the one with the highest score of ${group.objects}` : ''}`}
        title={several
          ? `Opens the ${group.object_type} with the highest score; Show in Timeline lists all ${group.objects}.`
          : undefined}
        onClick={() => onOpen(group)}
      >
        <span className="process-tree-name">{group.object_type}</span>
        {several ? <span className="process-tree-pid">{group.objects} objects</span> : null}
        {group.max_score > 0 ? (
          <Badge
            size="xs"
            variant="filled"
            className="process-tree-score"
            title={getThorScoreLabel(group.max_score)}
            style={{ backgroundColor: getThorScoreColor(group.max_score, 'css'), color: '#000' }}
          >
            {Math.round(group.max_score)}
          </Badge>
        ) : null}
        <span className="process-tree-owner">
          {group.rows} {group.rows === 1 ? 'timeline row' : 'timeline rows'}
        </span>
      </button>
    </div>
  );
}

// What THOR recorded about a process beyond its place in the tree: its
// sockets, handles and memory findings, and the other objects of the scan
// that name its image.
export function ProcessFactsSection({
  eventId,
  onSelectEvent,
  onShowInTimeline,
  onShowInFileTree,
}: {
  eventId: string;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
  // Shows everything the case holds for a path in the Timeline.
  onShowInTimeline?: (path: string) => void;
  // Shows the process's image in the file tree of its system.
  onShowInFileTree?: () => void;
}) {
  const [state, setState] = useState<FactsState>({ status: 'loading' });
  const [openingId, setOpeningId] = useState<string | null>(null);
  const [openError, setOpenError] = useState<string | null>(null);

  // The pane keys the section by event, so it starts in "loading".
  useEffect(() => {
    const controller = new AbortController();
    api.getProcessDetail(eventId, controller.signal)
      .then((detail) => setState({ status: 'ready', detail }))
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        setState({
          status: 'error',
          message: error instanceof Error ? error.message : 'The process details could not be loaded',
        });
      });
    return () => controller.abort();
  }, [eventId]);

  const openRelated = useCallback(async (group: ProcessRelatedGroup) => {
    setOpeningId(group.event_id);
    setOpenError(null);
    try {
      await onSelectEvent(await api.getEventDetail(group.event_id));
    } catch (error) {
      setOpenError(error instanceof Error ? error.message : 'The event could not be opened');
    } finally {
      setOpeningId(null);
    }
  }, [onSelectEvent]);

  const heading = (
    <Group className="structured-view-heading" gap="xs" wrap="nowrap">
      <ThemeIcon variant="light" color="forensicBlue" size="md">
        <IconCpu size={15} />
      </ThemeIcon>
      <Text size="xs" fw={700} style={{ whiteSpace: 'nowrap', flex: 1 }}>Process details</Text>
      {onShowInFileTree && state.status === 'ready' && state.detail.image?.trim() ? (
        <Button
          size="compact-xs"
          variant="subtle"
          color="gray"
          style={{ flexShrink: 0 }}
          title="Show the image of this process in the file tree of its system"
          onClick={onShowInFileTree}
        >
          Image in file tree
        </Button>
      ) : null}
    </Group>
  );

  if (state.status !== 'ready') {
    return (
      <Box component="section" aria-label="Process details" aria-busy={state.status === 'loading'}>
        {heading}
        {state.status === 'loading' ? (
          <Text size="xs" c="dimmed" mt={6}>Loading the process details…</Text>
        ) : (
          <Text size="xs" c="red" role="alert" mt={6}>{state.message}</Text>
        )}
      </Box>
    );
  }

  const { detail } = state;
  const signature = signatureText(detail);
  const findings = detail.memory_findings.filter((finding) => !MEMORY_NOTES.has(finding.kind));
  const notes = detail.memory_findings.filter((finding) => MEMORY_NOTES.has(finding.kind));
  const image = detail.image?.trim();

  return (
    <Box component="section" aria-label="Process details">
      {heading}
      <Box className="process-facts" mt={6}>
        {detail.session ? <Fact label="Session">{detail.session}</Fact> : null}
        {signature ? (
          <Fact
            label="Signature"
            title={detail.signed ? undefined : 'THOR checks the signature embedded in the file. Windows signs many system files in a catalogue instead, and those have none.'}
          >
            {signature}
          </Fact>
        ) : null}
        {detail.description || detail.company ? (
          <Fact label="Product">{[detail.description, detail.company].filter(Boolean).join(' · ')}</Fact>
        ) : null}
        <Fact label="Threads">{detail.thread_count}</Fact>
        <Fact label="Sockets">
          {detail.connection_count > 0 ? detail.connection_count : 'none logged'}
        </Fact>
        <Fact label="Handles">
          {detail.handle_count > 0 ? detail.handle_count : 'none logged'}
        </Fact>
        <Fact label="Memory">
          {!detail.memory_scanned
            ? 'no PE-Sieve report'
            : findings.length > 0
              ? findings.map(memoryFindingLabel).join(', ')
              : 'PE-Sieve reported nothing'}
          {notes.length > 0 ? <Text span c="dimmed"> ({notes.map(memoryFindingLabel).join(', ')})</Text> : null}
        </Fact>
      </Box>

      {detail.connections.length > 0 ? (
        <>
          <SubHeading
            count={detail.connection_count}
            cut={detail.connection_count > detail.connections.length ? detail.connections.length : undefined}
          >
            Network
          </SubHeading>
          <Box className="process-tree" role="list" aria-label="Sockets">
            {detail.connections.map((connection, index) => (
              <div key={index} role="listitem" className="process-tree-row">
                <span className="process-facts-state">{connection.status || 'socket'}</span>
                <span className="process-tree-name">{connectionLabel(connection)}</span>
                {connection.protocol ? <span className="process-tree-owner">{connection.protocol}</span> : null}
              </div>
            ))}
          </Box>
        </>
      ) : null}

      {detail.handles.length > 0 ? (
        <>
          <SubHeading
            count={detail.handle_count}
            cut={detail.handle_count > detail.handles.length ? detail.handles.length : undefined}
          >
            Handles
          </SubHeading>
          <Box className="process-tree process-facts-scroll" role="list" aria-label="Handles">
            {detail.handles.map((handle, index) => (
              <div key={index} role="listitem" className="process-tree-row" title={handle.name}>
                {handle.type ? <span className="process-facts-state">{handle.type}</span> : null}
                <span className="process-tree-name">{handle.name || '(unnamed)'}</span>
              </div>
            ))}
          </Box>
        </>
      ) : null}

      {detail.sections.length > 0 ? (
        <>
          <SubHeading
            count={detail.section_count}
            cut={detail.section_count > detail.sections.length ? detail.sections.length : undefined}
          >
            Memory ranges with matches
          </SubHeading>
          <Box className="process-tree process-facts-scroll" role="list" aria-label="Memory ranges">
            {detail.sections.map((section, index) => (
              <div key={index} role="listitem" className="process-tree-row" title={section.name || 'Memory without a mapped file'}>
                <span className="process-facts-state">{section.permissions}</span>
                <span className="process-tree-pid">0x{section.address.toString(16)}</span>
                <span className="process-tree-pid">{formatBytes(section.size)}</span>
                <span className="process-tree-owner">{section.name || 'no mapped file'}</span>
              </div>
            ))}
          </Box>
        </>
      ) : null}

      {detail.related.length > 0 ? (
        <>
          <Group gap="xs" wrap="nowrap" justify="space-between" mt={8} mb={3}>
            <Text size="xs" fw={700} title={image}>Its image elsewhere in this scan</Text>
            {onShowInTimeline && image ? (
              <Button
                size="compact-xs"
                variant="subtle"
                color="gray"
                style={{ flexShrink: 0 }}
                onClick={() => onShowInTimeline(image)}
              >
                Show in Timeline
              </Button>
            ) : null}
          </Group>
          <Box className="process-tree" role="list" aria-label="Objects that name the image">
            {detail.related.map((group) => (
              <RelatedRow
                key={group.object_type}
                group={group}
                opening={openingId === group.event_id}
                onOpen={(opened) => void openRelated(opened)}
              />
            ))}
          </Box>
        </>
      ) : null}
      {openError ? <Text size="xs" c="red" role="alert" mt={4}>{openError}</Text> : null}
    </Box>
  );
}
