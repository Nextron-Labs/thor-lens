import { useState } from 'react';
import {
  ActionIcon,
  Alert,
  Badge,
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
  IconArrowsExchange,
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
import { profileAccent, type ServiceProfile } from '../utils/profile';
import { useProfile } from '../utils/profileContext';
import { CaseCloseImpact } from './CaseCloseImpact';
import { ProfileBadge } from './ProfileBadge';
import { SignOutButton } from './SignOutButton';
import { SwitchCaseModal } from './SwitchCaseModal';

interface HeaderProps {
  meta: CaseMeta | null;
  mcpInfo?: MCPInfo;
  // The profile this THOR Lens runs in, shown by its color and badge.
  // Default: the one the root component provides.
  profile?: ServiceProfile;
  onSettingsClick: () => void;
  onNavigateTimeline: () => void;
  onNavigateCase: () => void;
  onNavigateAgents: () => void;
  onNavigateOperations: () => void;
  onRefreshServiceState?: () => Promise<void>;
  onCloseCase: (caseActivationID: string) => Promise<void>;
  // Closes the case with this activation ID and opens the named case.
  onSwitchCase: (caseActivationID: string, caseName: string) => Promise<void>;
  currentView?: 'timeline' | 'case' | 'agents' | 'operations';
}

export function Header({
  meta,
  mcpInfo,
  profile: profileOverride,
  onSettingsClick,
  onNavigateTimeline,
  onNavigateCase,
  onNavigateAgents,
  onNavigateOperations,
  onRefreshServiceState,
  onCloseCase,
  onSwitchCase,
  currentView,
}: HeaderProps) {
  const [caseMenuOpened, setCaseMenuOpened] = useState(false);
  const [closingCase, setClosingCase] = useState(false);
  const [deactivateConfirmationOpen, setDeactivateConfirmationOpen] = useState(false);
  const [switchCaseOpen, setSwitchCaseOpen] = useState(false);
  const [closeError, setCloseError] = useState<string | null>(null);
  const [refreshingServiceState, setRefreshingServiceState] = useState(false);
  const [serviceStateRefreshError, setServiceStateRefreshError] = useState<string | null>(null);
  const caseName = meta?.case_name || 'Loading...';
  const providedProfile = useProfile();
  const profile = profileOverride ?? providedProfile;

  const handleCloseCase = async () => {
    if (closingCase) return;
    const caseActivationID = mcpInfo?.case_activation_id?.trim();
    if (!caseActivationID) {
      setCloseError('THOR Lens could not confirm which case is open. Refresh the service state and confirm again.');
      return;
    }
    setClosingCase(true);
    setCloseError(null);
    try {
      await onCloseCase(caseActivationID);
    } catch (error) {
      setCloseError(error instanceof Error ? error.message : 'The case could not be closed.');
      setClosingCase(false);
    }
  };

  // Both dialogs show the current MCP requests and AI workers, so both
  // refresh them when they open.
  const refreshServiceState = () => {
    setServiceStateRefreshError(null);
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

  const requestCaseDeactivation = () => {
    if (closingCase) return;
    setCaseMenuOpened(false);
    setCloseError(null);
    setDeactivateConfirmationOpen(true);
    refreshServiceState();
  };

  const requestCaseSwitch = () => {
    if (closingCase) return;
    setCaseMenuOpened(false);
    setSwitchCaseOpen(true);
    refreshServiceState();
  };

  const switchCase = async (targetCaseName: string) => {
    const caseActivationID = mcpInfo?.case_activation_id?.trim();
    if (!caseActivationID) {
      throw new Error('THOR Lens could not confirm which case is open. Refresh the service state and confirm again.');
    }
    await onSwitchCase(caseActivationID, targetCaseName);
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
          // The edge carries the profile's color on every view.
          boxShadow: `inset 0 2px 0 ${profileAccent(profile)}`,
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
          <Badge variant="outline" size="xs" color="gray">
            v{APP_VERSION}
          </Badge>
          <ProfileBadge profile={profile} size="xs" />
        </Group>

        <Group gap={0} wrap="nowrap" style={{ gap: 'clamp(0.25rem, 1.2vw, 1rem)' }}>
          <Group gap="xs" wrap="nowrap">
            <Text size="xs" c="dimmed" visibleFrom="lg">Current case:</Text>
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
                  aria-label={`Current case ${caseName}. Show case actions`}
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
                <Menu.Label>Current case</Menu.Label>
                <Menu.Item
                  leftSection={<IconArrowsExchange size={14} />}
                  disabled={closingCase}
                  onClick={requestCaseSwitch}
                >
                  Switch case…
                </Menu.Item>
                <Menu.Item
                  color="red"
                  leftSection={closingCase ? <Loader size={14} color="red" /> : <IconFolderOff size={14} />}
                  disabled={closingCase}
                  onClick={requestCaseDeactivation}
                >
                  Close case…
                </Menu.Item>
              </Menu.Dropdown>
            </Menu>
          </Group>

          <Group component="nav" aria-label="Case views" gap={2} wrap="nowrap">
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
          <SignOutButton />
        </Group>
      </Group>

      <Modal
        opened={deactivateConfirmationOpen}
        onClose={() => {
          if (!closingCase) setDeactivateConfirmationOpen(false);
        }}
        title="Close this case?"
        centered
        closeOnClickOutside={!closingCase}
        closeOnEscape={!closingCase}
        withCloseButton={!closingCase}
      >
        <Stack gap="md">
          <CaseCloseImpact
            caseName={caseName}
            mcpInfo={mcpInfo}
            refreshing={refreshingServiceState}
            refreshError={serviceStateRefreshError}
          />

          {closeError ? (
            <Alert color="red" role="alert">
              The case could not be closed: {closeError}
            </Alert>
          ) : null}

          <Group justify="flex-end">
            <Button
              variant="default"
              onClick={() => setDeactivateConfirmationOpen(false)}
              disabled={closingCase}
            >
              Keep case open
            </Button>
            <Button
              color="red"
              leftSection={<IconFolderOff size={16} />}
              loading={closingCase}
              disabled={!meta || !mcpInfo?.case_activation_id || closingCase}
              onClick={() => void handleCloseCase()}
            >
              Close case
            </Button>
          </Group>
        </Stack>
      </Modal>

      <SwitchCaseModal
        opened={switchCaseOpen}
        caseName={caseName}
        mcpInfo={mcpInfo}
        refreshingServiceState={refreshingServiceState}
        serviceStateRefreshError={serviceStateRefreshError}
        onClose={() => setSwitchCaseOpen(false)}
        onSwitch={switchCase}
      />
    </>
  );
}
