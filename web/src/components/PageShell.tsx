import { useId, useRef, type ReactNode } from 'react';
import { Alert, Box, Button, Group, Text, VisuallyHidden } from '@mantine/core';
import { IconAlertTriangle, IconVolumeOff } from '@tabler/icons-react';
import type { ViewMode } from '../App';
import type { CaseMeta, ExclusionFilter, MCPInfo, UIConfig } from '../api/types';
import { formatCount } from '../utils/format';
import { mcpConnection } from '../utils/mcpEndpoint';
import { mcpStatus } from '../utils/mcpStatus';
import { useGuidedTour } from '../tour/GuidedTour';
import { tourAnchor } from '../tour/tours';
import { Header } from './Header';
import { LiveCaseStatus } from './LiveCaseStatus';
import { SettingsModal } from './SettingsModal';
import { UndoToast } from './UndoToast';
import { StatusBar, type StatusBarItem } from './WindowFrame';
import './PageShell.css';

export type UndoNotice = {
  id: number;
  message: string;
  // Absent on the notice for a write that failed: there is nothing to undo,
  // and it stays until it is dismissed or replaced.
  onUndo?: () => void | Promise<void>;
};

interface PageShellProps {
  // The muted rules of the case, for the status bar, and what opens their list.
  mutedRules?: { count: number; paused: boolean };
  onOpenMutedRules?: () => void;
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

// The name each view's heading and main region start with.
const VIEW_NAMES: Record<ViewMode, string> = {
  timeline: 'Timeline',
  case: 'Case',
  system: 'System',
  rules: 'Rules',
  agents: 'Agents',
  operations: 'Operations',
};

// The frame every case view shares. It stays mounted across view switches,
// so the header, the live status, the settings and the undo toast keep their
// state. The children decide which views stay mounted while hidden.
//
// A screen reader finds the header as the banner, the view buttons as the
// navigation and the view as the one main region, named by its level-1
// heading. The skip link, the first stop of the keyboard, leads to it.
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
  mutedRules,
  onOpenMutedRules,
  children,
}: PageShellProps) {
  const mainRef = useRef<HTMLElement>(null);
  const headingId = useId();
  const tour = useGuidedTour(currentView);
  const viewHeading = meta ? `${VIEW_NAMES[currentView]}: ${meta.case_name}` : VIEW_NAMES[currentView];

  // The status bar names the open case and says whether MCP serves it,
  // whichever view is open.
  const statusItems: StatusBarItem[] = [];
  if (meta) {
    const hosts = meta.hostnames?.length ?? 0;
    statusItems.push({
      key: 'case',
      text: `Case: ${meta.case_name}`,
    });
    statusItems.push({
      key: 'size',
      text: `${formatCount(meta.source_records ?? meta.input_lines)} records`
        + (hosts > 0 ? ` · ${formatCount(hosts)} ${hosts === 1 ? 'host' : 'hosts'}` : ''),
    });
  }
  // Muted rules change every score of the case, so every view says that
  // some are muted, and leads to them in the Rules view. The item is there
  // with no muted rule too, under the icon of "Mute this rule" on a finding:
  // the Rules view is also where the rules that make the most noise are.
  if (meta && mutedRules && onOpenMutedRules) {
    const { count, paused } = mutedRules;
    statusItems.push({
      key: 'muted-rules',
      icon: <IconVolumeOff size={13} />,
      color: count > 0 && !paused ? 'orange' : undefined,
      text: count === 0 ? 'Muted rules: none' : `Muted rules: ${formatCount(count)}${paused ? ', paused' : ''}`,
      title: count > 0 && !paused
        ? 'Rules of THOR that do not count towards the scores of this case. Show them in the Rules view.'
        : 'Leave a rule that only makes noise in this case out of its scores. Show the muted rules in the Rules view.',
      onClick: onOpenMutedRules,
      tour: tourAnchor('muted-rules'),
    });
  }
  if (mcpInfo) {
    const mcp = mcpStatus(mcpInfo, meta?.case_name);
    statusItems.push({
      key: 'mcp',
      color: mcp.color,
      text: `MCP: ${mcp.label}`,
      detail: mcpInfo.enabled !== false ? mcpConnection(mcpInfo).endpoint : undefined,
    });
  }

  return (
    <Box className="lens-window">
      {/* The link moves the focus itself: following the fragment would add
          it to the address. */}
      <a
        className="page-shell-skip-link"
        href="#case-view-main"
        onClick={(event) => {
          event.preventDefault();
          mainRef.current?.focus();
        }}
      >
        Skip to main content
      </a>
      <Box component="header" style={{ flexShrink: 0 }}>
        <Header
          meta={meta}
          mcpInfo={mcpInfo}
          onSettingsClick={() => onSettingsOpenChange(true)}
          onNavigateTimeline={() => onNavigate('timeline')}
          onNavigateCase={() => onNavigate('case')}
          onNavigateSystem={() => onNavigate('system')}
          onNavigateRules={() => onNavigate('rules')}
          onNavigateAgents={() => onNavigate('agents')}
          onNavigateOperations={() => onNavigate('operations')}
          onRefreshServiceState={onRefreshServiceState}
          onCloseCase={onCloseCase}
          onSwitchCase={onSwitchCase}
          currentView={currentView}
        />
        <LiveCaseStatus meta={meta} onReviewReceiver={() => onNavigate('operations')} />
      </Box>

      <Box
        component="main"
        ref={mainRef}
        id="case-view-main"
        tabIndex={-1}
        aria-labelledby={headingId}
        className="page-shell-main"
        style={{ display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0 }}
      >
        <VisuallyHidden component="h1" id={headingId}>{viewHeading}</VisuallyHidden>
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
      </Box>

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

      <StatusBar items={statusItems} onShowTour={tour.start} />
      {tour.element}

      {undoNotice ? (
        <UndoToast {...undoNotice} onDismiss={onDismissUndo} />
      ) : null}
    </Box>
  );
}
