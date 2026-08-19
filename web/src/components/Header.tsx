import { useState } from 'react';
import { ActionIcon, Badge, Button, Group, Loader, Menu, Stack, Text } from '@mantine/core';
import {
  IconBriefcase,
  IconChevronDown,
  IconFolderOff,
  IconListSearch,
  IconRobot,
  IconSettings,
} from '@tabler/icons-react';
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
  onCloseCase: () => Promise<void>;
  currentView?: 'timeline' | 'case' | 'agents';
}

export function Header({
  meta,
  onSettingsClick,
  onNavigateTimeline,
  onNavigateCase,
  onNavigateAgents,
  onCloseCase,
  currentView,
}: HeaderProps) {
  const [caseMenuOpened, setCaseMenuOpened] = useState(false);
  const [closingCase, setClosingCase] = useState(false);
  const [closeError, setCloseError] = useState<string | null>(null);
  const caseName = meta?.case_name || 'Loading...';

  const handleCloseCase = async () => {
    if (closingCase) return;
    setClosingCase(true);
    setCloseError(null);
    try {
      await onCloseCase();
    } catch (error) {
      setCloseError(error instanceof Error ? error.message : 'The case could not be closed.');
      setClosingCase(false);
    }
  };

  return (
    <Group
      h={42}
      px="md"
      justify="space-between"
      wrap="nowrap"
      style={{
        background: 'var(--mantine-color-dark-7)',
        borderBottom: '1px solid var(--mantine-color-dark-5)',
      }}
    >
      <Group gap="xs" visibleFrom="sm" wrap="nowrap">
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

      <Group gap={0} wrap="nowrap" style={{ gap: 'clamp(0.25rem, 1.2vw, 1rem)' }}>
        <Group gap="xs" wrap="nowrap">
          <Text size="xs" c="dimmed" visibleFrom="sm">Case:</Text>
          <Menu
            shadow="md"
            width={260}
            position="bottom-end"
            opened={caseMenuOpened}
            onChange={(opened) => {
              if (!closingCase) setCaseMenuOpened(opened);
            }}
          >
            <Menu.Target>
              <Button
                variant="light"
                size="compact-xs"
                color="gray"
                rightSection={<IconChevronDown size={12} aria-hidden="true" />}
                aria-label={`Case ${caseName}. Open case actions`}
                disabled={!meta}
                maw={{ base: 104, xs: 180, sm: 240, md: 360 }}
                styles={{
                  label: {
                    minWidth: 0,
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                  },
                }}
              >
                {caseName}
              </Button>
            </Menu.Target>
            <Menu.Dropdown aria-busy={closingCase || undefined} aria-live="polite">
              <Menu.Label>Case actions</Menu.Label>
              <Menu.Item
                color="red"
                leftSection={closingCase ? <Loader size={14} color="red" /> : <IconFolderOff size={14} />}
                disabled={closingCase}
                closeMenuOnClick={false}
                onClick={() => void handleCloseCase()}
              >
                {closingCase ? 'Closing case…' : 'Close case'}
              </Menu.Item>
              {closeError ? (
                <Stack gap={2} px="sm" py="xs" role="alert">
                  <Text size="xs" fw={600} c="red.4">Could not close case</Text>
                  <Text size="xs" c="dimmed">{closeError}</Text>
                </Stack>
              ) : null}
            </Menu.Dropdown>
          </Menu>
        </Group>

        <Group gap={2} wrap="nowrap">
          <Button
            variant={currentView === 'timeline' ? 'filled' : 'subtle'}
            color={currentView === 'timeline' ? 'forensicBlue' : 'gray'}
            size="xs"
            leftSection={<IconListSearch size={14} />}
            onClick={onNavigateTimeline}
            aria-current={currentView === 'timeline' ? 'page' : undefined}
            aria-label="Timeline"
          >
            <Text span size="xs" visibleFrom="xs">Timeline</Text>
          </Button>
          <Button
            variant={currentView === 'case' ? 'filled' : 'subtle'}
            color={currentView === 'case' ? 'forensicBlue' : 'gray'}
            size="xs"
            leftSection={<IconBriefcase size={14} />}
            onClick={onNavigateCase}
            aria-current={currentView === 'case' ? 'page' : undefined}
            aria-label="Case"
          >
            <Text span size="xs" visibleFrom="xs">Case</Text>
          </Button>
          <Button
            variant={currentView === 'agents' ? 'filled' : 'subtle'}
            color={currentView === 'agents' ? 'forensicBlue' : 'gray'}
            size="xs"
            leftSection={<IconRobot size={14} />}
            onClick={onNavigateAgents}
            aria-current={currentView === 'agents' ? 'page' : undefined}
            aria-label="Agents"
          >
            <Text span size="xs" visibleFrom="xs">Agents</Text>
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
