import { Box, Stack, Text } from '@mantine/core';
import { IconFolderOpen } from '@tabler/icons-react';
import type { CasesElsewhere } from '../api/types';
import { formatCount } from '../utils/format';
import { CopyField } from './CopyField';
import { RoleAlert } from './RoleAlert';

/** Says after an upgrade why no cases are listed, and how to get them back. */
export function CasesElsewhereNotice({ folders }: { folders: CasesElsewhere[] }) {
  return (
    <RoleAlert
      color="forensicBlue"
      variant="light"
      icon={<IconFolderOpen size={18} />}
      title="Looking for your cases?"
      role="status"
    >
      <Stack gap="sm">
        <Text size="sm">
          There are no cases here yet, but another THOR Lens folder next to this one has some.
          To work with them, stop THOR Lens and start it with their folder:
        </Text>
        {folders.map((folder) => (
          <Box key={folder.data_dir}>
            <Text size="xs" c="dimmed" mb={4} style={{ overflowWrap: 'anywhere' }}>
              {formatCount(folder.cases)} {folder.cases === 1 ? 'case' : 'cases'} in {folder.data_dir}
            </Text>
            <CopyField value={folder.command} label="start command" p="xs" />
          </Box>
        ))}
      </Stack>
    </RoleAlert>
  );
}
