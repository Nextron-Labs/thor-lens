import { Group, Title, Text, ActionIcon, Badge } from '@mantine/core';
import { IconSearch, IconSettings } from '@tabler/icons-react';
import type { CaseMeta } from '../api/types';

interface HeaderProps {
  meta: CaseMeta | null;
  onSettingsClick: () => void;
}

function formatDateRange(from: string, to: string): string {
  if (!from || !to) return '';
  const f = new Date(from);
  const t = new Date(to);
  return `${f.toLocaleDateString()} - ${t.toLocaleDateString()}`;
}

export function Header({ meta, onSettingsClick }: HeaderProps) {
  return (
    <Group
      h={42}
      px="md"
      justify="space-between"
      style={{
        background: 'var(--mantine-color-dark-7)',
        borderBottom: '1px solid var(--mantine-color-dark-5)',
      }}
    >
      <Group gap="xs">
        <IconSearch size={16} style={{ color: 'var(--mantine-color-forensicBlue-4)' }} />
        <Title order={4} c="forensicBlue.4" fw={600}>
          THOR Lens
        </Title>
      </Group>

      <Group gap="md">
        <Group gap="xs">
          <Text size="xs" c="dimmed">Case:</Text>
          <Badge variant="light" size="sm" color="gray">
            {meta?.case_name || 'Loading...'}
          </Badge>
        </Group>
        
        {meta?.min_ts && meta?.max_ts && (
          <Text size="xs" c="dimmed">
            {formatDateRange(meta.min_ts, meta.max_ts)}
          </Text>
        )}

        <ActionIcon 
          variant="subtle" 
          color="gray" 
          size="sm"
          onClick={onSettingsClick}
          title="Settings"
        >
          <IconSettings size={16} />
        </ActionIcon>
      </Group>
    </Group>
  );
}

