import { Badge, Box, CloseButton, Group, Select, Text } from '@mantine/core';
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
import { SystemUserMenu, type SystemUserTarget } from './SystemUserMenu';
import { tourAnchor } from '../tour/tours';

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

// The sections that can be narrowed to one account, as the menu of an
// account names them. A list is offered when the system has it.
const USER_TARGETS: SystemUserTarget[] = [
  { section: 'processes', label: 'Processes of this account' },
  { section: 'files', label: 'Files and folders it owns' },
  { section: 'connections', label: 'Its network connections' },
  { section: 'services', label: 'Services that run as it' },
  { section: 'scheduled-tasks', label: 'Its scheduled tasks' },
  { section: 'sessions', label: 'Its logon sessions and profile' },
  { section: 'users', label: 'The account in Users' },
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
  scoreRevision = 0,
  standardLog = false,
  onShowPath,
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
  // Counts the changes of the case's muted rules: the scores changed, so the
  // systems and the shown section are read again.
  scoreRevision?: number;
  standardLog?: boolean;
  // A file path was chosen in a list: the file tree is to show it.
  onShowPath?: (displayPath: string) => void;
  // A process was chosen in the process tree, or an entry elsewhere: its
  // event, to show in the evidence details.
  onSelectProcess: (event: EventDetail) => void | Promise<void>;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const [systemsState, setSystemsState] = useState<SystemsState>({ status: 'loading' });
  const [sectionsState, setSectionsState] = useState<{ system: string; sections: SystemSection[] } | null>(null);
  const narrow = useMediaQuery('(max-width: 62em)') ?? false;
  // The account the system is narrowed to: the process tree, the file tree
  // and the lists that name accounts keep what is this account's. It is one
  // system's account, so another system starts without it.
  const [user, setUser] = useState<string | null>(null);
  const [userMenu, setUserMenu] = useState<{ account: string; x: number; y: number } | null>(null);
  const [seenRevealToken, setSeenRevealToken] = useState(reveal?.token ?? null);
  // The lowest score the sections show: one choice for the whole view, kept
  // from one section to the next.
  const [minScore, setMinScore] = useState(0);
  // An entry the file tree is asked to show may be another account's, and
  // may have a lower score.
  if (reveal && reveal.token !== seenRevealToken) {
    setSeenRevealToken(reveal.token);
    setUser(null);
    setMinScore(0);
  }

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
  }, [visit, scoreRevision]);

  const systems = systemsState.status === 'ready' ? systemsState.systems : null;
  const system = systems?.find((candidate) => candidate.key === systemKey) ?? systems?.[0] ?? null;
  const shownKey = system?.key ?? null;
  const [userSystem, setUserSystem] = useState(shownKey);
  if (shownKey !== userSystem) {
    setUserSystem(shownKey);
    if (userSystem !== null) setUser(null);
  }
  const chooseUser = (account: string, at: { x: number; y: number }) => setUserMenu({ account, ...at });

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
        key={`processes:${scoreRevision}`}
        systemKey={system.key}
        scanEventId={system.process_event_id ?? null}
        focusEventId={focusEventId}
        user={user}
        onUser={chooseUser}
        onClearUser={() => setUser(null)}
        initialMinScore={minScore}
        onMinScoreChange={setMinScore}
        onSelectProcess={onSelectProcess}
        onTreeScan={onSystemChange}
      />
    );
  } else if (section === 'files' || section === 'registry') {
    body = (
      <SystemPathTree
        key={`${section}:${system.key}:${section === 'files' ? user ?? '' : ''}:${scoreRevision}`}
        kind={section}
        system={system.key}
        reveal={reveal}
        owner={user}
        onUser={chooseUser}
        onClearUser={() => setUser(null)}
        initialMinScore={minScore}
        onMinScoreChange={setMinScore}
        standardLog={standardLog}
        onSelectEvent={onSelectEvent}
      />
    );
  } else {
    body = (
      <SystemList
        key={`${section}:${system.key}:${scoreRevision}`}
        system={system.key}
        list={section}
        label={shown?.label ?? section}
        user={user}
        onUser={chooseUser}
        onClearUser={() => setUser(null)}
        initialMinScore={minScore}
        onMinScoreChange={setMinScore}
        onShowPath={onShowPath}
        onSelectEvent={onSelectEvent}
      />
    );
  }

  return (
    <Box className="system-view">
      <Group className="system-view-bar" gap="sm" wrap="wrap" {...tourAnchor('system-picker')}>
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
            {...tourAnchor('system-sections')}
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
        {user ? (
          <Badge
            variant="light"
            color="forensicBlue"
            radius="sm"
            className="system-user-scope"
            title="The process tree, the file tree and the lists that name accounts show what is this account's. The other sections show everything."
            rightSection={(
              <CloseButton size="xs" aria-label={`Show every account again, not only ${user}`} onClick={() => setUser(null)} />
            )}
          >
            Account: {user}
          </Badge>
        ) : null}
        {systemsState.status === 'ready' && systemsState.truncated ? (
          <Text size="xs" c="dimmed">
            The case has more scans than the list holds. Open an event of a system to see it here.
          </Text>
        ) : null}
      </Group>
      <Box className="system-view-main">
        {!narrow && system ? (
          <Box component="nav" className="system-nav" aria-label="Sections of the system" {...tourAnchor('system-sections')}>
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
      {userMenu ? (
        <SystemUserMenu
          account={userMenu.account}
          x={userMenu.x}
          y={userMenu.y}
          targets={USER_TARGETS.filter((target) => (
            target.section === 'processes' || target.section === 'files'
            || sections?.some((listed) => listed.id === target.section)
          ))}
          onChoose={(target) => {
            setUser(userMenu.account);
            if (target !== section) onSectionChange(target);
          }}
          onClose={() => setUserMenu(null)}
        />
      ) : null}
    </Box>
  );
}
