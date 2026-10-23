import { Fragment, type ReactNode } from 'react';
import { Box } from '@mantine/core';
import type { ViewMode } from '../App';
import type { CaseMeta, ExclusionFilter, MCPInfo, UIConfig } from '../api/types';
import { Header } from './Header';
import { LiveCaseStatus } from './LiveCaseStatus';
import { SettingsModal } from './SettingsModal';
import { UndoToast } from './UndoToast';

export type UndoNotice = {
  id: number;
  message: string;
  onUndo: () => void | Promise<void>;
};

interface PageShellProps {
  currentView: ViewMode;
  meta: CaseMeta | null;
  mcpInfo?: MCPInfo;
  uiConfig: UIConfig;
  exclusionFilters: ExclusionFilter[];
  settingsOpen: boolean;
  undoNotice: UndoNotice | null;
  onNavigate: (view: ViewMode) => void;
  onRefreshServiceState: () => Promise<void>;
  onCloseCase: (caseActivationID: string) => Promise<void>;
  onSettingsOpenChange: (opened: boolean) => void;
  onSaveSettings: (config: UIConfig) => void;
  onRemoveExclusionFilter: (id: number) => void;
  onClearAllTags: () => void;
  onDismissUndo: () => void;
  children: ReactNode;
}

// The frame every case view shares. It stays mounted across view switches,
// so the header, the live status, the settings and the undo toast keep their
// state; the view content is keyed by the view and remounts on every switch.
export function PageShell({
  currentView,
  meta,
  mcpInfo,
  uiConfig,
  exclusionFilters,
  settingsOpen,
  undoNotice,
  onNavigate,
  onRefreshServiceState,
  onCloseCase,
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
        currentView={currentView}
      />
      <LiveCaseStatus meta={meta} onReviewReceiver={() => onNavigate('operations')} />

      <Fragment key={currentView}>{children}</Fragment>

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
