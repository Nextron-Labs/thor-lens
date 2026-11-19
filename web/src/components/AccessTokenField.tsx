import { Box, Button, Group, SegmentedControl, Stack, Text } from '@mantine/core';
import { IconEye, IconEyeOff, IconKey } from '@tabler/icons-react';
import { useState } from 'react';
import * as api from '../api/client';
import { tokenAssignment, type Shell } from '../utils/tokenAssignment';
import { CopyField } from './CopyField';
import { RoleAlert } from './RoleAlert';

interface AccessTokenFieldProps {
  // The environment variable the client setup below reads.
  variable: string;
}

// AccessTokenField shows the access token of the service on request, to copy
// it or the command that sets it where an AI client runs. The token stays out
// of the page until it is asked for, and leaves it again with Hide.
export function AccessTokenField({ variable }: AccessTokenFieldProps) {
  const [token, setToken] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [shell, setShell] = useState<Shell>('posix');

  const show = async () => {
    setLoading(true);
    setError(null);
    try {
      setToken((await api.getAccessToken()).token);
    } catch (cause: unknown) {
      setError(cause instanceof Error ? cause.message : 'The access token could not be loaded.');
    } finally {
      setLoading(false);
    }
  };

  if (token === null) {
    return (
      <Stack gap="xs">
        <Group gap="sm" wrap="wrap">
          <Button
            type="button"
            size="xs"
            variant="light"
            color="forensicPurple"
            leftSection={<IconEye size={14} />}
            loading={loading}
            onClick={() => void show()}
          >
            Show access token
          </Button>
          <Text size="xs" c="dimmed">
            <IconKey size={12} style={{ verticalAlign: '-2px', marginRight: 4 }} aria-hidden="true" />
            The same token you signed in with. It is not loaded into this page until you ask for it.
          </Text>
        </Group>
        {error ? (
          <RoleAlert color="red" variant="light" role="alert">
            {error}
          </RoleAlert>
        ) : null}
      </Stack>
    );
  }

  return (
    <Stack gap="sm">
      <Box>
        <Group justify="space-between" align="center" gap="sm" mb={5}>
          <Text size="xs" fw={700}>Access token</Text>
          <Button
            type="button"
            size="compact-xs"
            variant="subtle"
            color="gray"
            leftSection={<IconEyeOff size={13} />}
            onClick={() => setToken(null)}
          >
            Hide
          </Button>
        </Group>
        <CopyField value={token} label="access token" p="xs" />
      </Box>
      <Box>
        <Group justify="space-between" align="center" gap="sm" mb={5} wrap="wrap">
          <Text size="xs" fw={700}>Set it in the shell that starts the AI client</Text>
          <SegmentedControl
            size="xs"
            value={shell}
            onChange={(value) => setShell(value as Shell)}
            data={[
              { label: 'macOS / Linux', value: 'posix' },
              { label: 'PowerShell', value: 'powershell' },
            ]}
            aria-label="Shell"
          />
        </Group>
        <CopyField value={tokenAssignment(shell, variable, token)} label="command that sets the token" block />
      </Box>
    </Stack>
  );
}
