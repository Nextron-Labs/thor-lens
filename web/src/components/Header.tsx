import { Group, Title, Text, ActionIcon, Badge, Button } from '@mantine/core';
import { IconSettings, IconRobot } from '@tabler/icons-react';
import type { CaseMeta } from '../api/types';
import { APP_VERSION } from '../version';

interface HeaderProps {
  meta: CaseMeta | null;
  onSettingsClick: () => void;
  onNavigateAgents?: () => void;
  currentView?: 'timeline' | 'agents';
}

function formatDateRange(from: string, to: string): string {
  if (!from || !to) return '';
  const f = new Date(from);
  const t = new Date(to);
  return `${f.toLocaleDateString()} - ${t.toLocaleDateString()}`;
}

export function Header({ meta, onSettingsClick, onNavigateAgents, currentView }: HeaderProps) {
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
        <Title order={4} c="forensicBlue.4" fw={600}>
          THOR Lens
        </Title>
        <Badge variant="outline" size="xs" color="forensicBlue">
          v{APP_VERSION}
        </Badge>
      </Group>

      <Group gap="md">
        <Group gap="xs">
          <Text size="xs" c="dimmed">Case:</Text>
          <Badge variant="light" size="sm" color="gray">
            {meta?.case_name || 'Loading...'}
          </Badge>
        </Group>
        
        {meta?.min_ts && meta?.max_ts && currentView === 'timeline' && (
          <Text size="xs" c="dimmed">
            {formatDateRange(meta.min_ts, meta.max_ts)}
          </Text>
        )}

        {(meta?.untimed_rows || 0) > 0 && currentView === 'timeline' && (
          <Badge variant="light" size="sm" color="forensicYellow">
            {meta?.untimed_rows} untimed
          </Badge>
        )}

        {onNavigateAgents && (
          <Button
            variant={currentView === 'agents' ? 'filled' : 'subtle'}
            color={currentView === 'agents' ? 'forensicBlue' : 'gray'}
            size="xs"
            leftSection={<IconRobot size={14} />}
            onClick={onNavigateAgents}
          >
            Agents
          </Button>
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
