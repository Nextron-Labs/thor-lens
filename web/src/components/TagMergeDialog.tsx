import { useEffect, useState } from 'react';
import {
  Box,
  Button,
  Checkbox,
  Group,
  Loader,
  Modal,
  ScrollArea,
  Stack,
  Text,
  TextInput,
} from '@mantine/core';
import { IconArrowMerge, IconSearch } from '@tabler/icons-react';
import * as api from '../api/client';
import type { TagOriginCounts } from '../api/types';

// The dismissal's tag belongs to the case decision and cannot be merged.
const DISMISSAL_TAG = 'case:not-relevant';

// Ignores case, blanks, hyphens and underscores, as the Tags filter's search.
const squash = (text: string) => text.toLowerCase().replace(/[\s_-]+/g, '');

function plural(count: number, one: string) {
  return `${count} ${one}${count === 1 ? '' : 's'}`;
}

// Who added a tag, with the events of each origin when both did.
function originText({ human, agent }: TagOriginCounts) {
  if (human > 0 && agent > 0) return `human ${human}, AI ${agent}`;
  return human > 0 ? 'human' : 'AI';
}

/**
 * Merges tags, or renames one: the analyst chooses the tags and the name
 * they get. Each tag shows its events and who added it, and the summary
 * names the human and AI tags the merge changes before it is confirmed.
 */
export function TagMergeDialog({
  opened,
  initialSearch,
  onClose,
  onMerge,
}: {
  opened: boolean;
  initialSearch: string;
  onClose: () => void;
  // Rejects with the reason when the server refuses the merge.
  onMerge: (sources: string[], target: string) => Promise<void>;
}) {
  const [counts, setCounts] = useState<Record<string, TagOriginCounts> | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [search, setSearch] = useState('');
  const [chosen, setChosen] = useState<string[]>([]);
  const [target, setTarget] = useState('');
  const [targetEdited, setTargetEdited] = useState(false);
  const [mergeError, setMergeError] = useState<string | null>(null);
  const [merging, setMerging] = useState(false);

  useEffect(() => {
    if (!opened) return undefined;
    const controller = new AbortController();
    setCounts(null);
    setLoadError(null);
    setSearch(initialSearch);
    setChosen([]);
    setTarget('');
    setTargetEdited(false);
    setMergeError(null);
    api.getTagOriginCounts(controller.signal).then(setCounts, (error: unknown) => {
      if (!controller.signal.aborted) setLoadError(error instanceof Error ? error.message : String(error));
    });
    return () => controller.abort();
  }, [opened, initialSearch]);

  const tags = Object.keys(counts ?? {}).filter((tag) => tag.trim().toLowerCase() !== DISMISSAL_TAG);
  const listed = tags.filter((tag) => chosen.includes(tag) || squash(tag).includes(squash(search)));
  const trimmedTarget = target.trim();
  const sources = chosen.filter((tag) => tag !== trimmedTarget);
  const human = sources.reduce((sum, tag) => sum + (counts?.[tag]?.human ?? 0), 0);
  const agent = sources.reduce((sum, tag) => sum + (counts?.[tag]?.agent ?? 0), 0);
  const ready = sources.length > 0 && trimmedTarget !== '' && !merging;

  const toggle = (tag: string, checked: boolean) => {
    const next = checked ? [...chosen, tag] : chosen.filter((name) => name !== tag);
    setChosen(next);
    // Until the analyst types a name, the chosen tag on most events is it.
    if (!targetEdited && counts) {
      setTarget([...next].sort((left, right) => counts[right].count - counts[left].count)[0] ?? '');
    }
  };

  const merge = async () => {
    setMerging(true);
    setMergeError(null);
    try {
      await onMerge(sources, trimmedTarget);
      onClose();
    } catch (error) {
      setMergeError(error instanceof Error ? error.message : String(error));
    } finally {
      setMerging(false);
    }
  };

  return (
    <Modal opened={opened} onClose={onClose} title="Merge tags" centered>
      <Stack gap="sm">
        <Text size="xs" c="dimmed">
          Choose the tags to merge and the name they get. Every event with a chosen tag then has that name instead,
          whether a human or AI added it, and AI tags stay with their runs. To rename a tag, choose it alone and type
          the new name.
        </Text>
        <TextInput
          aria-label="Search tags to merge"
          placeholder="Search tags"
          size="xs"
          leftSection={<IconSearch size={12} />}
          value={search}
          onChange={(event) => setSearch(event.currentTarget.value)}
        />
        {loadError ? (
          <Text size="sm" c="red.4">The tags could not be loaded: {loadError}</Text>
        ) : !counts ? (
          <Group gap="xs"><Loader size="xs" /><Text size="sm" c="dimmed">Loading the tags…</Text></Group>
        ) : (
          <ScrollArea.Autosize mah={260} type="auto">
            <Stack component="ul" gap={4} m={0} p={0} style={{ listStyle: 'none' }}>
              {listed.map((tag) => (
                <Group component="li" key={tag} gap="xs" justify="space-between" wrap="nowrap">
                  <Checkbox
                    size="xs"
                    label={tag}
                    checked={chosen.includes(tag)}
                    onChange={(event) => toggle(tag, event.currentTarget.checked)}
                    styles={{ label: { overflowWrap: 'anywhere' } }}
                  />
                  <Text size="xs" c="dimmed" style={{ flexShrink: 0 }}>
                    {plural(counts[tag].count, 'event')} · {originText(counts[tag])}
                  </Text>
                </Group>
              ))}
            </Stack>
          </ScrollArea.Autosize>
        )}
        <TextInput
          label="Merge into"
          placeholder="Tag name"
          size="xs"
          value={target}
          onChange={(event) => {
            setTarget(event.currentTarget.value);
            setTargetEdited(true);
          }}
        />
        <Box role="status">
          {sources.length > 0 && trimmedTarget ? (
            <Text size="sm">
              {plural(human, 'human tag')} and {plural(agent, 'AI tag')} on {plural(sources.length, 'tag name')} become
              “{trimmedTarget}”. An event that already has “{trimmedTarget}” keeps one. Undo reverts the merge.
            </Text>
          ) : null}
        </Box>
        {mergeError ? <Text size="sm" c="red.4" role="alert">{mergeError}</Text> : null}
        <Group justify="flex-end">
          <Button variant="default" onClick={onClose}>Cancel</Button>
          <Button leftSection={<IconArrowMerge size={16} />} disabled={!ready} loading={merging} onClick={() => void merge()}>
            {sources.length > 0 ? `Merge ${plural(sources.length, 'tag')}` : 'Merge'}
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
