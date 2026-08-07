import { Group, Text, ActionIcon, Badge, Button } from '@mantine/core';
import { IconBriefcase, IconListSearch, IconRobot, IconSettings } from '@tabler/icons-react';
import type { CaseMeta } from '../api/types';
import { APP_VERSION } from '../version';
import thorLensLogo from '../assets/thor-lens-logo.png';
import thorLensLogoRetina from '../assets/thor-lens-logo@2x.png';

interface HeaderProps {
  meta: CaseMeta | null;
  onSettingsClick: () => void;
  onNavigateTimeline: () => void;
  onNavigateCase: () => void;
  onNavigateAgents: () => void;
  currentView?: 'timeline' | 'case' | 'agents';
}

export function Header({
  meta,
  onSettingsClick,
  onNavigateTimeline,
  onNavigateCase,
  onNavigateAgents,
  currentView,
}: HeaderProps) {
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
        <img
          src={thorLensLogo}
          srcSet={`${thorLensLogo} 1x, ${thorLensLogoRetina} 2x`}
          width={302}
          height={94}
          alt="THOR Lens"
          style={{ display: 'block', width: 'auto', height: 26, flexShrink: 0 }}
        />
        <Badge variant="outline" size="xs" color="forensicBlue">
          v{APP_VERSION}
        </Badge>
      </Group>

      <Group gap="md">
        <Group gap="xs" visibleFrom="sm">
          <Text size="xs" c="dimmed">Case:</Text>
          <Badge variant="light" size="sm" color="gray">
            {meta?.case_name || 'Loading...'}
          </Badge>
        </Group>

        <Group gap={2}>
          <Button
            variant={currentView === 'timeline' ? 'filled' : 'subtle'}
            color={currentView === 'timeline' ? 'forensicBlue' : 'gray'}
            size="xs"
            leftSection={<IconListSearch size={14} />}
            onClick={onNavigateTimeline}
            aria-current={currentView === 'timeline' ? 'page' : undefined}
          >
            Timeline
          </Button>
          <Button
            variant={currentView === 'case' ? 'filled' : 'subtle'}
            color={currentView === 'case' ? 'forensicBlue' : 'gray'}
            size="xs"
            leftSection={<IconBriefcase size={14} />}
            onClick={onNavigateCase}
            aria-current={currentView === 'case' ? 'page' : undefined}
          >
            Case
          </Button>
          <Button
            variant={currentView === 'agents' ? 'filled' : 'subtle'}
            color={currentView === 'agents' ? 'forensicBlue' : 'gray'}
            size="xs"
            leftSection={<IconRobot size={14} />}
            onClick={onNavigateAgents}
            aria-current={currentView === 'agents' ? 'page' : undefined}
          >
            Agents
          </Button>
        </Group>

        <ActionIcon 
          variant="subtle" 
          color="gray" 
          size="sm"
          onClick={onSettingsClick}
          title="Settings"
          aria-label="Settings"
        >
          <IconSettings size={16} />
        </ActionIcon>
      </Group>
    </Group>
  );
}
