import { Alert, Box, Button, Group, Loader, Modal, Stack, Text, TextInput } from '@mantine/core';
import { IconAlertCircle, IconAlertTriangle, IconFolderOpen, IconLock, IconTrash } from '@tabler/icons-react';
import { useEffect, useState } from 'react';
import { getCaseRemovalPreview } from '../api/client';
import type { CaseRemovalPreview, CaseSummary, CaseWorkCounts } from '../api/types';
import { caseFacts } from '../utils/caseListing';
import { formatUtcDateTime } from '../utils/eventTime';
import { formatCount } from '../utils/format';
import { readableError } from '../utils/ingestView';
import { CaseFactLine } from './CaseList';
import { RoleAlert } from './RoleAlert';

interface RemoveCaseModalProps {
  // The case to delete; the dialog is open while there is one.
  caseToRemove: CaseSummary | null;
  removingCase: boolean;
  removeCaseError: string | null;
  // A case is open, so nothing can be deleted.
  importBlocked: boolean;
  activeServiceCase: CaseSummary | null;
  // False when a notice takes the focus after the dialog closes.
  returnFocus: boolean;
  onClose: () => void;
  onConfirm: () => void;
}

function countOf(count: number, singular: string, plural: string): string {
  return `${formatCount(count)} ${count === 1 ? singular : plural}`;
}

function savedWorkFacts(work: CaseWorkCounts): string[] {
  return [
    countOf(work.tags, 'tag', 'tags'),
    countOf(work.comments, 'comment', 'comments'),
    countOf(work.verdicts, 'verdict', 'verdicts'),
    countOf(work.bookmarks, 'bookmark', 'bookmarks'),
    countOf(work.agent_runs, 'agent run', 'agent runs'),
  ];
}

/**
 * Confirms permanently deleting a stored case. It repeats the facts of the
 * case card and counts the work saved in the case, which the server reads
 * when the dialog opens. When there is work, or it could not be counted, the
 * case name has to be typed.
 */
export function RemoveCaseModal({
  caseToRemove,
  removingCase,
  removeCaseError,
  importBlocked,
  activeServiceCase,
  returnFocus,
  onClose,
  onConfirm,
}: RemoveCaseModalProps) {
  const caseName = caseToRemove?.name;
  const [answer, setAnswer] = useState<{ name: string; preview?: CaseRemovalPreview; error?: string } | null>(null);
  const [typedName, setTypedName] = useState('');
  useEffect(() => {
    setAnswer(null);
    setTypedName('');
    if (!caseName) return undefined;
    const controller = new AbortController();
    getCaseRemovalPreview(caseName, controller.signal).then(
      (preview) => setAnswer({ name: caseName, preview }),
      (error: unknown) => {
        if (!controller.signal.aborted) setAnswer({ name: caseName, error: readableError(error) });
      },
    );
    return () => controller.abort();
  }, [caseName]);

  const current = answer?.name === caseName ? answer : null;
  const preview = current?.preview;
  const counting = current === null;
  const openElsewhere = preview?.open_elsewhere === true;
  const work = preview?.saved_work;
  const hasWork = work
    ? work.tags + work.comments + work.verdicts + work.bookmarks + work.agent_runs > 0
    : !counting && !openElsewhere;
  const needsTypedName = hasWork && !importBlocked;
  const networkReceived = caseToRemove?.ingestion?.network_received === true;
  const facts = caseToRemove
    ? [
        networkReceived ? 'Network receiver' : 'File import',
        ...caseFacts(caseToRemove),
        ...(preview?.min_ts && preview.max_ts
          ? [`Events ${formatUtcDateTime(preview.min_ts, false)} to ${formatUtcDateTime(preview.max_ts, false)}`]
          : []),
      ]
    : [];

  return (
    <Modal
      opened={caseToRemove !== null}
      onClose={onClose}
      title="Permanently delete case?"
      centered
      closeOnClickOutside={!removingCase}
      closeOnEscape={!removingCase}
      withCloseButton={!removingCase}
      returnFocus={returnFocus}
    >
      <Stack gap="md">
        <Alert color="red" icon={<IconAlertTriangle size={18} />}>
          This action cannot be undone.
        </Alert>

        <Box>
          <Text size="sm">You are about to permanently delete:</Text>
          <Text
            fw={700}
            mt={4}
            style={{ overflowWrap: 'anywhere' }}
          >
            {caseToRemove?.name}
          </Text>
          <Box mt={4}>
            <CaseFactLine facts={facts} />
          </Box>
        </Box>

        {counting ? (
          <Group gap="xs">
            <Loader size="xs" />
            <Text size="sm" c="dimmed">Counting the work saved in this case…</Text>
          </Group>
        ) : openElsewhere ? (
          <RoleAlert color="orange" icon={<IconLock size={16} />} role="status">
            Another THOR Lens process has this case open. Its saved work is not read here,
            and the case cannot be deleted until that process closes it.
          </RoleAlert>
        ) : work && hasWork ? (
          <Box>
            <Text size="sm" fw={600}>Saved work in this case:</Text>
            <CaseFactLine facts={savedWorkFacts(work)} />
          </Box>
        ) : work ? (
          <Text size="sm" c="dimmed">No tags, comments, verdicts, bookmarks or agent runs.</Text>
        ) : (
          <Text size="sm" c="dimmed">
            The work saved in this case could not be counted{current?.error ? ` (${current.error})` : ''}.
          </Text>
        )}

        <Box>
          <Text size="sm" fw={600} mb={6}>The case folder and all case data will be deleted, including:</Text>
          <Box component="ul" pl="lg" style={{ fontSize: 'var(--mantine-font-size-sm)' }}>
            <li>Normalized timeline and event files</li>
            <li>Import metadata and diagnostics</li>
            <li>Tags, comments, bookmarks, selections, and exclusion filters</li>
            <li>Structured AI assessments, evidence references, and human dispositions</li>
            <li>Agent run history, traces, logs, and status</li>
          </Box>
        </Box>

        {preview?.receive_session ? (
          <Text size="sm">
            The raw records received over the network for this case are deleted too. THOR Lens keeps
            them outside the case folder until the case is deleted.
          </Text>
        ) : !networkReceived ? (
          <Text size="sm" c="dimmed">
            The original source log is not deleted when it is stored outside the case folder.
          </Text>
        ) : null}

        {needsTypedName ? (
          <TextInput
            label="Type the case name to confirm"
            value={typedName}
            onChange={(event) => setTypedName(event.currentTarget.value)}
            disabled={removingCase}
            autoComplete="off"
            spellCheck={false}
          />
        ) : null}

        {removeCaseError ? (
          <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
            The case could not be deleted: {removeCaseError}
          </Alert>
        ) : null}

        {importBlocked ? (
          <RoleAlert color="orange" icon={<IconFolderOpen size={16} />} role="status">
            Deleting cases is paused while {activeServiceCase?.name || 'another case'} is open.
          </RoleAlert>
        ) : null}

        <Group justify="flex-end" mt="xs">
          <Button
            variant="default"
            onClick={onClose}
            disabled={removingCase}
          >
            Cancel
          </Button>
          <Button
            color="red"
            leftSection={<IconTrash size={16} />}
            loading={removingCase}
            disabled={!caseToRemove || removingCase || importBlocked || counting || openElsewhere
              || (needsTypedName && typedName !== caseToRemove.name)}
            onClick={onConfirm}
          >
            Permanently delete case
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
