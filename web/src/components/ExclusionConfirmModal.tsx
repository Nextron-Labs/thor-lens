import { useEffect, useState } from 'react';
import { Box, Button, getDefaultZIndex, Group, Loader, Modal, Stack, Text } from '@mantine/core';
import { IconEyeOff } from '@tabler/icons-react';
import * as api from '../api/client';
import type { ExclusionMatches } from '../api/types';
import { formatRows, highestHiddenScore } from '../utils/exclusionMatches';
import { formatCount } from '../utils/format';
import { THOR_SCORE_BANDS } from '../utils/thorScore';

// An exclusion the analyst asked for, waiting for the confirmation.
export interface ExclusionRequest {
  pattern: string;
  filterType: 'entity' | 'path';
}

// The rows the pattern would hide, as far as the server tells.
type Preview =
  | { state: 'counting' }
  | { state: 'counted'; matches: ExclusionMatches }
  | { state: 'unknown'; error?: string };

// Where a saved exclusion hides its rows.
const REACH = 'in every view, every tab, later sessions and AI runs';

const WARNING_MIN_SCORE = THOR_SCORE_BANDS.find(({ band }) => band === 'warning')!.min;

function CountLine({ preview }: { preview: Preview }) {
  if (preview.state === 'counting') {
    return (
      <Group gap="xs" wrap="nowrap">
        <Loader size="xs" />
        <Text size="sm" c="dimmed">Counting the rows it hides…</Text>
      </Group>
    );
  }
  if (preview.state === 'unknown') {
    return (
      <Text size="sm">
        The rows it hides could not be counted{preview.error ? ` (${preview.error})` : ''}. Saving
        it hides them {REACH}.
      </Text>
    );
  }
  const { hidden_events: hidden, total_events: total } = preview.matches;
  return (
    <Text size="sm" fw={600}>
      {`Hide ${formatCount(hidden)} of ${formatRows(total)}${highestHiddenScore(preview.matches)} ${REACH}?`}
    </Text>
  );
}

/**
 * Asks before an exclusion is saved: a saved exclusion hides rows from every
 * view and every later session, the AI runs included. Opening it counts the
 * rows the pattern hides; Cancel, Esc or a click outside saves nothing.
 */
export function ExclusionConfirmModal({
  request,
  onCancel,
  onConfirm,
}: {
  request: ExclusionRequest | null;
  onCancel: () => void;
  onConfirm: (request: ExclusionRequest) => void;
}) {
  // The request the dialog shows, also while it closes, and how many it has
  // shown: each new request counts afresh.
  const [shown, setShown] = useState<{ request: ExclusionRequest; number: number } | null>(null);
  if (request && request !== shown?.request) {
    setShown({ request, number: (shown?.number ?? 0) + 1 });
  }

  return (
    <Modal
      opened={request !== null}
      onClose={onCancel}
      title="Save exclusion filter?"
      centered
      // Above the evidence details dialog of narrow screens, whose event menu
      // can ask for an exclusion.
      zIndex={getDefaultZIndex('modal') + 1}
    >
      {shown ? (
        <Confirmation
          key={shown.number}
          request={shown.request}
          onCancel={onCancel}
          // A dialog that is closing saves nothing.
          onConfirm={(confirmed) => {
            if (confirmed === request) onConfirm(confirmed);
          }}
        />
      ) : null}
    </Modal>
  );
}

function Confirmation({
  request,
  onCancel,
  onConfirm,
}: {
  request: ExclusionRequest;
  onCancel: () => void;
  onConfirm: (request: ExclusionRequest) => void;
}) {
  const [preview, setPreview] = useState<Preview>({ state: 'counting' });

  useEffect(() => {
    const controller = new AbortController();
    api.previewExclusionFilter(request.pattern, controller.signal).then(
      (matches) => setPreview({ state: 'counted', matches }),
      (error: unknown) => {
        if (controller.signal.aborted) return;
        setPreview({ state: 'unknown', error: error instanceof Error ? error.message : undefined });
      },
    );
    return () => controller.abort();
  }, [request.pattern]);

  const matches = preview.state === 'counted' ? preview.matches : null;
  const hidden = matches?.hidden_events ?? 0;
  const hidesWarnings = (matches?.hidden_max_score ?? 0) >= WARNING_MIN_SCORE && hidden > 0;

  return (
    <Stack gap="md">
      <Box
        px="sm"
        py={6}
        style={{ background: 'var(--mantine-color-dark-6)', borderRadius: 'var(--mantine-radius-sm)' }}
      >
        <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
          {request.pattern}
        </Text>
      </Box>
      <Box role="status">
        <CountLine preview={preview} />
      </Box>
      <Text size="sm" c="dimmed">
        It hides every row whose entity, title or raw record contains this text, ignoring case.
        Remove it under Exclusions in the filters to show the rows again.
      </Text>
      <Group justify="flex-end" mt="xs">
        {/* The focus starts here: Enter or Space right after the shortcut
            must not save, whatever the count turns out to be. */}
        <Button variant="default" onClick={onCancel} data-autofocus>
          Cancel
        </Button>
        <Button
          color={hidesWarnings ? 'forensicRed' : undefined}
          leftSection={<IconEyeOff size={16} />}
          disabled={preview.state === 'counting'}
          onClick={() => onConfirm(request)}
        >
          {hidden > 0 ? `Hide ${formatRows(hidden)}` : 'Save exclusion'}
        </Button>
      </Group>
    </Stack>
  );
}
