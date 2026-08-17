import { useEffect, useId, useMemo, useState } from 'react';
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

interface EvidenceLoadState {
  detail?: EventDetail;
  error?: string;
}

const eventDetailRequests = new Map<string, Promise<EventDetail>>();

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

function getEventDetailCached(eventId: string): Promise<EventDetail> {
  const cached = eventDetailRequests.get(eventId);
  if (cached) return cached;

  const request = api.getEventDetail(eventId).catch((error: unknown) => {
    eventDetailRequests.delete(eventId);
    throw error;
  });
  eventDetailRequests.set(eventId, request);
  return request;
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

function EvidenceSummary({ detail }: { detail: EventDetail }) {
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

function EvidenceRow({
  reference,
  state,
  selecting,
  onSelect,
}: {
  reference: EvidenceReference;
  state?: EvidenceLoadState;
  selecting: boolean;
  onSelect: () => void;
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
        onClick={onSelect}
        aria-label={`Open ${reference.roles.map((role) => ROLE_LABELS[role]).join(' and ')} event ${state?.detail?.title || reference.eventId}`}
        style={{ flex: 1, minWidth: 0, padding: '8px 10px', textAlign: 'left' }}
      >
        <Group gap="xs" wrap="nowrap" align="flex-start">
          <EvidenceRoles roles={reference.roles} />
          <Box style={{ flex: 1, minWidth: 0 }}>
            {state?.detail ? (
              <EvidenceSummary detail={state.detail} />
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
}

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

    let active = true;
    void Promise.allSettled(
      references.map(async (reference) => ({
        eventId: reference.eventId,
        detail: await getEventDetailCached(reference.eventId),
      })),
    ).then((results) => {
      if (!active) return;
      setLoadStates((current) => {
        const next = { ...current };
        results.forEach((result, index) => {
          const eventId = references[index].eventId;
          next[eventId] = result.status === 'fulfilled'
            ? { detail: result.value.detail }
            : { error: result.reason instanceof Error ? result.reason.message : 'Failed to load event' };
        });
        return next;
      });
    });

    return () => {
      active = false;
    };
  }, [opened, references]);

  if (references.length === 0 && !provenance) return null;

  const selectReference = async (reference: EvidenceReference) => {
    setSelectingEventId(reference.eventId);
    try {
      const detail = loadStates[reference.eventId]?.detail
        || await getEventDetailCached(reference.eventId);
      setLoadStates((current) => ({
        ...current,
        [reference.eventId]: { detail },
      }));
      await onSelectEvent(detail);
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
  };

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
              onSelect={() => void selectReference(reference)}
            />
          ))}
        </Stack>
      </Collapse>
    </Box>
  );
}
