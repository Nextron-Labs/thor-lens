import { memo, useCallback, useEffect, useId, useMemo, useState } from 'react';
import {
  ActionIcon,
  Badge,
  Box,
  Button,
  Collapse,
  CopyButton,
  Group,
  Loader,
  Stack,
  Text,
  Tooltip,
  UnstyledButton,
} from '@mantine/core';
import {
  IconCheck,
  IconChevronDown,
  IconCopy,
  IconLink,
} from '@tabler/icons-react';
import * as api from '../api/client';
import type { AnnotationProvenance, EventDetail } from '../api/types';
import { getObjectTypeColor } from '../theme';
import { formatEventTime } from '../utils/eventTime';
import {
  getEvidenceReferences,
  getProvenanceRelationshipText,
  type EvidenceReference,
  type EvidenceRole,
} from '../utils/annotationPresentation';
import { getThorScoreBand, type ThorScoreBand } from '../utils/thorScore';

interface EvidenceDisclosureProps {
  provenance?: AnnotationProvenance;
  currentEventId: string;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}

// The fields a row shows, and those a caller needs to open the event. They do
// not change for an event, unlike its comments, assessments and tags. The
// rest of a detail, which can hold a stored record of megabytes, is not kept.
type EvidencePreview = Pick<
  EventDetail,
  | 'event_id'
  | 'object_id'
  | 'ts'
  | 'ts_precision'
  | 'time_kind'
  | 'observed_at'
  | 'object_type'
  | 'score'
  | 'title'
  | 'entity'
  | 'hostname'
>;

interface EvidenceLoadState {
  preview?: EvidencePreview;
  error?: string;
}

// An evidence list has no upper bound: keep the previews of the events shown
// last, and request a few at a time so the rest of the UI is not queued
// behind them.
const MAX_CACHED_PREVIEWS = 200;
const MAX_PREVIEW_REQUESTS = 6;

// Least recently used first: a Map iterates in insertion order.
const cachedPreviews = new Map<string, EvidencePreview>();
const runningPreviewRequests = new Map<string, Promise<EvidencePreview>>();
const previewSlotWaiters: Array<() => void> = [];
let previewSlotsInUse = 0;
// Requests started before a case switch must not fill the next case's cache.
let previewCaseGeneration = 0;

api.onCaseAPIBindingChange(() => {
  cachedPreviews.clear();
  runningPreviewRequests.clear();
  previewCaseGeneration += 1;
});

const SCORE_BAND_COLORS = {
  unscored: 'dark.4',
  info: 'forensicGreen.4',
  notice: 'forensicBlue.4',
  warning: 'forensicYellow.5',
  alert: 'red.6',
} satisfies Record<ThorScoreBand, string>;

const ROLE_LABELS: Record<EvidenceRole, string> = {
  seed: 'Seed',
  parent: 'Parent',
  evidence: 'Evidence',
};

function previewOf(detail: EventDetail): EvidencePreview {
  return {
    event_id: detail.event_id,
    object_id: detail.object_id,
    ts: detail.ts,
    ts_precision: detail.ts_precision,
    time_kind: detail.time_kind,
    observed_at: detail.observed_at,
    object_type: detail.object_type,
    score: detail.score,
    title: detail.title,
    entity: detail.entity,
    hostname: detail.hostname,
  };
}

function cachedPreview(eventId: string): EvidencePreview | undefined {
  const preview = cachedPreviews.get(eventId);
  if (preview) {
    cachedPreviews.delete(eventId);
    cachedPreviews.set(eventId, preview);
  }
  return preview;
}

// Loads a preview now, or joins the request already running for it.
function loadPreview(eventId: string): Promise<EvidencePreview> {
  const cached = cachedPreview(eventId);
  if (cached) return Promise.resolve(cached);
  const running = runningPreviewRequests.get(eventId);
  if (running) return running;

  const generation = previewCaseGeneration;
  const request = api.getEventDetail(eventId)
    .then((detail) => {
      const preview = previewOf(detail);
      if (generation === previewCaseGeneration) {
        cachedPreviews.set(eventId, preview);
        if (cachedPreviews.size > MAX_CACHED_PREVIEWS) {
          cachedPreviews.delete(cachedPreviews.keys().next().value as string);
        }
      }
      return preview;
    })
    .finally(() => {
      if (runningPreviewRequests.get(eventId) === request) runningPreviewRequests.delete(eventId);
    });
  runningPreviewRequests.set(eventId, request);
  return request;
}

function acquirePreviewSlot(signal: AbortSignal): Promise<void> {
  if (previewSlotsInUse < MAX_PREVIEW_REQUESTS) {
    previewSlotsInUse += 1;
    return Promise.resolve();
  }
  return new Promise((resolve, reject) => {
    const grant = () => {
      signal.removeEventListener('abort', cancel);
      resolve();
    };
    const cancel = () => {
      previewSlotWaiters.splice(previewSlotWaiters.indexOf(grant), 1);
      reject(signal.reason);
    };
    previewSlotWaiters.push(grant);
    signal.addEventListener('abort', cancel, { once: true });
  });
}

function releasePreviewSlot() {
  const next = previewSlotWaiters.shift();
  if (next) next();
  else previewSlotsInUse -= 1;
}

// Loads a preview for an open disclosure once one of the request slots is
// free. A disclosure that closes leaves the queue through signal.
async function queuePreview(eventId: string, signal: AbortSignal): Promise<EvidencePreview> {
  const cached = cachedPreview(eventId);
  if (cached) return cached;
  await acquirePreviewSlot(signal);
  try {
    return await loadPreview(eventId);
  } finally {
    releasePreviewSlot();
  }
}

function shortEventId(eventId: string): string {
  if (eventId.length <= 24) return eventId;
  return `${eventId.slice(0, 10)}…${eventId.slice(-8)}`;
}

function scoreColor(score: number): string {
  return SCORE_BAND_COLORS[getThorScoreBand(score)];
}

function EvidenceRoles({ roles }: { roles: EvidenceRole[] }) {
  return (
    <Group gap={4} wrap="nowrap">
      {roles.map((role) => (
        <Badge key={role} size="xs" variant="light" color="forensicBlue">
          {ROLE_LABELS[role]}
        </Badge>
      ))}
    </Group>
  );
}

function EvidenceSummary({ detail }: { detail: EvidencePreview }) {
  return (
    <Stack gap={3} style={{ minWidth: 0 }}>
      <Group gap={6} wrap="wrap">
        <Text size="xs" c="dimmed" ff="monospace">
          {formatEventTime(detail, true)}
        </Text>
        <Badge
          size="xs"
          variant="outline"
          style={{ color: getObjectTypeColor(detail.object_type) }}
        >
          {detail.object_type}
        </Badge>
        {detail.score > 0 ? (
          <Badge size="xs" variant="filled" color={scoreColor(detail.score)}>
            Score {Math.round(detail.score)}
          </Badge>
        ) : null}
      </Group>
      <Text size="sm" fw={650} lineClamp={1}>
        {detail.title || detail.entity || 'Untitled event'}
      </Text>
      <Group gap={8} wrap="wrap">
        {detail.entity ? (
          <Text size="xs" c="gray.3" lineClamp={1} style={{ overflowWrap: 'anywhere' }}>
            {detail.entity}
          </Text>
        ) : null}
        {detail.hostname ? (
          <Text size="xs" c="dimmed">
            Host: {detail.hostname}
          </Text>
        ) : null}
      </Group>
    </Stack>
  );
}

function ProvenanceAudit({
  provenance,
  currentEventId,
}: {
  provenance: AnnotationProvenance;
  currentEventId: string;
}) {
  const relationship = getProvenanceRelationshipText(provenance, currentEventId);

  return (
    <Box
      p="xs"
      style={{
        border: '1px solid var(--mantine-color-dark-5)',
        borderRadius: 'var(--mantine-radius-xs)',
        background: 'rgba(0, 0, 0, 0.1)',
      }}
    >
      <Text size="xs" fw={700} c="gray.3" mb={3}>
        Audit trail
      </Text>
      <Text size="xs" c="dimmed" style={{ overflowWrap: 'anywhere' }}>
        Scenario: {provenance.scenario_id}
      </Text>
      <Text size="xs" c="dimmed" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
        Run: {provenance.run_id}
      </Text>
      {relationship ? (
        <Text size="xs" c="dimmed" mt={3} style={{ overflowWrap: 'anywhere' }}>
          Relationship: {relationship}
        </Text>
      ) : null}
    </Box>
  );
}

// Memoized: previews arrive a few at a time, and each arrival re-renders only
// its own row.
const EvidenceRow = memo(function EvidenceRow({
  reference,
  state,
  selecting,
  onSelect,
}: {
  reference: EvidenceReference;
  state?: EvidenceLoadState;
  selecting: boolean;
  onSelect: (reference: EvidenceReference, shown?: EvidencePreview) => Promise<void>;
}) {
  const copyLabel = `Copy evidence event ID ${reference.eventId}`;

  return (
    <Box
      style={{
        display: 'flex',
        alignItems: 'stretch',
        border: '1px solid var(--mantine-color-dark-5)',
        borderRadius: 'var(--mantine-radius-xs)',
        background: 'rgba(0, 0, 0, 0.14)',
        overflow: 'hidden',
      }}
    >
      <UnstyledButton
        onClick={() => void onSelect(reference, state?.preview)}
        aria-label={`Open ${reference.roles.map((role) => ROLE_LABELS[role]).join(' and ')} event ${state?.preview?.title || reference.eventId}`}
        style={{ flex: 1, minWidth: 0, padding: '8px 10px', textAlign: 'left' }}
      >
        <Group gap="xs" wrap="nowrap" align="flex-start">
          <EvidenceRoles roles={reference.roles} />
          <Box style={{ flex: 1, minWidth: 0 }}>
            {state?.preview ? (
              <EvidenceSummary detail={state.preview} />
            ) : state?.error ? (
              <Stack gap={2}>
                <Text size="xs" c="forensicRed.3">Event details unavailable — select to retry</Text>
                <Text size="xs" c="dimmed" ff="monospace">{shortEventId(reference.eventId)}</Text>
              </Stack>
            ) : (
              <Group gap="xs">
                <Loader size="xs" color="forensicBlue" />
                <Text size="xs" c="dimmed">Loading event summary…</Text>
              </Group>
            )}
          </Box>
          {selecting ? <Loader size="xs" color="forensicBlue" /> : null}
        </Group>
      </UnstyledButton>

      <Box
        px={6}
        py={5}
        style={{
          display: 'flex',
          flexDirection: 'column',
          alignItems: 'flex-end',
          justifyContent: 'space-between',
          borderLeft: '1px solid var(--mantine-color-dark-5)',
        }}
      >
        <CopyButton value={reference.eventId} timeout={1800}>
          {({ copied, copy }) => (
            <Tooltip label={copied ? 'Event ID copied' : copyLabel} withArrow>
              <ActionIcon
                size="sm"
                variant="subtle"
                color={copied ? 'forensicGreen' : 'gray'}
                onClick={(clickEvent) => {
                  clickEvent.stopPropagation();
                  copy();
                }}
                aria-label={copied ? 'Evidence event ID copied' : copyLabel}
              >
                {copied ? <IconCheck size={13} /> : <IconCopy size={13} />}
              </ActionIcon>
            </Tooltip>
          )}
        </CopyButton>
        <Text size="xs" c="dimmed" ff="monospace" title={reference.eventId}>
          {shortEventId(reference.eventId)}
        </Text>
      </Box>
    </Box>
  );
});

export function EvidenceDisclosure({
  provenance,
  currentEventId,
  onSelectEvent,
}: EvidenceDisclosureProps) {
  const disclosureId = useId();
  const references = useMemo(
    () => getEvidenceReferences(provenance, currentEventId),
    [currentEventId, provenance],
  );
  const [opened, setOpened] = useState(false);
  const [loadStates, setLoadStates] = useState<Record<string, EvidenceLoadState>>({});
  const [selectingEventId, setSelectingEventId] = useState<string | null>(null);

  useEffect(() => {
    if (!opened || references.length === 0) return;

    // Each row shows its summary as soon as it arrives.
    const controller = new AbortController();
    for (const { eventId } of references) {
      queuePreview(eventId, controller.signal).then(
        (preview) => {
          if (controller.signal.aborted) return;
          setLoadStates((current) => ({ ...current, [eventId]: { preview } }));
        },
        (error: unknown) => {
          if (controller.signal.aborted) return;
          setLoadStates((current) => ({
            ...current,
            [eventId]: { error: error instanceof Error ? error.message : 'Failed to load event' },
          }));
        },
      );
    }

    return () => {
      controller.abort();
    };
  }, [opened, references]);

  // A selected row loads at once, ahead of the queued previews. The caller
  // gets the preview and loads the full detail itself.
  const selectReference = useCallback(async (
    reference: EvidenceReference,
    shown?: EvidencePreview,
  ) => {
    setSelectingEventId(reference.eventId);
    try {
      const preview = shown || await loadPreview(reference.eventId);
      setLoadStates((current) => ({
        ...current,
        [reference.eventId]: { preview },
      }));
      await onSelectEvent(preview);
    } catch (error) {
      setLoadStates((current) => ({
        ...current,
        [reference.eventId]: {
          error: error instanceof Error ? error.message : 'Failed to load event',
        },
      }));
    } finally {
      setSelectingEventId((current) => current === reference.eventId ? null : current);
    }
  }, [onSelectEvent]);

  if (references.length === 0 && !provenance) return null;

  return (
    <Box
      mt="xs"
      onClick={(clickEvent) => clickEvent.stopPropagation()}
      onKeyDown={(keyboardEvent) => keyboardEvent.stopPropagation()}
      onContextMenu={(contextMenuEvent) => contextMenuEvent.stopPropagation()}
    >
      <Button
        size="compact-xs"
        variant="subtle"
        color="gray"
        leftSection={<IconLink size={13} />}
        rightSection={(
          <IconChevronDown
            size={13}
            style={{
              transform: opened ? 'rotate(180deg)' : undefined,
              transition: 'transform 120ms ease',
            }}
          />
        )}
        aria-expanded={opened}
        aria-controls={disclosureId}
        onClick={() => setOpened((current) => !current)}
      >
        {references.length > 0
          ? `Evidence · ${references.length} related event${references.length === 1 ? '' : 's'}`
          : 'Investigation details'}
      </Button>

      <Collapse in={opened}>
        <Stack id={disclosureId} gap={6} mt={6}>
          {provenance ? (
            <ProvenanceAudit provenance={provenance} currentEventId={currentEventId} />
          ) : null}
          {references.map((reference) => (
            <EvidenceRow
              key={reference.eventId}
              reference={reference}
              state={loadStates[reference.eventId]}
              selecting={selectingEventId === reference.eventId}
              onSelect={selectReference}
            />
          ))}
        </Stack>
      </Collapse>
    </Box>
  );
}
