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

// Stands for the token in the command until the token is asked for.
const TOKEN_PLACEHOLDER = '<access token>';

const SHELL_PROFILE: Record<Shell, string> = {
  posix: 'your shell profile (~/.zshrc or ~/.bashrc)',
  powershell: 'your PowerShell profile ($PROFILE)',
};

// AccessTokenField shows the command that puts the access token of the
// service into the terminal an AI client starts from. The command is there
// from the start, so that a reader sees what to do with the token; the token
// itself stays out of the page until it is asked for, and leaves it again
// with Hide.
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

  return (
    <Stack gap="sm">
      <Box>
        <Group justify="space-between" align="center" gap="sm" mb={5} wrap="wrap">
          <Text size="xs" fw={700}>Command for the terminal that starts the AI client</Text>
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
        <CopyField
          value={tokenAssignment(shell, variable, token ?? TOKEN_PLACEHOLDER)}
          label="command that sets the token"
          block
          disabledReason={token === null
            ? `Choose Show access token to put the token in place of ${TOKEN_PLACEHOLDER}.`
            : undefined}
        />
      </Box>

      <Group gap="sm" wrap="wrap">
        {token === null ? (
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
        ) : (
          <Button
            type="button"
            size="xs"
            variant="light"
            color="gray"
            leftSection={<IconEyeOff size={14} />}
            onClick={() => setToken(null)}
          >
            Hide access token
          </Button>
        )}
        <Text size="xs" c="dimmed">
          <IconKey size={12} style={{ verticalAlign: '-2px', marginRight: 4 }} aria-hidden="true" />
          {token === null
            ? 'The same token you signed in with. It is not loaded into this page until you ask for it.'
            : 'The token is on this page now. Hide it when the command is copied.'}
        </Text>
      </Group>
      {error ? (
        <RoleAlert color="red" variant="light" role="alert">
          {error}
        </RoleAlert>
      ) : null}

      <Text size="xs" c="dimmed">
        The variable lasts as long as that terminal window: run the setup command of the next step
        and start the client in the same window, and run this command again in a new one. To keep
        it, add the line to {SHELL_PROFILE[shell]}; the token is then stored in that file.
      </Text>

      {token !== null ? (
        <Box>
          <Text size="xs" fw={700} mb={5}>The access token alone, for a client that takes it directly</Text>
          <CopyField value={token} label="access token" p="xs" />
        </Box>
      ) : null}
    </Stack>
  );
}
