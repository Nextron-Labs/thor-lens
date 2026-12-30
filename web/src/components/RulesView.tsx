import { Badge, Box, Button, Chip, Group, Select, Switch, Text, TextInput } from '@mantine/core';
import { useMediaQuery } from '@mantine/hooks';
import { IconSearch, IconVolumeOff } from '@tabler/icons-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import * as api from '../api/client';
import type { EventDetail, RuleRef, RulesResponse } from '../api/types';
import { isAbortError } from '../utils/abort';
import { formatCount } from '../utils/format';
import { hostKey, useMutedReasonsControl } from '../utils/mutedReasons';
import { RULE_ORDERS, isMuted, ruleKey, ruleKinds, ruleScoreText, sameRule, shownRules, type RuleOrder } from '../utils/rules';
import { getThorScoreColor, getThorScoreLabel } from '../utils/thorScore';
import { FilteredEmpty } from './FilteredEmpty';
import { RulePanel } from './RulePanel';
import { tourAnchor } from '../tour/tours';

type RulesState =
  | { status: 'loading' }
  | { status: 'ready'; listed: RulesResponse; host: string }
  | { status: 'error'; message: string };

// The case from the side of THOR's rules: on the left every rule and
// heuristic that gave an object a score, the one that matched most objects
// first; on the right the chosen rule, the objects it matched and what muting
// it would do.
export function RulesView({
  rule,
  onRuleChange,
  host,
  onHostChange,
  visit = 0,
  mutedOnlyRequest = 0,
  scoreRevision = 0,
  selectedEventId = null,
  onSelectEvent,
}: {
  // The chosen rule; null for the first the list shows, the one that
  // matched most objects here unless the list is narrowed.
  rule: RuleRef | null;
  onRuleChange: (rule: RuleRef | null) => void;
  // The host the view is narrowed to, as the address names it; null for
  // every host.
  host: string | null;
  onHostChange: (host: string | null) => void;
  // Counts how often the view was opened: each visit lists the rules again,
  // since a receiver adds scans to an open case.
  visit?: number;
  // Counts the requests to show the muted rules alone (Muted rules in the
  // status bar): each one keeps the muted rules and clears the other filters.
  mutedOnlyRequest?: number;
  // Counts the changes of the case's muted rules: the scores changed.
  scoreRevision?: number;
  // The event whose details are shown, to mark its object.
  selectedEventId?: string | null;
  onSelectEvent: (event: EventDetail) => void | Promise<void>;
}) {
  const control = useMutedReasonsControl();
  const [state, setState] = useState<RulesState>({ status: 'loading' });
  const [text, setText] = useState('');
  const [kind, setKind] = useState<string | null>(null);
  const [mutedOnly, setMutedOnly] = useState(false);
  const [order, setOrder] = useState<RuleOrder>('objects');
  const [seenMutedRequest, setSeenMutedRequest] = useState(0);
  if (mutedOnlyRequest !== seenMutedRequest) {
    setSeenMutedRequest(mutedOnlyRequest);
    if (mutedOnlyRequest > 0) {
      setMutedOnly(true);
      setText('');
      setKind(null);
    }
  }
  const narrow = useMediaQuery('(max-width: 62em)') ?? false;
  const shownHost = hostKey(host);

  useEffect(() => {
    const controller = new AbortController();
    api.getRules(shownHost, controller.signal)
      .then((listed) => setState({ status: 'ready', listed, host: shownHost }))
      .catch((error: unknown) => {
        if (isAbortError(error)) return;
        // A list that was read stays when a later visit cannot renew it.
        setState((previous) => (previous.status === 'ready' && previous.host === shownHost ? previous : {
          status: 'error',
          message: error instanceof Error ? error.message : 'The rules could not be listed',
        }));
      });
    return () => controller.abort();
  }, [shownHost, visit, scoreRevision]);

  const listed = state.status === 'ready' ? state.listed : null;
  const rules = useMemo(() => listed?.rules ?? [], [listed]);
  const kinds = useMemo(() => ruleKinds(rules), [rules]);
  const shown = useMemo(
    () => shownRules(rules, { text, kind, mutedOnly }, order),
    [kind, mutedOnly, order, rules, text],
  );
  // Without a chosen rule the view shows the first the list shows: the
  // noisiest, or the first muted one while Muted only is on.
  const first = shown[0] ? { kind: shown[0].kind, name: shown[0].name } : null;
  const shownRule = rule ?? first;
  const mutedCount = useMemo(() => rules.filter(isMuted).length, [rules]);
  const chosen = shownRule ? rules.find((candidate) => sameRule(candidate, shownRule)) ?? null : null;
  // The hosts of the whole case, also while one is shown.
  const hosts = useMemo(() => listed?.hosts ?? [], [listed]);
  const hostOptions = useMemo(() => [
    { value: '', label: 'All hosts' },
    ...hosts.map((entry) => ({ value: entry.key, label: `${entry.host} · ${formatCount(entry.objects)} objects` })),
  ], [hosts]);
  const hostName = hosts.find((entry) => entry.key === shownHost)?.host ?? host ?? '';

  // The chosen rule stays in sight when the list changes.
  const listRef = useRef<HTMLDivElement>(null);
  const shownKey = shownRule ? ruleKey(shownRule) : null;
  useEffect(() => {
    if (!shownKey) return;
    const button = Array.from(listRef.current?.querySelectorAll<HTMLElement>('[data-rule-key]') ?? [])
      .find((candidate) => candidate.dataset.ruleKey === shownKey);
    button?.scrollIntoView({ block: 'nearest' });
  }, [shownKey, shown]);

  // Up and Down move between the rules.
  const handleKeyDown = (press: React.KeyboardEvent<HTMLDivElement>) => {
    if (press.altKey || press.ctrlKey || press.metaKey) return;
    if (press.key !== 'ArrowDown' && press.key !== 'ArrowUp') return;
    const buttons = Array.from(listRef.current?.querySelectorAll<HTMLButtonElement>('button[data-rule-key]') ?? []);
    const current = press.target instanceof HTMLElement ? press.target.closest<HTMLButtonElement>('button[data-rule-key]') : null;
    const next = buttons[(current ? buttons.indexOf(current) : -1) + (press.key === 'ArrowDown' ? 1 : -1)];
    if (next) {
      press.preventDefault();
      next.focus();
      next.click();
    }
  };

  const filtering = Boolean(text.trim() || kind || mutedOnly);
  let list: React.ReactNode;
  if (state.status === 'error') {
    list = <Text size="sm" c="red" role="alert" p="md">{state.message}</Text>;
  } else if (!listed) {
    list = <Text size="sm" c="dimmed" p="md" aria-busy="true">Loading the rules…</Text>;
  } else if (rules.length === 0) {
    list = (
      <Text size="sm" c="dimmed" p="md">
        {shownHost ? 'No rule gave an object of this host a score.' : 'No rule gave an object of this case a score.'}
      </Text>
    );
  } else if (mutedOnly && mutedCount === 0) {
    list = (
      <Box p="md">
        <Text size="sm" fw={600}>No rule is muted in this case.</Text>
        <Text size="xs" c="dimmed" mt={4}>
          Choose a rule to see its objects and what muting it would do, in the whole case or on one host.
        </Text>
        <Button size="compact-xs" variant="default" mt="xs" onClick={() => setMutedOnly(false)}>
          Show every rule
        </Button>
      </Box>
    );
  } else if (shown.length === 0) {
    list = (
      <FilteredEmpty
        message="No rule matches."
        filters={[
          ...(text.trim() ? [`the text “${text.trim()}”`] : []),
          ...(kind ? [`the kind ${kind}`] : []),
          ...(mutedOnly ? ['muted rules only'] : []),
        ]}
        onClear={() => {
          setText('');
          setKind(null);
          setMutedOnly(false);
        }}
      />
    );
  } else {
    list = shown.map((entry) => {
      const current = sameRule(entry, shownRule);
      const muted = isMuted(entry);
      return (
        <button
          key={ruleKey(entry)}
          type="button"
          className="rules-item"
          data-rule-key={ruleKey(entry)}
          aria-current={current ? 'page' : undefined}
          onClick={() => onRuleChange({ kind: entry.kind, name: entry.name })}
        >
          <span className="rules-item-score">
            {entry.objects > 0 ? (
              <Badge
                size="xs"
                variant="filled"
                className="process-tree-score"
                title={`The rule's score: ${getThorScoreLabel(entry.score)}`}
                style={{ backgroundColor: getThorScoreColor(entry.score, 'css'), color: '#000' }}
              >
                {Math.round(entry.score)}
              </Badge>
            ) : null}
          </span>
          <span className="rules-item-text">
            <span className="rules-item-name" title={entry.name}>{entry.name}</span>
            <span className="rules-item-meta">
              {entry.kind || 'No kind'}
              {entry.hosts > 1 ? ` · ${formatCount(entry.hosts)} hosts` : ''}
              {entry.score_min && entry.score_min !== entry.score ? ` · score ${ruleScoreText(entry)}` : ''}
            </span>
          </span>
          {muted ? (
            <IconVolumeOff
              size={13}
              className="rules-item-muted"
              aria-label={entry.muted.some((reason) => !reason.host) ? 'Muted in the case' : 'Muted on a host'}
            />
          ) : null}
          <span className="rules-item-count" title={`${formatCount(entry.objects)} objects, ${formatCount(entry.rows)} rows`}>
            {formatCount(entry.objects)}
          </span>
        </button>
      );
    });
  }

  const paused = control?.paused ?? listed?.paused ?? false;
  const [pausing, setPausing] = useState(false);
  const [pauseFailure, setPauseFailure] = useState<string | null>(null);
  const changePaused = async (next: boolean) => {
    if (!control) return;
    setPausing(true);
    setPauseFailure(null);
    try {
      await control.setPaused(next);
    } catch (error) {
      setPauseFailure(error instanceof Error ? error.message : 'The muted rules could not be paused');
    } finally {
      setPausing(false);
    }
  };
  return (
    <Box className="rules-view">
      <Group className="system-view-bar" gap="sm" wrap="wrap" {...tourAnchor('rules-tools')}>
        {hosts.length > 1 || shownHost ? (
          <Select
            size="xs"
            w={260}
            aria-label="Host"
            data={hostOptions}
            value={shownHost}
            onChange={(value) => onHostChange(value || null)}
            allowDeselect={false}
            searchable
            nothingFoundMessage="No host matches"
            comboboxProps={{ withinPortal: true }}
          />
        ) : null}
        {listed ? (
          <Text size="xs" c="dimmed" aria-live="polite">
            {formatCount(rules.filter((entry) => entry.objects > 0).length)} rules matched{' '}
            {formatCount(listed.objects)} objects{shownHost ? ` on ${hostName}` : ''}.
            {listed.objects > listed.scored
              ? ` ${formatCount(listed.objects - listed.scored)} of them have no score with the muted rules left out.`
              : ''}
            {listed.truncated ? ' The list holds the rules with most objects.' : ''}
          </Text>
        ) : null}
        {control && (control.reasons.length > 0 || paused) ? (
          <Group gap={8} ml="auto" wrap="nowrap">
            {pauseFailure ? <Text size="xs" c="red" role="alert">{pauseFailure}</Text> : null}
            <Switch
              size="xs"
              label="Apply the muted rules"
              checked={!paused}
              disabled={pausing}
              title={paused
                ? 'Off: every view shows THOR’s own scores, and the list of muted rules is kept.'
                : 'Switch off to see THOR’s own scores in every view; the list of muted rules is kept.'}
              onChange={(change) => void changePaused(!change.currentTarget.checked)}
            />
          </Group>
        ) : null}
      </Group>
      <Box className="rules-view-main">
        <Box component="nav" className={`rules-nav${narrow ? ' rules-nav--narrow' : ''}`} aria-label="Rules" {...tourAnchor('rules-list')}>
          <Box className="rules-nav-tools">
            <TextInput
              size="xs"
              value={text}
              onChange={(change) => setText(change.currentTarget.value)}
              placeholder="Filter rules"
              aria-label="Filter rules"
              leftSection={<IconSearch size={14} />}
              disabled={!listed}
            />
            <Group gap={6} wrap="nowrap">
              <Select
                size="xs"
                flex={1}
                aria-label="Kind"
                placeholder="All kinds"
                data={kinds.map((entry) => ({ value: entry.kind, label: `${entry.kind || 'No kind'} · ${formatCount(entry.rules)}` }))}
                value={kind}
                onChange={setKind}
                clearable
                disabled={!listed}
                comboboxProps={{ withinPortal: true }}
              />
              <Select
                size="xs"
                flex={1}
                aria-label="Order"
                data={RULE_ORDERS}
                value={order}
                onChange={(value) => setOrder((value as RuleOrder | null) ?? 'objects')}
                allowDeselect={false}
                disabled={!listed}
                comboboxProps={{ withinPortal: true }}
              />
            </Group>
            <Group gap={6} justify="space-between" wrap="nowrap">
              <Chip size="xs" checked={mutedOnly} onChange={setMutedOnly} disabled={!listed} aria-label="Muted only">
                Muted only{mutedCount > 0 ? ` · ${formatCount(mutedCount)}` : ''}
              </Chip>
              {listed && filtering ? (
                <Text size="xs" c="dimmed">{formatCount(shown.length)} of {formatCount(rules.length)}</Text>
              ) : null}
            </Group>
          </Box>
          <Box className="rules-nav-list" ref={listRef} onKeyDown={handleKeyDown}>
            {list}
          </Box>
        </Box>
        <RulePanel
          key={shownKey ?? ''}
          rule={shownRule}
          summary={chosen}
          listed={listed}
          host={shownHost}
          hostName={hostName}
          hosts={hosts}
          scoreRevision={scoreRevision}
          visit={visit}
          selectedEventId={selectedEventId}
          onRuleChange={onRuleChange}
          onHostChange={onHostChange}
          onSelectEvent={onSelectEvent}
        />
      </Box>
    </Box>
  );
}
