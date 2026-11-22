import { Box, Group, Select, Text } from '@mantine/core';
import { useMediaQuery } from '@mantine/hooks';
import { useEffect, useMemo, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, SystemScan, SystemSection } from '../api/types';
import { isAbortError } from '../utils/abort';
import { formatCount } from '../utils/format';
import { systemLabel } from '../utils/processTree';
import { ProcessesView } from './ProcessesView';
import { SystemList } from './SystemList';
import { SystemPathTree, type SystemTreeReveal } from './SystemPathTree';

type SystemsState =
  | { status: 'loading' }
  | { status: 'ready'; systems: SystemScan[]; truncated: boolean }
  | { status: 'error'; message: string };

// The trees every system has; the server names the lists a system has
// objects for.
const TREES_GROUP = 'Trees';
const TREES: Array<{ id: string; label: string }> = [
  { id: 'processes', label: 'Processes' },
  { id: 'files', label: 'File system' },
  { id: 'registry', label: 'Registry' },
];

interface NavItem {
  id: string;
  label: string;
  count?: number;
}

// One system of the case, section by section: its process tree, its file
// system and registry as far as its log names them, and a list for each
// kind of object a forensic examination asks for, such as its services, its
// network connections and its users.
export function SystemView({
  section,
  onSectionChange,
  systemKey,
  onSystemChange,
  focusEventId,
  reveal,
  visit = 0,
  standardLog = false,
  onSelectProcess,
  onSelectEvent,
}: {
  // The ID of the shown tree or list.
  section: string;
  onSectionChange: (section: string) => void;
  // The key of the chosen system's scan; null for the one with the highest
  // score.
  systemKey: string | null;
  onSystemChange: (key: string) => void;
  // The process event the process tree is about.
  focusEventId: string | null;
  // The entry the file or registry tree is asked to show.
  reveal?: SystemTreeReveal | null;
  // Counts how often the view was opened. It stays mounted while another
  // view is shown, and each visit lists the systems and their sections
  // again: a receiver adds scans to an open case.
  visit?: number;
  standardLog?: boolean;
  // A process was chosen in the process tree, or an entry elsewhere: its
  // event, to show in the evidence details.
  onSelectProcess: (event: EventDetail) => void | Promise<void>;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const [systemsState, setSystemsState] = useState<SystemsState>({ status: 'loading' });
  const [sectionsState, setSectionsState] = useState<{ system: string; sections: SystemSection[] } | null>(null);
  const narrow = useMediaQuery('(max-width: 62em)') ?? false;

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
  const shownKey = system?.key ?? null;

  useEffect(() => {
    if (!shownKey) return;
    const controller = new AbortController();
    api.getSystemSections(shownKey, controller.signal)
      .then((listed) => setSectionsState({ system: shownKey, sections: listed.sections }))
      .catch((error: unknown) => {
        // Without the lists the trees still work.
        if (!isAbortError(error)) setSectionsState({ system: shownKey, sections: [] });
      });
    return () => controller.abort();
  }, [shownKey, visit]);

  const sections = sectionsState?.system === shownKey ? sectionsState.sections : null;
  const groups = useMemo(() => {
    const grouped: Array<{ group: string; items: NavItem[] }> = [{
      group: TREES_GROUP,
      items: TREES.map((tree) => (
        tree.id === 'processes' && system?.process_count ? { ...tree, count: system.process_count } : tree
      )),
    }];
    for (const listed of sections ?? []) {
      let group = grouped.find((candidate) => candidate.group === listed.group);
      if (!group) {
        group = { group: listed.group, items: [] };
        grouped.push(group);
      }
      group.items.push({ id: listed.id, label: listed.label, count: listed.count });
    }
    return grouped;
  }, [sections, system?.process_count]);
  const shown = groups.flatMap((group) => group.items).find((item) => item.id === section);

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
  } else if (section === 'processes') {
    body = (
      <ProcessesView
        systemKey={system.key}
        scanEventId={system.process_event_id ?? null}
        focusEventId={focusEventId}
        onSelectProcess={onSelectProcess}
        onTreeScan={onSystemChange}
      />
    );
  } else if (section === 'files' || section === 'registry') {
    body = (
      <SystemPathTree
        key={`${section}:${system.key}`}
        kind={section}
        system={system.key}
        reveal={reveal}
        standardLog={standardLog}
        onSelectEvent={onSelectEvent}
      />
    );
  } else {
    body = (
      <SystemList
        key={`${section}:${system.key}`}
        system={system.key}
        list={section}
        label={shown?.label ?? section}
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
        {narrow && system ? (
          <Select
            size="xs"
            w={240}
            aria-label="Section"
            data={groups.map((group) => ({
              group: group.group,
              items: group.items.map((item) => ({
                value: item.id,
                label: item.count === undefined ? item.label : `${item.label} · ${formatCount(item.count)}`,
              })),
            }))}
            value={shown ? section : null}
            onChange={(value) => {
              if (value) onSectionChange(value);
            }}
            allowDeselect={false}
            comboboxProps={{ withinPortal: true }}
          />
        ) : null}
        {systemsState.status === 'ready' && systemsState.truncated ? (
          <Text size="xs" c="dimmed">
            The case has more scans than the list holds. Open an event of a system to see it here.
          </Text>
        ) : null}
      </Group>
      <Box className="system-view-main">
        {!narrow && system ? (
          <Box component="nav" className="system-nav" aria-label="Sections of the system">
            {groups.map((group) => (
              <Box key={group.group} role="group" aria-label={group.group}>
                <Text className="system-nav-group" aria-hidden="true">{group.group}</Text>
                {group.items.map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    className="system-nav-item"
                    aria-current={item.id === section ? 'page' : undefined}
                    onClick={() => onSectionChange(item.id)}
                  >
                    <span className="system-nav-label">{item.label}</span>
                    {item.count !== undefined ? (
                      <span className="system-nav-count">{formatCount(item.count)}</span>
                    ) : null}
                  </button>
                ))}
              </Box>
            ))}
          </Box>
        ) : null}
        {body}
      </Box>
    </Box>
  );
}
