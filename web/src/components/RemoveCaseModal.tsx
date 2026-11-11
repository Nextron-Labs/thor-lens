import { Alert, Box, Button, Group, Modal, Stack, Text } from '@mantine/core';
import { IconAlertCircle, IconAlertTriangle, IconFolderOpen, IconTrash } from '@tabler/icons-react';
import type { CaseSummary } from '../api/types';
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

/** Confirms permanently deleting a stored case. */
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
        </Box>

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

        <Text size="sm" c="dimmed">
          The original source log is not deleted when it is stored outside the case folder.
        </Text>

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
            disabled={!caseToRemove || removingCase || importBlocked}
            onClick={onConfirm}
          >
            Permanently delete case
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
