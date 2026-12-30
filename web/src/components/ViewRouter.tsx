import { memo, useState, type ReactNode } from 'react';
import { Box } from '@mantine/core';
import type { ViewMode } from '../App';
import { AgentsViewMemoryContext, useAgentsViewMemoryRoot } from '../hooks/useAgentsViewMemory';

// A view that stays mounted while another one is shown. Hidden, it keeps its
// scroll positions and component state.
function ViewPane({ shown, children }: { shown: boolean; children: ReactNode }) {
  return (
    <Box style={{ display: shown ? 'flex' : 'none', flexDirection: 'column', flex: 1, minHeight: 0 }}>
      {children}
    </Box>
  );
}

// Renders its children again only while they are shown. Hidden, it keeps
// what it rendered last and skips App's renders until it is shown again.
export const WhileShown = memo(
  function WhileShown({ children }: { shown: boolean; children: ReactNode }) {
    return <>{children}</>;
  },
  (_previous, next) => !next.shown,
);

interface ViewRouterProps {
  view: ViewMode;
  timeline: ReactNode;
  caseView: ReactNode;
  system: ReactNode;
  rules: ReactNode;
  agents: ReactNode;
  operations: ReactNode;
}

// Shows the current case view. Agents and Operations mount only while shown;
// the Agents view keeps its tab and an unsaved scenario edit in memory held
// here.
export function ViewRouter({ view, timeline, caseView, system, rules, agents, operations }: ViewRouterProps) {
  const agentsMemory = useAgentsViewMemoryRoot();
  const timelineShown = view === 'timeline';
  const caseShown = view === 'case';
  const systemShown = view === 'system';
  // The Timeline, the Case view and the System view mount when they are
  // first shown and then stay mounted, so that returning to them finds the
  // rows, cards, scroll positions, filter sections, lane and system where the
  // analyst left them.
  const [timelineMounted, setTimelineMounted] = useState(timelineShown);
  const [caseMounted, setCaseMounted] = useState(false);
  const [systemMounted, setSystemMounted] = useState(false);
  const rulesShown = view === 'rules';
  const [rulesMounted, setRulesMounted] = useState(false);
  if (rulesShown && !rulesMounted) setRulesMounted(true);
  if (timelineShown && !timelineMounted) setTimelineMounted(true);
  if (caseShown && !caseMounted) setCaseMounted(true);
  if (systemShown && !systemMounted) setSystemMounted(true);

  return (
    <>
      {timelineMounted ? (
        <ViewPane shown={timelineShown}>{timeline}</ViewPane>
      ) : null}

      {caseMounted ? (
        <ViewPane shown={caseShown}>{caseView}</ViewPane>
      ) : null}

      {systemMounted ? (
        <ViewPane shown={systemShown}>{system}</ViewPane>
      ) : null}

      {rulesMounted ? (
        <ViewPane shown={rulesShown}>{rules}</ViewPane>
      ) : null}

      <AgentsViewMemoryContext.Provider value={agentsMemory}>
        {view === 'agents' ? agents : null}
      </AgentsViewMemoryContext.Provider>

      {view === 'operations' ? operations : null}
    </>
  );
}
