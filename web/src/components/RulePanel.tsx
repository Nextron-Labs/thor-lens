import {
  Alert,
  Anchor,
  Badge,
  Box,
  Button,
  Group,
  ScrollArea,
  SegmentedControl,
  Select,
  Stack,
  Tabs,
  Text,
} from '@mantine/core';
import { IconAlertTriangle, IconArrowDown, IconArrowUp, IconVolumeOff } from '@tabler/icons-react';
import { useCallback, useEffect, useMemo, useState } from 'react';
import * as api from '../api/client';
import type {
  EventDetail,
  MutedReason,
  Rule,
  RuleDetail,
  RuleHost,
  RuleObject,
  RuleObjectsResponse,
  RuleRef,
  RulesResponse,
} from '../api/types';
import { useTreeColumnWidths, type TreeColumn } from '../hooks/useTreeColumnWidths';
import { isAbortError } from '../utils/abort';
import { formatUtcDateTime } from '../utils/eventTime';
import { formatCount } from '../utils/format';
import { hostKey, reasonKey, useMutedReasonsControl } from '../utils/mutedReasons';
import { BANDS, describeImpact, onlyRuleShare, ruleScoreText } from '../utils/rules';
import { getThorScoreColor, getThorScoreLabel } from '../utils/thorScore';
import { ResizableTreeTh, TreeFillerTh } from './TreeColumns';
import { tourAnchor } from '../tour/tours';

const PAGE_ROWS = 200;

type DetailState =
  | { status: 'loading' }
  | { status: 'ready'; detail: RuleDetail; key: string }
  | { status: 'missing'; key: string }
  | { status: 'error'; message: string; key: string };

function scoreBadge(score: number, title?: string) {
  return (
    <Badge
      size="xs"
      variant="filled"
      className="process-tree-score"
      title={title ?? getThorScoreLabel(score)}
      style={{ backgroundColor: getThorScoreColor(score, 'css'), color: '#000' }}
    >
      {Math.round(score)}
    </Badge>
  );
}

function seenText(first?: string, last?: string): string | null {
  if (!first && !last) return null;
  const from = first ? formatUtcDateTime(first, false) : '';
  const to = last ? formatUtcDateTime(last, false) : '';
  return from === to || !to ? `seen ${from || to}` : `seen ${from} to ${to}`;
}

// The chosen rule of the Rules view: what it matched, what muting it would
// do, where its objects are, which other rules matched them and what it says
// about itself. Without a rule, an overview of the noisiest rules.
export function RulePanel({
  rule,
  summary,
  listed,
  host,
  hostName,
  hosts,
  scoreRevision,
  visit,
  selectedEventId,
  onRuleChange,
  onHostChange,
  onSelectEvent,
}: {
  // The rule to show; null while the list loads or when it is empty.
  rule: RuleRef | null;
  // The rule as the list has it; null while the list loads, or for a rule
  // that matched nothing here.
  summary: Rule | null;
  listed: RulesResponse | null;
  // The host the view is narrowed to (its key) and its name; empty for all.
  host: string;
  hostName: string;
  hosts: RuleHost[];
  scoreRevision: number;
  visit: number;
  selectedEventId: string | null;
  onRuleChange: (rule: RuleRef | null) => void;
  onHostChange: (host: string | null) => void;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  if (!rule) return <RulesOverview listed={listed} hostName={host ? hostName : ''} />;
  return (
    <ChosenRule
      rule={rule}
      summary={summary}
      host={host}
      hostName={hostName}
      hosts={hosts}
      scoreRevision={scoreRevision}
      visit={visit}
      selectedEventId={selectedEventId}
      onRuleChange={onRuleChange}
      onHostChange={onHostChange}
      onSelectEvent={onSelectEvent}
    />
  );
}

// While the rules load, or where no rule gave an object a score.
function RulesOverview({ listed, hostName }: { listed: RulesResponse | null; hostName: string }) {
  return (
    <Box className="rules-panel">
      <Stack gap="sm" p="md" maw={760}>
        <Text fw={700}>Rules of this case{hostName ? ` on ${hostName}` : ''}</Text>
        <Text size="sm" c="dimmed">
          {listed
            ? 'No rule gave an object a score here, so there is no rule to show.'
            : 'The list holds every rule and heuristic that gave an object a score, the one that matched most objects first.'}
        </Text>
      </Stack>
    </Box>
  );
}

function ChosenRule({
  rule,
  summary,
  host,
  hostName,
  hosts,
  scoreRevision,
  visit,
  selectedEventId,
  onRuleChange,
  onHostChange,
  onSelectEvent,
}: {
  rule: RuleRef;
  summary: Rule | null;
  host: string;
  hostName: string;
  hosts: RuleHost[];
  scoreRevision: number;
  visit: number;
  selectedEventId: string | null;
  onRuleChange: (rule: RuleRef | null) => void;
  onHostChange: (host: string | null) => void;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const control = useMutedReasonsControl();
  // Where a mute would apply: the whole case, or one host. In a case of
  // several hosts a view narrowed to one proposes that host.
  const severalHosts = hosts.length > 1;
  const [chosenScope, setScope] = useState<'case' | 'host'>(host ? 'host' : 'case');
  const scope = severalHosts ? chosenScope : 'case';
  const [muteHost, setMuteHost] = useState<string>(host);
  const [tab, setTab] = useState<string | null>('objects');
  const [state, setState] = useState<DetailState>({ status: 'loading' });
  const impactHost = scope === 'host' ? muteHost : '';
  const requestKey = `${reasonKey(rule)}\u001e${host}\u001e${impactHost}`;

  useEffect(() => {
    const controller = new AbortController();
    api.getRuleDetail(rule, { host, muteHost: impactHost }, controller.signal)
      .then((detail) => setState(detail ? { status: 'ready', detail, key: requestKey } : { status: 'missing', key: requestKey }))
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        setState({ status: 'error', key: requestKey, message: error instanceof Error ? error.message : 'The rule could not be read' });
      });
    return () => controller.abort();
  }, [host, impactHost, requestKey, rule, scoreRevision, visit]);

  const detail = state.status === 'ready' ? state.detail : null;
  // The host a mute on one host proposes: the shown one, else the one with
  // most of the rule's objects.
  const ruleHosts = detail?.hosts ?? [];
  if (scope === 'host' && !muteHost && ruleHosts.length > 0) setMuteHost(ruleHosts[0].key);

  const entries = useMemo<MutedReason[]>(
    () => (control?.reasons ?? summary?.muted ?? []).filter((entry) => reasonKey(entry) === reasonKey(rule)),
    [control?.reasons, rule, summary?.muted],
  );
  const caseEntry = entries.find((entry) => !entry.host);
  const hostEntries = entries.filter((entry) => entry.host);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);
  const run = async (change: () => Promise<void>) => {
    setBusy(true);
    setFailure(null);
    try {
      await change();
    } catch (error) {
      setFailure(error instanceof Error ? error.message : 'The list of muted rules could not be changed');
    } finally {
      setBusy(false);
    }
  };
  const muteHostName = hosts.find((entry) => entry.key === muteHost)?.host ?? muteHost;
  const mutedOnChosenHost = scope === 'host' && hostEntries.some((entry) => hostKey(entry.host) === muteHost);
  const impact = detail && (state.status === 'ready' && state.key === requestKey)
    ? describeImpact(detail.impact, impactHost ? `on ${muteHostName}` : 'in the case')
    : null;

  const share = summary ? onlyRuleShare(summary) : null;
  const seen = summary ? seenText(summary.first_seen, summary.last_seen) : null;
  const paused = control?.paused ?? false;

  return (
    <Box className="rules-panel" component="section" aria-label={rule.name}>
      <Box className="rules-panel-head" {...tourAnchor('rules-head')}>
        <Group gap={8} wrap="nowrap" align="flex-start">
          <Box style={{ minWidth: 0, flex: 1 }}>
            <Text fw={700} className="rules-panel-title" title={rule.name}>{rule.name}</Text>
            <Text size="xs" c="dimmed">
              {[
                rule.kind || 'No kind',
                summary && summary.objects > 0 ? `score ${ruleScoreText(summary)}` : '',
                summary ? `${formatCount(summary.objects)} objects in ${formatCount(summary.rows)} rows` : '',
                summary && summary.hosts > 1 ? `on ${formatCount(summary.hosts)} hosts` : host ? `on ${hostName}` : '',
                share !== null ? `alone on ${share} % of them` : '',
                seen ?? '',
              ].filter(Boolean).join(' · ')}
            </Text>
          </Box>
        </Group>
        {summary && summary.objects > 0 ? (
          <Group gap={6} mt={6} wrap="wrap" aria-label="Objects by THOR's score">
            {BANDS.filter((band) => summary.bands[band.key] > 0).map((band) => (
              <Badge
                key={band.key}
                size="sm"
                variant="light"
                radius="sm"
                tt="none"
                className="rules-band"
                leftSection={<span className="rules-band-dot" style={{ background: band.score ? getThorScoreColor(band.score, 'css') : 'var(--mantine-color-dark-3)' }} />}
              >
                {formatCount(summary.bands[band.key])} {band.label}
              </Badge>
            ))}
            {summary.scored < summary.objects ? (
              <Text size="xs" c="dimmed">
                {formatCount(summary.objects - summary.scored)} of them have no score with the muted rules left out.
              </Text>
            ) : null}
          </Group>
        ) : null}

        <Box className="rules-mute" {...tourAnchor('rules-mute')}>
          {caseEntry ? (
            <Group gap={8} wrap="wrap">
              <Badge size="sm" variant="light" color="gray" tt="none" leftSection={<IconVolumeOff size={12} />}>
                {paused ? 'Muted, paused' : 'Muted in the whole case'}
              </Badge>
              <Text size="xs" c="dimmed">
                {paused
                  ? 'The muted rules are paused: this rule counts until they apply again.'
                  : 'Its objects keep it; its score no longer counts.'}
              </Text>
              <Button size="compact-xs" variant="default" loading={busy} onClick={() => void run(() => control?.unmute(caseEntry) ?? Promise.resolve())}>
                Unmute
              </Button>
            </Group>
          ) : control ? (
            <Stack gap={6}>
              <Group gap={8} wrap="wrap">
                {severalHosts ? (
                  <>
                    <SegmentedControl
                      size="xs"
                      value={scope}
                      onChange={(value) => setScope(value as 'case' | 'host')}
                      data={[
                        { value: 'case', label: 'Whole case' },
                        { value: 'host', label: 'One host' },
                      ]}
                      aria-label="Where to mute the rule"
                    />
                    {scope === 'host' ? (
                      <Select
                        size="xs"
                        w={220}
                        aria-label="Host to mute the rule on"
                        data={(ruleHosts.length > 0 ? ruleHosts : hosts).map((entry) => ({
                          value: entry.key,
                          label: `${entry.host} · ${formatCount(entry.objects)}`,
                        }))}
                        value={muteHost || null}
                        onChange={(value) => setMuteHost(value ?? '')}
                        allowDeselect={false}
                        searchable
                        comboboxProps={{ withinPortal: true }}
                      />
                    ) : null}
                  </>
                ) : null}
                <Button
                  size="compact-sm"
                  variant="default"
                  leftSection={<IconVolumeOff size={14} />}
                  loading={busy}
                  disabled={mutedOnChosenHost || (scope === 'host' && !muteHost)}
                  title="Leave this rule out of the scores. Every event keeps it, and no row disappears."
                  onClick={() => void run(() => control.mute(rule, scope === 'host' ? muteHostName : undefined))}
                >
                  {scope === 'host' ? `Mute on ${muteHostName || 'the host'}` : 'Mute in the whole case'}
                </Button>
              </Group>
              {impact ? <Text size="xs" c="dimmed">{impact.summary}</Text> : null}
              {impact?.warning ? (
                <Alert variant="light" color="yellow" p={6} icon={<IconAlertTriangle size={14} />}>
                  <Text size="xs">{impact.warning}</Text>
                </Alert>
              ) : null}
            </Stack>
          ) : null}
          {hostEntries.length > 0 ? (
            <Group gap={6} mt={6} wrap="wrap">
              {hostEntries.map((entry) => (
                <Badge
                  key={entry.id}
                  size="sm"
                  variant="light"
                  color="gray"
                  tt="none"
                  leftSection={<IconVolumeOff size={12} />}
                  rightSection={(
                    <Anchor
                      component="button"
                      size="xs"
                      c="forensicBlue.3"
                      disabled={busy}
                      onClick={() => void run(() => control?.unmute(entry) ?? Promise.resolve())}
                    >
                      Unmute
                    </Anchor>
                  )}
                >
                  {paused ? `Muted on ${entry.host}, paused` : `Muted on ${entry.host}`}
                </Badge>
              ))}
            </Group>
          ) : null}
          {failure ? <Text size="xs" c="red" role="alert" mt={4}>{failure}</Text> : null}
        </Box>
      </Box>

      <Tabs value={tab} onChange={setTab} className="rules-tabs" keepMounted={false}>
        <Tabs.List {...tourAnchor('rules-tabs')}>
          <Tabs.Tab value="objects">Objects{summary ? ` ${formatCount(summary.objects)}` : ''}</Tabs.Tab>
          <Tabs.Tab value="where">Where</Tabs.Tab>
          <Tabs.Tab value="also">Also matched{detail ? ` ${formatCount(detail.also_matched.length)}` : ''}</Tabs.Tab>
          <Tabs.Tab value="about">About the rule</Tabs.Tab>
        </Tabs.List>
        <Tabs.Panel value="objects" className="rules-tab-panel">
          <RuleObjects
            rule={rule}
            host={host}
            showHost={severalHosts && !host}
            scoreRevision={scoreRevision}
            visit={visit}
            selectedEventId={selectedEventId}
            onSelectEvent={onSelectEvent}
          />
        </Tabs.Panel>
        <Tabs.Panel value="where" className="rules-tab-panel">
          <DetailBody state={state} hostName={host ? hostName : ''}>
            {detail ? <RuleWhere detail={detail} host={host} onHostChange={onHostChange} /> : null}
          </DetailBody>
        </Tabs.Panel>
        <Tabs.Panel value="also" className="rules-tab-panel">
          <DetailBody state={state} hostName={host ? hostName : ''}>
            {detail ? <RuleAlsoMatched detail={detail} onRuleChange={onRuleChange} /> : null}
          </DetailBody>
        </Tabs.Panel>
        <Tabs.Panel value="about" className="rules-tab-panel">
          <DetailBody state={state} hostName={host ? hostName : ''}>
            {detail ? <RuleAboutView detail={detail} /> : null}
          </DetailBody>
        </Tabs.Panel>
      </Tabs>
    </Box>
  );
}

function DetailBody({ state, hostName, children }: { state: DetailState; hostName: string; children: React.ReactNode }) {
  if (state.status === 'loading') return <Text size="sm" c="dimmed" p="md" aria-busy="true">Loading…</Text>;
  if (state.status === 'error') return <Text size="sm" c="red" role="alert" p="md">{state.message}</Text>;
  if (state.status === 'missing') {
    return (
      <Text size="sm" c="dimmed" p="md">
        {hostName ? `The rule matched no object on ${hostName}.` : 'The rule matched no object in this case.'}
      </Text>
    );
  }
  return <ScrollArea className="rules-panel-scroll" scrollbarSize={6}>{children}</ScrollArea>;
}

// A count with a bar that shows its share of the largest one.
function CountRow({
  label,
  count,
  largest,
  title,
  onClick,
}: {
  label: string;
  count: number;
  largest: number;
  title?: string;
  onClick?: () => void;
}) {
  const content = (
    <>
      <span className="rules-count-label" title={title ?? label}>{label}</span>
      <span className="rules-count-bar" aria-hidden="true">
        <span style={{ width: `${Math.max(2, Math.round((count / Math.max(largest, 1)) * 100))}%` }} />
      </span>
      <span className="rules-count-value">{formatCount(count)}</span>
    </>
  );
  return onClick ? (
    <button type="button" className="rules-count rules-count--link" onClick={onClick}>{content}</button>
  ) : (
    <div className="rules-count">{content}</div>
  );
}

function RuleWhere({ detail, host, onHostChange }: { detail: RuleDetail; host: string; onHostChange: (host: string | null) => void }) {
  const largestFolder = detail.folders[0]?.objects ?? 0;
  const largestType = detail.types[0]?.objects ?? 0;
  const largestHost = detail.hosts[0]?.objects ?? 0;
  const grouped = detail.folders.reduce((sum, folder) => sum + folder.objects, 0);
  return (
    <Stack gap="md" p="md" maw={860}>
      {detail.folders.length > 0 ? (
        <Box>
          <Text className="rules-section-title">Folders</Text>
          <Text size="xs" c="dimmed" mb={4}>
            {formatCount(detail.with_path)} objects with a path, grouped as deep as most of them stay together
            {grouped < detail.with_path ? `; the largest groups hold ${formatCount(grouped)}` : ''}.
          </Text>
          {detail.folders.map((folder) => (
            <CountRow key={folder.folder} label={folder.folder} count={folder.objects} largest={largestFolder} />
          ))}
        </Box>
      ) : null}
      {detail.without_path.length > 0 ? (
        <Box>
          <Text className="rules-section-title">Without a path</Text>
          {detail.without_path.map((entry) => (
            <CountRow key={entry.type} label={entry.type || 'No type'} count={entry.objects} largest={largestType} />
          ))}
        </Box>
      ) : null}
      {detail.hosts.length > 1 || (detail.hosts.length === 1 && !host) ? (
        <Box>
          <Text className="rules-section-title">Hosts</Text>
          <Text size="xs" c="dimmed" mb={4}>Choose a host to see its objects alone.</Text>
          {detail.hosts.map((entry) => (
            <CountRow
              key={entry.key}
              label={entry.host}
              count={entry.objects}
              largest={largestHost}
              title={`Show the objects on ${entry.host} alone`}
              onClick={() => onHostChange(entry.key)}
            />
          ))}
        </Box>
      ) : null}
      {detail.types.length > 0 ? (
        <Box>
          <Text className="rules-section-title">Types of object</Text>
          {detail.types.map((entry) => (
            <CountRow key={entry.type} label={entry.type || 'No type'} count={entry.objects} largest={largestType || entry.objects} />
          ))}
        </Box>
      ) : null}
    </Stack>
  );
}

function RuleAlsoMatched({ detail, onRuleChange }: { detail: RuleDetail; onRuleChange: (rule: RuleRef) => void }) {
  if (detail.also_matched.length === 0) {
    return <Text size="sm" c="dimmed" p="md">No other rule with a score matched its objects.</Text>;
  }
  const largest = detail.also_matched[0].objects;
  return (
    <Stack gap={4} p="md" maw={860}>
      <Text size="xs" c="dimmed">
        Other rules that matched its objects, with the number of objects they share. A rule with many shared
        objects keeps their score when this one is muted.
      </Text>
      {detail.also_matched.map((other) => (
        <CountRow
          key={reasonKey(other)}
          label={`${other.name} · ${other.kind}`}
          title={`Show ${other.name}`}
          count={other.objects}
          largest={largest}
          onClick={() => onRuleChange({ kind: other.kind, name: other.name })}
        />
      ))}
    </Stack>
  );
}

function RuleAboutView({ detail }: { detail: RuleDetail }) {
  const { about } = detail;
  const fields: Array<[string, string | undefined]> = [
    ['Author', about.author],
    ['Date', about.date],
    ['ID', about.id],
    ['Origin', about.origin],
  ];
  const empty = !about.description && fields.every(([, value]) => !value) && about.tags.length === 0
    && about.references.length === 0 && about.false_positives.length === 0;
  if (empty) return <Text size="sm" c="dimmed" p="md">THOR's log says nothing more about this rule.</Text>;
  return (
    <Stack gap="sm" p="md" maw={860}>
      {about.description ? <Text size="sm">{about.description}</Text> : null}
      <Box className="rules-about-grid">
        {fields.filter(([, value]) => value).map(([label, value]) => (
          <Box key={label} style={{ display: 'contents' }}>
            <Text size="xs" c="dimmed">{label}</Text>
            <Text size="xs" ff="monospace">{value}</Text>
          </Box>
        ))}
      </Box>
      {about.tags.length > 0 ? (
        <Group gap={4} wrap="wrap">
          {about.tags.map((tag) => <Badge key={tag} size="xs" variant="outline" color="gray" tt="none">{tag}</Badge>)}
        </Group>
      ) : null}
      {about.false_positives.length > 0 ? (
        <Box>
          <Text className="rules-section-title">Known false positives</Text>
          {about.false_positives.map((entry) => <Text key={entry} size="xs">{entry}</Text>)}
        </Box>
      ) : null}
      {about.references.length > 0 ? (
        <Box>
          <Text className="rules-section-title">References</Text>
          {about.references.map((reference) => (
            /^https?:\/\//i.test(reference) ? (
              <Anchor key={reference} size="xs" href={reference} target="_blank" rel="noreferrer noopener" display="block" className="rules-reference">
                {reference}
              </Anchor>
            ) : (
              <Text key={reference} size="xs" className="rules-reference">{reference}</Text>
            )
          ))}
        </Box>
      ) : null}
    </Stack>
  );
}

type ObjectsState =
  | { status: 'loading'; key: string }
  | { status: 'ready'; key: string; page: RuleObjectsResponse }
  | { status: 'error'; key: string; message: string };

type ObjectOrder = '' | 'entity' | 'host' | 'rules' | 'first_seen' | 'last_seen';

const OBJECT_COLUMNS: Record<string, TreeColumn> = {
  object: { id: 'object', label: 'Object', width: 420, minWidth: 160 },
  score: { id: 'score', label: 'Score', width: 86, className: 'process-view-score', title: 'The score now, and THOR’s where it differs' },
  host: { id: 'host', label: 'Host', width: 150 },
  type: { id: 'type', label: 'Type', width: 110 },
  rows: { id: 'rows', label: 'Rows', width: 64, className: 'process-view-number' },
  others: { id: 'others', label: 'Other rules', width: 220, title: 'The other rules with a score that matched the object' },
  seen: { id: 'seen', label: 'Last seen', width: 150 },
};

// The objects a rule matched, one row per object and host, the one with
// THOR's highest score first; a click opens the row with that score.
function RuleObjects({
  rule,
  host,
  showHost,
  scoreRevision,
  visit,
  selectedEventId,
  onSelectEvent,
}: {
  rule: RuleRef;
  host: string;
  showHost: boolean;
  scoreRevision: number;
  visit: number;
  selectedEventId: string | null;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const [order, setOrder] = useState<ObjectOrder>('');
  const key = `${reasonKey(rule)}\u001e${host}\u001e${order}`;
  const [state, setState] = useState<ObjectsState>({ status: 'loading', key });
  const [loadingMore, setLoadingMore] = useState(false);
  const [moreError, setMoreError] = useState<string | null>(null);
  const [opening, setOpening] = useState<string | null>(null);
  const [openError, setOpenError] = useState<string | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    api.getRuleObjects(rule, { host, order, limit: PAGE_ROWS }, controller.signal)
      .then((page) => setState({ status: 'ready', key, page }))
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        setState({ status: 'error', key, message: error instanceof Error ? error.message : 'The objects could not be listed' });
      });
    return () => controller.abort();
  }, [host, key, order, rule, scoreRevision, visit]);

  const page = state.status === 'ready' && state.key === key ? state.page : null;
  const loadMore = useCallback(async () => {
    if (!page) return;
    setLoadingMore(true);
    setMoreError(null);
    try {
      const next = await api.getRuleObjects(rule, { host, order, offset: page.objects.length, limit: PAGE_ROWS });
      setState((previous) => (previous.status === 'ready' && previous.key === key
        ? { ...previous, page: { ...next, objects: [...previous.page.objects, ...next.objects] } }
        : previous));
    } catch (error) {
      setMoreError(error instanceof Error ? error.message : 'The objects could not be loaded');
    } finally {
      setLoadingMore(false);
    }
  }, [host, key, order, page, rule]);

  const open = async (object: RuleObject) => {
    setOpening(object.event_id);
    setOpenError(null);
    try {
      await onSelectEvent(await api.getEventDetail(object.event_id));
    } catch (error) {
      setOpenError(error instanceof Error ? error.message : 'The object could not be opened');
    } finally {
      setOpening(null);
    }
  };

  const columns = useMemo(() => [
    OBJECT_COLUMNS.object,
    OBJECT_COLUMNS.score,
    ...(showHost ? [OBJECT_COLUMNS.host] : []),
    OBJECT_COLUMNS.type,
    OBJECT_COLUMNS.rows,
    OBJECT_COLUMNS.others,
    OBJECT_COLUMNS.seen,
  ], [showHost]);
  const widths = useTreeColumnWidths('rule-objects', columns);
  // A heading sorts by its column; the first order is the score.
  const sortable: Partial<Record<string, ObjectOrder>> = { object: 'entity', host: 'host', others: 'rules', seen: 'last_seen' };
  const heading = (column: TreeColumn) => {
    const sorted = sortable[column.id];
    if (sorted === undefined && column.id !== 'score') return undefined;
    const value = column.id === 'score' ? '' : sorted ?? '';
    const active = order === value;
    return (
      <button
        type="button"
        className="system-list-sort"
        aria-label={`Sort by ${column.label}`}
        aria-pressed={active}
        onClick={() => setOrder(value)}
      >
        {column.label}
        {active ? (column.id === 'object' || column.id === 'host' ? <IconArrowUp size={11} /> : <IconArrowDown size={11} />) : null}
      </button>
    );
  };

  if (state.status === 'error' && state.key === key) return <Text size="sm" c="red" role="alert" p="md">{state.message}</Text>;
  if (!page) return <Text size="sm" c="dimmed" p="md" aria-busy="true">Loading the objects…</Text>;
  if (page.objects.length === 0) return <Text size="sm" c="dimmed" p="md">The rule matched no object here.</Text>;
  return (
    <Box className="process-view-scroll">
      {openError ? <Text size="xs" c="red" role="alert" px="sm" py={4}>{openError}</Text> : null}
      <table className="process-view-table" style={{ minWidth: widths.total }}>
        <thead>
          <tr>
            {columns.map((column) => (
              <ResizableTreeTh key={column.id} column={column} columns={widths}>{heading(column)}</ResizableTreeTh>
            ))}
            <TreeFillerTh />
          </tr>
        </thead>
        <tbody>
          {page.objects.map((object) => {
            const selected = object.event_id === selectedEventId;
            const name = object.entity || object.title || object.object_id;
            const others = object.other_rules;
            return (
              <tr
                key={`${object.host ?? ''}\u001e${object.object_id}`}
                className={`process-view-row process-view-row--linked${selected ? ' process-view-row--selected' : ''}`}
                onClick={opening === null ? () => void open(object) : undefined}
              >
                <td className="process-view-name" title={object.title && object.title !== name ? `${name}\n${object.title}` : name}>
                  <button
                    type="button"
                    className="process-view-open system-tree-path"
                    aria-current={selected ? 'true' : undefined}
                    aria-busy={opening === object.event_id || undefined}
                    disabled={opening === object.event_id}
                    onClick={(click) => {
                      click.stopPropagation();
                      void open(object);
                    }}
                  >
                    {name}
                  </button>
                </td>
                <td className="process-view-score">
                  <span className="rules-object-score">
                    {object.score > 0 ? scoreBadge(object.score) : <span className="rules-no-score">none</span>}
                    {Math.round(object.score) !== Math.round(object.thor_score) ? (
                      <span className="rules-thor-score" title={`THOR's score: ${Math.round(object.thor_score)}`}>
                        {Math.round(object.thor_score)}
                      </span>
                    ) : null}
                  </span>
                </td>
                {showHost ? <td title={object.host}>{object.host}</td> : null}
                <td title={object.object_type}>{object.object_type}</td>
                <td className="process-view-number">{formatCount(object.rows)}</td>
                <td title={others.map((other) => `${other.name} (${other.kind})`).join('\n') || undefined}>
                  {others.length === 0 ? '' : others.length === 1 ? others[0].name : `${others[0].name} +${formatCount(others.length - 1)}`}
                </td>
                <td>{object.last_seen ? formatUtcDateTime(object.last_seen, false) : ''}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
      {page.has_more ? (
        <Group gap="sm" p="sm" wrap="wrap">
          <Text size="xs" c="dimmed">{formatCount(page.objects.length)} of {formatCount(page.total)} objects.</Text>
          <Button size="compact-xs" variant="default" loading={loadingMore} onClick={() => void loadMore()}>
            Load {formatCount(Math.min(PAGE_ROWS, page.total - page.objects.length))} more
          </Button>
          {moreError ? <Text size="xs" c="red" role="alert">{moreError}</Text> : null}
        </Group>
      ) : null}
    </Box>
  );
}
