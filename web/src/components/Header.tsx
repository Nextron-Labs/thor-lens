import { useState } from 'react';
import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Group,
  Loader,
  Menu,
  Modal,
  Stack,
  Text,
} from '@mantine/core';
import {
  IconActivity,
  IconAlertTriangle,
  IconBriefcase,
  IconChevronDown,
  IconFolderOff,
  IconListSearch,
  IconRobot,
  IconSettings,
} from '@tabler/icons-react';
import type { CaseMeta, MCPInfo } from '../api/types';
import { APP_VERSION } from '../version';
import thorLensLogo from '../assets/thor-lens-logo.png';
import thorLensLogoRetina from '../assets/thor-lens-logo@2x.png';
import { RoleAlert } from './RoleAlert';

interface HeaderProps {
  meta: CaseMeta | null;
  mcpInfo?: MCPInfo;
  onSettingsClick: () => void;
  onNavigateTimeline: () => void;
  onNavigateCase: () => void;
  onNavigateAgents: () => void;
  onNavigateOperations: () => void;
  onRefreshServiceState?: () => Promise<void>;
  onCloseCase: (caseActivationID: string) => Promise<void>;
  currentView?: 'timeline' | 'case' | 'agents' | 'operations';
}

export function Header({
  meta,
  mcpInfo,
  onSettingsClick,
  onNavigateTimeline,
  onNavigateCase,
  onNavigateAgents,
  onNavigateOperations,
  onRefreshServiceState,
  onCloseCase,
  currentView,
}: HeaderProps) {
  const [caseMenuOpened, setCaseMenuOpened] = useState(false);
  const [closingCase, setClosingCase] = useState(false);
  const [deactivateConfirmationOpen, setDeactivateConfirmationOpen] = useState(false);
  const [closeError, setCloseError] = useState<string | null>(null);
  const [refreshingServiceState, setRefreshingServiceState] = useState(false);
  const [serviceStateRefreshError, setServiceStateRefreshError] = useState<string | null>(null);
  const caseName = meta?.case_name || 'Loading...';

  const handleCloseCase = async () => {
    if (closingCase) return;
    const caseActivationID = mcpInfo?.case_activation_id?.trim();
    if (!caseActivationID) {
      setCloseError('The current service-case identity is unavailable. Refresh the service state and confirm again.');
      return;
    }
    setClosingCase(true);
    setCloseError(null);
    try {
      await onCloseCase(caseActivationID);
    } catch (error) {
      setCloseError(error instanceof Error ? error.message : 'The service case could not be deactivated.');
      setClosingCase(false);
    }
  };

  const requestCaseDeactivation = () => {
    if (closingCase) return;
    setCaseMenuOpened(false);
    setCloseError(null);
    setServiceStateRefreshError(null);
    setDeactivateConfirmationOpen(true);
    if (onRefreshServiceState) {
      setRefreshingServiceState(true);
      void onRefreshServiceState()
        .catch((error: unknown) => {
          setServiceStateRefreshError(
            error instanceof Error ? error.message : 'Current activity could not be refreshed.',
          );
        })
        .finally(() => setRefreshingServiceState(false));
    }
  };

  return (
    <>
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
            <Text size="xs" c="dimmed" visibleFrom="lg">Service case:</Text>
            <Menu
              shadow="md"
              width={280}
              position="bottom-end"
              opened={caseMenuOpened}
              onChange={(opened) => {
                if (!closingCase) setCaseMenuOpened(opened);
              }}
            >
              <Menu.Target>
                <Button
                  variant="light"
                  size="xs"
                  px="xs"
                  color="gray"
                  rightSection={<IconChevronDown size={12} aria-hidden="true" />}
                  aria-label={`Active service case ${caseName}. Open case actions`}
                  disabled={!meta}
                  maw={{ base: 104, xs: 160, sm: 200, md: 260, lg: 360 }}
                  styles={{
                    label: {
                      display: 'block',
                      height: 'auto',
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
                <Menu.Label>Active service case</Menu.Label>
                <Menu.Item
                  color="red"
                  leftSection={closingCase ? <Loader size={14} color="red" /> : <IconFolderOff size={14} />}
                  disabled={closingCase}
                  onClick={requestCaseDeactivation}
                >
                  Deactivate service case…
                </Menu.Item>
              </Menu.Dropdown>
            </Menu>
          </Group>

          <Group gap={2} wrap="nowrap">
            <Button
              variant={currentView === 'timeline' ? 'filled' : 'subtle'}
              color={currentView === 'timeline' ? 'forensicBlue' : 'gray'}
              size="xs"
              px={{ base: 4, md: 'sm' }}
              leftSection={<IconListSearch size={14} />}
              onClick={onNavigateTimeline}
              aria-current={currentView === 'timeline' ? 'page' : undefined}
              aria-label="Timeline"
            >
              <Text span size="xs" visibleFrom="md">Timeline</Text>
            </Button>
            <Button
              variant={currentView === 'case' ? 'filled' : 'subtle'}
              color={currentView === 'case' ? 'forensicBlue' : 'gray'}
              size="xs"
              px={{ base: 4, md: 'sm' }}
              leftSection={<IconBriefcase size={14} />}
              onClick={onNavigateCase}
              aria-current={currentView === 'case' ? 'page' : undefined}
              aria-label="Case"
            >
              <Text span size="xs" visibleFrom="md">Case</Text>
            </Button>
            <Button
              variant={currentView === 'agents' ? 'filled' : 'subtle'}
              color={currentView === 'agents' ? 'forensicBlue' : 'gray'}
              size="xs"
              px={{ base: 4, md: 'sm' }}
              leftSection={<IconRobot size={14} />}
              onClick={onNavigateAgents}
              aria-current={currentView === 'agents' ? 'page' : undefined}
              aria-label="Agents"
            >
              <Text span size="xs" visibleFrom="md">Agents</Text>
            </Button>
            <Button
              variant={currentView === 'operations' ? 'filled' : 'subtle'}
              color={currentView === 'operations' ? 'forensicBlue' : 'gray'}
              size="xs"
              px={{ base: 4, md: 'sm' }}
              leftSection={<IconActivity size={14} />}
              onClick={onNavigateOperations}
              aria-current={currentView === 'operations' ? 'page' : undefined}
              aria-label="Operations"
            >
              <Text span size="xs" visibleFrom="md">Operations</Text>
            </Button>
          </Group>

          <ActionIcon
            variant="subtle"
            color="gray"
            size={30}
            onClick={onSettingsClick}
            title="Settings"
            aria-label="Settings"
          >
            <IconSettings size={16} />
          </ActionIcon>
        </Group>
      </Group>

      <Modal
        opened={deactivateConfirmationOpen}
        onClose={() => {
          if (!closingCase) setDeactivateConfirmationOpen(false);
        }}
        title="Deactivate the active service case?"
        centered
        closeOnClickOutside={!closingCase}
        closeOnEscape={!closingCase}
        withCloseButton={!closingCase}
      >
        <Stack gap="md">
          <Alert color="red" variant="light" icon={<IconAlertTriangle size={18} />}>
            This changes the shared THOR Lens service, not just this browser view.
          </Alert>

          <Box>
            <Text size="sm" c="dimmed">Active service case</Text>
            <Text fw={700} mt={4} style={{ overflowWrap: 'anywhere' }}>{caseName}</Text>
          </Box>

          <Text size="sm">
            MCP will become unavailable for this case, current MCP requests will be interrupted,
            and running AI workers for this case will be stopped. Other browser tabs will also
            leave the active analysis.
          </Text>
          <Text size="sm" c="dimmed">
            Case data and annotations are preserved. A configured network receiver continues
            collecting into its fixed destination case.
          </Text>

          {mcpInfo && (mcpInfo.active_requests !== undefined
            || mcpInfo.active_agent_runs !== undefined) ? (
              <Group gap="xs" wrap="wrap" aria-label="Active work that may be interrupted">
                <Badge color={(mcpInfo.active_requests ?? 0) > 0 ? 'red' : 'gray'} variant="light">
                  {(mcpInfo.active_requests ?? 0).toLocaleString()} active MCP{' '}
                  {(mcpInfo.active_requests ?? 0) === 1 ? 'request' : 'requests'}
                </Badge>
                <Badge color={(mcpInfo.active_agent_runs ?? 0) > 0 ? 'red' : 'gray'} variant="light">
                  {(mcpInfo.active_agent_runs ?? 0).toLocaleString()} running AI{' '}
                  {(mcpInfo.active_agent_runs ?? 0) === 1 ? 'worker' : 'workers'}
                </Badge>
              </Group>
            ) : null}

          {refreshingServiceState ? (
            <Group gap="xs" role="status" aria-live="polite">
              <Loader size={14} />
              <Text size="xs" c="dimmed">Refreshing active MCP requests and AI workers…</Text>
            </Group>
          ) : null}
          {serviceStateRefreshError ? (
            <RoleAlert color="orange" variant="light" role="status">
              Current activity counts could not be refreshed. The service impact described above
              still applies. {serviceStateRefreshError}
            </RoleAlert>
          ) : null}

          {closeError ? (
            <Alert color="red" role="alert">
              The service case could not be deactivated: {closeError}
            </Alert>
          ) : null}

          <Group justify="flex-end">
            <Button
              variant="default"
              onClick={() => setDeactivateConfirmationOpen(false)}
              disabled={closingCase}
            >
              Keep service case active
            </Button>
            <Button
              color="red"
              leftSection={<IconFolderOff size={16} />}
              loading={closingCase}
              disabled={!meta || !mcpInfo?.case_activation_id || closingCase}
              onClick={() => void handleCloseCase()}
            >
              Deactivate service case
            </Button>
          </Group>
        </Stack>
      </Modal>
    </>
  );
}
