import { Box, Group, SegmentedControl, Select, Text } from '@mantine/core';
import { useEffect, useMemo, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, SystemScan, SystemTreeTab } from '../api/types';
import { isAbortError } from '../utils/abort';
import { formatCount } from '../utils/format';
import { systemLabel } from '../utils/processTree';
import { ProcessesView } from './ProcessesView';
import { SystemPathTree, type SystemTreeReveal } from './SystemPathTree';

type SystemsState =
  | { status: 'loading' }
  | { status: 'ready'; systems: SystemScan[]; truncated: boolean }
  | { status: 'error'; message: string };

const TREES: Array<{ value: SystemTreeTab; label: string }> = [
  { value: 'processes', label: 'Processes' },
  { value: 'files', label: 'File system' },
  { value: 'registry', label: 'Registry' },
];

// One system of the case as trees: the processes that ran when THOR scanned
// it, and the file system and registry as far as its log names them.
export function SystemView({
  tree,
  onTreeChange,
  systemKey,
  onSystemChange,
  focusEventId,
  reveal,
  visit = 0,
  standardLog = false,
  onSelectProcess,
  onSelectEvent,
}: {
  tree: SystemTreeTab;
  onTreeChange: (tree: SystemTreeTab) => void;
  // The key of the chosen system's scan; null for the one with the highest
  // score.
  systemKey: string | null;
  onSystemChange: (key: string) => void;
  // The process event the process tree is about.
  focusEventId: string | null;
  // The entry the file or registry tree is asked to show.
  reveal?: SystemTreeReveal | null;
  // Counts how often the view was opened. It stays mounted while another
  // view is shown, and each visit lists the systems again: a receiver adds
  // scans to an open case.
  visit?: number;
  standardLog?: boolean;
  // A process was chosen in the process tree, or an entry in another tree:
  // its event, to show in the evidence details.
  onSelectProcess: (event: EventDetail) => void | Promise<void>;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const [systemsState, setSystemsState] = useState<SystemsState>({ status: 'loading' });

  useEffect(() => {
    const controller = new AbortController();
    api.getSystems(controller.signal)
      .then((listed) => setSystemsState({ status: 'ready', systems: listed.systems, truncated: listed.truncated }))
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        // A list that was read stays when a later visit cannot renew it.
        setSystemsState((previous) => (previous.status === 'ready' ? previous : {
          status: 'error',
          message: error instanceof Error ? error.message : 'The systems could not be listed',
        }));
      });
    return () => controller.abort();
  }, [visit]);

  const systems = systemsState.status === 'ready' ? systemsState.systems : null;
  const system = systems?.find((candidate) => candidate.key === systemKey) ?? systems?.[0] ?? null;
  const options = useMemo(
    () => (systems ?? []).map((candidate) => ({
      value: candidate.key,
      label: `${systemLabel(candidate, systems ?? [])} · ${formatCount(candidate.rows)} rows`,
    })),
    [systems],
  );

  let body: React.ReactNode;
  if (systemsState.status === 'error') {
    body = <Text size="sm" c="red" role="alert" p="md">{systemsState.message}</Text>;
  } else if (!systems) {
    body = <Text size="sm" c="dimmed" p="md" aria-busy="true">Loading the systems…</Text>;
  } else if (!system) {
    body = <Text size="sm" c="dimmed" p="md">This case has no events yet.</Text>;
  } else if (tree === 'processes') {
    body = (
      <ProcessesView
        systemKey={system.key}
        scanEventId={system.process_event_id ?? null}
        focusEventId={focusEventId}
        onSelectProcess={onSelectProcess}
        onTreeScan={onSystemChange}
      />
    );
  } else {
    body = (
      <SystemPathTree
        key={`${tree}:${system.key}`}
        kind={tree}
        system={system.key}
        reveal={reveal}
        standardLog={standardLog}
        onSelectEvent={onSelectEvent}
      />
    );
  }

  return (
    <Box className="system-view">
      <Group className="system-view-bar" gap="sm" wrap="wrap">
        {options.length > 1 ? (
          <Select
            size="xs"
            w={300}
            aria-label="System"
            data={options}
            value={system?.key ?? null}
            onChange={(key) => {
              if (key) onSystemChange(key);
            }}
            searchable
            allowDeselect={false}
            placeholder="Choose a system"
            nothingFoundMessage="No system matches"
            comboboxProps={{ withinPortal: true }}
          />
        ) : system ? (
          <Text
            size="xs"
            fw={600}
            className="process-view-scan"
            title={system.source_file || system.scan_id}
          >
            {systemLabel(system, systems ?? [])}
          </Text>
        ) : null}
        <SegmentedControl
          size="xs"
          aria-label="Tree"
          data={TREES}
          value={tree}
          onChange={(value) => onTreeChange(value as SystemTreeTab)}
        />
        {systemsState.status === 'ready' && systemsState.truncated ? (
          <Text size="xs" c="dimmed">
            The case has more scans than the list holds. Open an event of a system to see it here.
          </Text>
        ) : null}
      </Group>
      {body}
    </Box>
  );
}
