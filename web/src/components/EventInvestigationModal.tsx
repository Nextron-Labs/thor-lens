import { useEffect, useState } from 'react';
import { Alert, Box, Button, Checkbox, Group, Modal, Stack, Switch, Text } from '@mantine/core';
import { IconAlertCircle, IconClock, IconInfoCircle } from '@tabler/icons-react';
import { getAgentConfig, getEventInvestigation, listScenarios, startAgentRun } from '../api/agents';
import type {
  AgentConfigResponse,
  EventDetail,
  EventInvestigation,
  EventInvestigationDimension,
  EventInvestigationDimensionId,
  ScenarioInfo,
} from '../api/types';
import { limitsText } from '../utils/agentBudget';
import { runDestination } from '../utils/agentDestination';
import { EvidenceDestination } from './EvidenceDestination';

interface EventInvestigationModalProps {
  // The event to investigate; the dialog is closed without one.
  event: EventDetail | null;
  onClose: () => void;
  // The run has started: the Agents view shows it.
  onStarted: (runId: string) => void;
}

// What an event lacks when it has nothing for a dimension.
const missingText: Record<EventInvestigationDimensionId, string> = {
  folder: 'The event names no file, or its folder is a drive, a top-level folder or a system folder.',
  user: 'The event names no account, or only a system account.',
  rule: 'No rule matched the event.',
};

// What a dimension reads, before the value it searches for.
const searchText: Record<EventInvestigationDimensionId, string> = {
  folder: 'events that name',
  user: 'events of account activity (processes, log entries, sessions, tasks; not files) that name',
  rule: 'events that name',
};

const questionText: Record<EventInvestigationDimensionId, string> = {
  folder: 'What else lies in the folder?',
  user: 'What else did the account do?',
  rule: 'Where else did the rule match?',
};

// What the dialog needs before it can offer a start.
interface Loaded {
  eventId: string;
  investigation: EventInvestigation;
  scenario?: ScenarioInfo;
  config: AgentConfigResponse | null;
  configFailure: string | null;
}

function DimensionChoice({
  dimension,
  quota,
  checked,
  onChange,
}: {
  dimension: EventInvestigationDimension;
  quota: number;
  checked: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <Checkbox
      checked={dimension.available && checked}
      disabled={!dimension.available}
      onChange={(change) => onChange(change.currentTarget.checked)}
      label={(
        <Box>
          <Text size="sm" fw={500}>{`${dimension.label}: ${questionText[dimension.id]}`}</Text>
          {dimension.available ? (
            <Text size="xs" c="dimmed" style={{ overflowWrap: 'anywhere' }}>
              {`Up to ${quota} ${searchText[dimension.id]} `}
              <Text span ff="monospace" c="gray.3">{dimension.value}</Text>
            </Text>
          ) : (
            <Text size="xs" c="dimmed">{missingText[dimension.id]}</Text>
          )}
        </Box>
      )}
    />
  );
}

// EventInvestigationModal starts an AI investigation of one event: the event
// with the time around it, and what the chosen dimensions find elsewhere in
// the case.
export function EventInvestigationModal({ event, onClose, onStarted }: EventInvestigationModalProps) {
  const eventId = event?.event_id ?? null;
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const [failure, setFailure] = useState<{ eventId: string; text: string } | null>(null);
  // The dimensions the analyst switched off; every available one starts on.
  const [excluded, setExcluded] = useState<EventInvestigationDimensionId[]>([]);
  const [dryRun, setDryRun] = useState(false);
  const [starting, setStarting] = useState(false);
  const [startError, setStartError] = useState<string | null>(null);

  useEffect(() => {
    if (!eventId) return undefined;
    const controller = new AbortController();
    let configFailure: string | null = null;
    Promise.all([
      getEventInvestigation(eventId, controller.signal),
      getAgentConfig().catch((err: unknown) => {
        configFailure = err instanceof Error ? err.message : String(err);
        return null;
      }),
      // The scenario's limits are a courtesy: the dialog works without them.
      listScenarios().catch(() => null),
    ]).then(([investigation, config, scenarios]) => {
      if (controller.signal.aborted) return;
      setLoaded({
        eventId,
        investigation,
        config,
        configFailure,
        scenario: scenarios?.scenarios?.find((scenario) => scenario.path === investigation.scenario_path),
      });
    }).catch((err: unknown) => {
      if (controller.signal.aborted) return;
      setFailure({ eventId, text: err instanceof Error ? err.message : String(err) });
    });
    return () => controller.abort();
  }, [eventId]);

  // Another event starts with every dimension and no error of the last one.
  const [shownEventId, setShownEventId] = useState(eventId);
  if (shownEventId !== eventId) {
    setShownEventId(eventId);
    setExcluded([]);
    setStartError(null);
    setDryRun(false);
  }

  const current = loaded && loaded.eventId === eventId ? loaded : null;
  const loadFailure = failure && failure.eventId === eventId ? failure.text : null;
  const investigation = current?.investigation;
  const destination = runDestination(current?.config ?? null, current?.configFailure ?? null);
  const blocked = investigation && !investigation.available
    ? investigation.reason || 'The investigation cannot start.'
    : current && !destination.ready ? destination.reason : null;
  const chosen = (investigation?.dimensions ?? [])
    .filter((dimension) => dimension.available && !excluded.includes(dimension.id))
    .map((dimension) => dimension.id);
  const limits = current?.scenario?.effective_limits;

  const start = async () => {
    if (!eventId || !investigation) return;
    setStarting(true);
    setStartError(null);
    try {
      const result = await startAgentRun({
        scenario_path: investigation.scenario_path,
        seed_event_id: eventId,
        // An empty list investigates the event alone; leaving the field out
        // would ask for every dimension.
        dimensions: chosen,
        dry_run: dryRun,
      });
      onStarted(result.run_id);
    } catch (err) {
      setStartError(err instanceof Error ? err.message : 'The investigation did not start');
    } finally {
      setStarting(false);
    }
  };

  return (
    <Modal
      opened={eventId !== null}
      onClose={onClose}
      title="Investigate this event"
      size="lg"
      closeButtonProps={{ 'aria-label': 'Close investigation dialog' }}
    >
      <Stack gap="md">
        {event ? (
          <Box
            p="xs"
            style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}
          >
            <Text size="xs" c="dimmed">{`${event.object_type || 'Event'} · score ${event.score}`}</Text>
            <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
              {event.entity || event.title || event.event_id}
            </Text>
          </Box>
        ) : null}

        {!current && !loadFailure ? <Text size="sm" c="dimmed">Reading the event…</Text> : null}
        {loadFailure ? (
          <Alert icon={<IconAlertCircle size={16} />} color="red" variant="light" title="The event could not be read">
            <Text size="sm">{loadFailure}</Text>
          </Alert>
        ) : null}

        {investigation ? (
          <Stack gap="xs">
            <Text size="sm">
              An AI agent assesses this event with what happened around it in time, and the events that
              the dimensions you choose find elsewhere in the case. The service selects those events; the
              model does not choose what is searched.
            </Text>
            {/* Not a choice: a disabled box would read as "not available". */}
            <Group gap="sm" wrap="nowrap" align="flex-start">
              <Box w={20} ta="center" pt={1} c="forensicBlue.4"><IconClock size={18} aria-hidden /></Box>
              <Box>
                <Text size="sm" fw={500}>Time: what happened around the event?</Text>
                <Text size="xs" c="dimmed">Always read, for this event and for every event a dimension adds.</Text>
              </Box>
            </Group>
            {investigation.dimensions.map((dimension) => (
              <DimensionChoice
                key={dimension.id}
                dimension={dimension}
                quota={investigation.quota}
                checked={!excluded.includes(dimension.id)}
                onChange={(checked) => setExcluded((before) => (checked
                  ? before.filter((id) => id !== dimension.id)
                  : [...before, dimension.id]))}
              />
            ))}
            <Text size="xs" c="dimmed">
              A dimension finds events whose text names the value, so a common account or folder also
              brings ordinary events.
              {limits ? ` Limits: ${limitsText(limits)}.` : ''}
            </Text>
          </Stack>
        ) : null}

        {current && destination.ready && !blocked ? <EvidenceDestination destination={destination} /> : null}
        {blocked ? (
          <Alert icon={<IconAlertCircle size={16} />} color="red" variant="light" title="Start is unavailable">
            <Text size="sm">{blocked}</Text>
          </Alert>
        ) : null}
        {startError ? (
          <Alert icon={<IconInfoCircle size={16} />} color="red" variant="light">{startError}</Alert>
        ) : null}

        {investigation ? (
          <Switch
            label="Dry run (no annotations)"
            description="Runs the investigation and uses model tokens, but does not add tags, comments, or bookmarks"
            checked={dryRun}
            onChange={(change) => setDryRun(change.currentTarget.checked)}
          />
        ) : null}

        <Group justify="flex-end" mt="md">
          <Button variant="subtle" color="gray" onClick={onClose}>Cancel</Button>
          <Button
            color="forensicBlue"
            onClick={() => void start()}
            loading={starting}
            disabled={!current || !investigation || blocked !== null}
          >
            {dryRun ? 'Start Dry Run' : 'Start Investigation'}
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
