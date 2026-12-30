import { useState } from 'react';
import {
  ActionIcon,
  Alert,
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
  IconArrowsExchange,
  IconBriefcase,
  IconChevronDown,
  IconDeviceDesktopSearch,
  IconFolderOff,
  IconListSearch,
  IconRobot,
  IconSettings,
  IconZoomCode,
} from '@tabler/icons-react';
import type { ViewMode } from '../App';
import type { CaseMeta, MCPInfo } from '../api/types';
import type { OperatingMode } from '../utils/operatingMode';
import { useOperatingMode } from '../utils/operatingModeContext';
import { CaseCloseImpact } from './CaseCloseImpact';
import { ModeBadge } from './ModeBadge';
import { SignOutButton } from './SignOutButton';
import { SwitchCaseModal } from './SwitchCaseModal';
import { ToolbarBrand, ToolbarSeparator } from './WindowFrame';
import { tourAnchor } from '../tour/tours';

// The views of a case, in the order of the toolbar.
const VIEWS = [
  { view: 'timeline', label: 'Timeline', Icon: IconListSearch },
  { view: 'case', label: 'Case', Icon: IconBriefcase },
  { view: 'system', label: 'System', Icon: IconDeviceDesktopSearch },
  { view: 'rules', label: 'Rules', Icon: IconZoomCode },
  { view: 'agents', label: 'Agents', Icon: IconRobot },
  { view: 'operations', label: 'Operations', Icon: IconActivity },
] as const;

interface HeaderProps {
  meta: CaseMeta | null;
  mcpInfo?: MCPInfo;
  // The mode this THOR Lens runs in, named in the toolbar.
  // Default: the one the root component provides.
  mode?: OperatingMode;
  onSettingsClick: () => void;
  onNavigateTimeline: () => void;
  onNavigateCase: () => void;
  onNavigateSystem: () => void;
  onNavigateRules: () => void;
  onNavigateAgents: () => void;
  onNavigateOperations: () => void;
  onRefreshServiceState?: () => Promise<void>;
  onCloseCase: (caseActivationID: string) => Promise<void>;
  // Closes the case with this activation ID and opens the named case.
  onSwitchCase: (caseActivationID: string, caseName: string) => Promise<void>;
  currentView?: ViewMode;
}

export function Header({
  meta,
  mcpInfo,
  mode: modeOverride,
  onSettingsClick,
  onNavigateTimeline,
  onNavigateCase,
  onNavigateSystem,
  onNavigateRules,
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
  const providedMode = useOperatingMode();
  const mode = modeOverride ?? providedMode;

  const navigate = {
    timeline: onNavigateTimeline,
    case: onNavigateCase,
    system: onNavigateSystem,
    rules: onNavigateRules,
    agents: onNavigateAgents,
    operations: onNavigateOperations,
  };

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
      <div className="lens-toolbar" {...tourAnchor('toolbar')}>
        <Group gap="sm" wrap="nowrap" style={{ minWidth: 0 }}>
          <Box visibleFrom="sm">
            <ToolbarBrand />
          </Box>
          <Box visibleFrom="sm">
            <ToolbarSeparator />
          </Box>
          <Group component="nav" aria-label="Case views" gap={2} wrap="nowrap">
            {VIEWS.map(({ view, label, Icon }) => (
              <Button
                key={view}
                className="lens-view-button"
                variant="subtle"
                color="gray"
                size="xs"
                px={{ base: 6, md: 'sm' }}
                leftSection={<Icon size={14} />}
                onClick={navigate[view]}
                aria-current={currentView === view ? 'page' : undefined}
                aria-label={label}
              >
                <Text span size="xs" visibleFrom="md">{label}</Text>
              </Button>
            ))}
          </Group>
        </Group>

        <Group gap="sm" wrap="nowrap" style={{ minWidth: 0 }}>
          <Group gap="xs" wrap="nowrap" style={{ minWidth: 0 }}>
            <Text size="xs" c="dimmed" visibleFrom="lg">Current case:</Text>
            <Menu
              width={280}
              position="bottom-end"
              opened={caseMenuOpened}
              onChange={(opened) => {
                if (!closingCase) setCaseMenuOpened(opened);
              }}
            >
              <Menu.Target>
                <Button
                  variant="default"
                  size="xs"
                  px="xs"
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

          <Box visibleFrom="sm">
            <ModeBadge mode={mode} />
          </Box>
          <Group gap={2} wrap="nowrap">
            <ActionIcon
              variant="subtle"
              color="gray"
              size={26}
              onClick={onSettingsClick}
              title="Settings"
              aria-label="Settings"
            >
              <IconSettings size={16} />
            </ActionIcon>
            <SignOutButton size={26} />
          </Group>
        </Group>
      </div>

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
