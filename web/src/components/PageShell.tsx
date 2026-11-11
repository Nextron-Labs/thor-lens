import type { ReactNode } from 'react';
import { Alert, Box, Button, Group, Text } from '@mantine/core';
import { IconAlertTriangle } from '@tabler/icons-react';
import type { ViewMode } from '../App';
import type { CaseMeta, ExclusionFilter, MCPInfo, UIConfig } from '../api/types';
import { Header } from './Header';
import { LiveCaseStatus } from './LiveCaseStatus';
import { SettingsModal } from './SettingsModal';
import { UndoToast } from './UndoToast';

export type UndoNotice = {
  id: number;
  message: string;
  // Absent on the notice for a write that failed: there is nothing to undo,
  // and it stays until it is dismissed or replaced.
  onUndo?: () => void | Promise<void>;
};

interface PageShellProps {
  currentView: ViewMode;
  meta: CaseMeta | null;
  // Set when the case did not load completely (useAppState's bootstrapError).
  caseLoadError?: string | null;
  onRetryCaseLoad?: () => void;
  mcpInfo?: MCPInfo;
  uiConfig: UIConfig;
  exclusionFilters: ExclusionFilter[];
  settingsOpen: boolean;
  undoNotice: UndoNotice | null;
  onNavigate: (view: ViewMode) => void;
  onRefreshServiceState: () => Promise<void>;
  onCloseCase: (caseActivationID: string) => Promise<void>;
  onSwitchCase: (caseActivationID: string, caseName: string) => Promise<void>;
  onSettingsOpenChange: (opened: boolean) => void;
  onSaveSettings: (config: UIConfig) => void;
  onRemoveExclusionFilter: (id: number) => void;
  onClearAllTags: () => void;
  onDismissUndo: () => void;
  children: ReactNode;
}

// The frame every case view shares. It stays mounted across view switches,
// so the header, the live status, the settings and the undo toast keep their
// state. The children decide which views stay mounted while hidden.
export function PageShell({
  currentView,
  meta,
  caseLoadError,
  onRetryCaseLoad,
  mcpInfo,
  uiConfig,
  exclusionFilters,
  settingsOpen,
  undoNotice,
  onNavigate,
  onRefreshServiceState,
  onCloseCase,
  onSwitchCase,
  onSettingsOpenChange,
  onSaveSettings,
  onRemoveExclusionFilter,
  onClearAllTags,
  onDismissUndo,
  children,
}: PageShellProps) {
  return (
    <Box style={{ display: 'flex', flexDirection: 'column', height: '100vh' }}>
      <Header
        meta={meta}
        mcpInfo={mcpInfo}
        onSettingsClick={() => onSettingsOpenChange(true)}
        onNavigateTimeline={() => onNavigate('timeline')}
        onNavigateCase={() => onNavigate('case')}
        onNavigateAgents={() => onNavigate('agents')}
        onNavigateOperations={() => onNavigate('operations')}
        onRefreshServiceState={onRefreshServiceState}
        onCloseCase={onCloseCase}
        onSwitchCase={onSwitchCase}
        currentView={currentView}
      />
      <LiveCaseStatus meta={meta} onReviewReceiver={() => onNavigate('operations')} />
      {caseLoadError ? (
        <Alert
          variant="light"
          color="forensicRed"
          icon={<IconAlertTriangle size={16} />}
          title="Case details could not be loaded"
          m="xs"
          py="xs"
        >
          <Group justify="space-between" wrap="nowrap">
            <Text size="sm">{caseLoadError}</Text>
            {onRetryCaseLoad ? (
              <Button size="xs" variant="light" color="forensicRed" onClick={onRetryCaseLoad}>
                Retry
              </Button>
            ) : null}
          </Group>
        </Alert>
      ) : null}

      {children}

      <SettingsModal
        opened={settingsOpen}
        config={uiConfig}
        exclusionFilters={exclusionFilters}
        mcpInfo={mcpInfo}
        activeCaseName={meta?.case_name}
        onClose={() => onSettingsOpenChange(false)}
        onSave={onSaveSettings}
        onRemoveExclusionFilter={onRemoveExclusionFilter}
        onClearAllTags={onClearAllTags}
      />

      {undoNotice ? (
        <UndoToast {...undoNotice} onDismiss={onDismissUndo} />
      ) : null}
    </Box>
  );
}
