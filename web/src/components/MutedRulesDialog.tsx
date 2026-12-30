import { useEffect, useMemo, useState } from 'react';
import { Alert, Badge, Box, Button, Group, Modal, ScrollArea, Stack, Switch, Table, Text, TextInput } from '@mantine/core';
import { IconAlertCircle, IconSearch } from '@tabler/icons-react';
import * as api from '../api/client';
import type { MutedReason, ReasonRule, ReasonRulesResponse } from '../api/types';
import { reasonKey, type MutedReasonsControl } from '../utils/mutedReasons';
import { formatCount } from '../utils/format';
import { getThorScoreColor } from '../utils/thorScore';

function plural(count: number, one: string, many: string): string {
  return `${formatCount(count)} ${count === 1 ? one : many}`;
}

// What a rule reaches, as one line.
function reachText(rule: ReasonRule | undefined, hosts: boolean): string {
  if (!rule) return 'No event of this case carries it';
  return `${plural(rule.objects, 'object', 'objects')} · ${plural(rule.events, 'row', 'rows')}`
    + (hosts ? ` · ${plural(rule.hosts, 'host', 'hosts')}` : '');
}

// MutedRulesDialog lists the rules the case leaves out of its scores, and
// the rules of the case by what they reach: where its noise comes from. A
// muted rule stays on every event; its score no longer counts, in every view,
// in the export and for MCP clients.
export function MutedRulesDialog({
  opened,
  onClose,
  control,
  revision,
}: {
  opened: boolean;
  onClose: () => void;
  control: MutedReasonsControl;
  // Names the list as it applies: the rules are counted again when it changes.
  revision: string | number;
}) {
  const [listed, setListed] = useState<ReasonRulesResponse | null>(null);
  const [loadFailure, setLoadFailure] = useState<string | null>(null);
  const [failure, setFailure] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [query, setQuery] = useState('');

  useEffect(() => {
    if (!opened) return undefined;
    const controller = new AbortController();
    api.getReasonRules(controller.signal)
      .then((answer) => {
        setListed(answer);
        setLoadFailure(null);
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        setLoadFailure(error instanceof Error ? error.message : 'The rules of the case could not be listed');
      });
    return () => controller.abort();
  }, [opened, revision]);

  const rulesByKey = useMemo(
    () => new Map((listed?.rules ?? []).map((rule) => [reasonKey(rule), rule])),
    [listed],
  );
  const severalHosts = (listed?.rules ?? []).some((rule) => rule.hosts > 1);
  const needle = query.trim().toLowerCase();
  const shownRules = (listed?.rules ?? []).filter((rule) => (
    !needle || rule.name.toLowerCase().includes(needle) || rule.kind.toLowerCase().includes(needle)
  ));

  const run = async (key: string, change: () => Promise<void>) => {
    setBusy(key);
    setFailure(null);
    try {
      await change();
    } catch (error) {
      setFailure(error instanceof Error ? error.message : 'The list of muted rules could not be changed');
    } finally {
      setBusy(null);
    }
  };
  // An entry of one host is its own entry: the rule may be muted in the
  // whole case and on hosts.
  const entryKey = (reason: MutedReason) => `${reasonKey(reason)}\u001e${reason.host ?? ''}`;
  const unmute = (reason: MutedReason) => run(entryKey(reason), () => control.unmute(reason));

  const withoutScore = listed ? listed.thor_scored_objects - listed.scored_objects : 0;
  return (
    <Modal
      opened={opened}
      onClose={onClose}
      title="Muted rules"
      size="xl"
      closeButtonProps={{ 'aria-label': 'Close muted rules dialog' }}
    >
      <Stack gap="md">
        <Text size="sm">
          A muted rule stays on every event that carries it, but its score no longer counts. No row
          disappears: an event with other findings keeps their score, and one without is shown without a
          score. This holds for the Timeline, the System and Case views, the export and MCP clients.
        </Text>

        <Switch
          label="Apply the muted rules"
          description="Off: every view shows THOR's own scores, and the list is kept."
          checked={!control.paused}
          disabled={busy !== null}
          onChange={(change) => {
            const paused = !change.currentTarget.checked;
            void run('paused', () => control.setPaused(paused));
          }}
        />

        {failure ? (
          <Alert icon={<IconAlertCircle size={16} />} color="red" variant="light">{failure}</Alert>
        ) : null}

        <Box role="group" aria-label="Muted rules of this case">
          <Text size="xs" fw={600} c="dimmed" tt="uppercase" mb={6}>
            {control.reasons.length === 0 ? 'No rule is muted' : plural(control.reasons.length, 'muted rule', 'muted rules')}
          </Text>
          {listed && control.reasons.length > 0 ? (
            <Text size="xs" c="dimmed" mb={6} role="status">
              {control.paused
                ? 'The list is paused: every rule counts.'
                : `${formatCount(withoutScore)} of ${plural(listed.thor_scored_objects, 'object', 'objects')} with a score of THOR `
                  + `${withoutScore === 1 ? 'has' : 'have'} none now`
                  + (listed.muted_max_score > 0 ? `; the highest score left out is ${Math.round(listed.muted_max_score)}.` : '.')}
            </Text>
          ) : null}
          <Stack gap={4}>
            {control.reasons.map((reason) => (
              <Group key={reason.id} gap="sm" wrap="nowrap" justify="space-between" className="muted-rule-row">
                <Box style={{ minWidth: 0 }}>
                  <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>{reason.name}</Text>
                  <Text size="xs" c="dimmed">
                    {reason.kind ? `${reason.kind} · ` : ''}
                    {reason.host
                      ? `only on ${reason.host}`
                      : listed ? reachText(rulesByKey.get(reasonKey(reason)), severalHosts) : ''}
                  </Text>
                </Box>
                <Button
                  size="compact-xs"
                  variant="default"
                  aria-label={reason.host ? `Unmute ${reason.name} on ${reason.host}` : `Unmute ${reason.name}`}
                  loading={busy === entryKey(reason)}
                  disabled={busy !== null && busy !== entryKey(reason)}
                  onClick={() => void unmute(reason)}
                >
                  Unmute
                </Button>
              </Group>
            ))}
          </Stack>
        </Box>

        <Box role="group" aria-label="Rules of this case">
          <Group justify="space-between" align="flex-end" mb={6} wrap="wrap" gap="xs">
            <Box>
              <Text size="xs" fw={600} c="dimmed" tt="uppercase">Rules of this case</Text>
              <Text size="xs" c="dimmed">
                The rules and heuristics that gave events a score, the one that reaches most objects first.
              </Text>
            </Box>
            <TextInput
              size="xs"
              w={220}
              value={query}
              onChange={(change) => setQuery(change.currentTarget.value)}
              placeholder="Filter rules"
              aria-label="Filter rules"
              leftSection={<IconSearch size={14} />}
            />
          </Group>
          {loadFailure ? (
            <Alert icon={<IconAlertCircle size={16} />} color="red" variant="light" title="The rules could not be listed">
              {loadFailure}
            </Alert>
          ) : null}
          {!listed && !loadFailure ? <Text size="sm" c="dimmed">Counting the rules…</Text> : null}
          {listed ? (
            <ScrollArea.Autosize mah={360} type="auto">
              <Table verticalSpacing={4} horizontalSpacing="xs" stickyHeader aria-label="Rules of this case">
                <Table.Thead>
                  <Table.Tr>
                    <Table.Th>Rule</Table.Th>
                    <Table.Th ta="right">Objects</Table.Th>
                    <Table.Th ta="right">Rows</Table.Th>
                    {severalHosts ? <Table.Th ta="right">Hosts</Table.Th> : null}
                    <Table.Th ta="right">Score</Table.Th>
                    <Table.Th />
                  </Table.Tr>
                </Table.Thead>
                <Table.Tbody>
                  {shownRules.map((rule) => {
                    const key = reasonKey(rule);
                    const muted = control.find(rule);
                    return (
                      <Table.Tr key={key}>
                        <Table.Td>
                          <Text size="xs" ff="monospace" c={muted ? 'dimmed' : undefined} style={{ overflowWrap: 'anywhere' }}>
                            {rule.name}
                          </Text>
                          <Group gap={6}>
                            <Text size="xs" c="dimmed">{rule.kind || 'No kind'}</Text>
                            {muted ? <Badge size="xs" variant="light" color="gray" tt="none">Muted</Badge> : null}
                          </Group>
                        </Table.Td>
                        <Table.Td ta="right"><Text size="xs" ff="monospace">{formatCount(rule.objects)}</Text></Table.Td>
                        <Table.Td ta="right"><Text size="xs" ff="monospace">{formatCount(rule.events)}</Text></Table.Td>
                        {severalHosts ? (
                          <Table.Td ta="right"><Text size="xs" ff="monospace">{formatCount(rule.hosts)}</Text></Table.Td>
                        ) : null}
                        <Table.Td ta="right">
                          <Text size="xs" ff="monospace" fw={700} c={getThorScoreColor(rule.max_score, 'token')}>
                            {Math.round(rule.max_score)}
                          </Text>
                        </Table.Td>
                        <Table.Td ta="right">
                          <Button
                            size="compact-xs"
                            variant={muted ? 'default' : 'light'}
                            color="gray"
                            aria-label={`${muted ? 'Unmute' : 'Mute'} ${rule.name}`}
                            loading={busy === key}
                            disabled={busy !== null && busy !== key}
                            onClick={() => void run(key, () => (muted ? control.unmute(muted) : control.mute(rule)))}
                          >
                            {muted ? 'Unmute' : 'Mute'}
                          </Button>
                        </Table.Td>
                      </Table.Tr>
                    );
                  })}
                </Table.Tbody>
              </Table>
              {shownRules.length === 0 ? (
                <Text size="sm" c="dimmed" p="sm">
                  {listed.rules.length === 0 ? 'No event of this case has a score.' : 'No rule matches the filter.'}
                </Text>
              ) : null}
            </ScrollArea.Autosize>
          ) : null}
          {listed?.truncated ? (
            <Text size="xs" c="dimmed" mt={6}>
              {`The ${formatCount(listed.rules.length)} rules that reach most of ${formatCount(listed.total)}.`}
            </Text>
          ) : null}
        </Box>

        <Group justify="flex-end">
          <Button variant="subtle" color="gray" onClick={onClose}>Close</Button>
        </Group>
      </Stack>
    </Modal>
  );
}
