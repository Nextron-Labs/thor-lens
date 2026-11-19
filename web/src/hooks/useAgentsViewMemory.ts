import { createContext, useContext, useEffect, useState } from 'react';

// The Agents view mounts only while it is shown. Its memory lives above the
// view router, so that a visit to another view keeps the open tab of the
// Agents page and an unsaved scenario edit. It is plain mutable data: the
// view reads it when it mounts and writes it as it changes, so a change
// renders nothing above the view. It lasts while the case is open.

// An unsaved edit of a scenario file: the content the editor loaded, with its
// hash for the save (see saveScenario), and the edited content.
export interface ScenarioDraft {
  path: string;
  loadedContent: string;
  loadedHash: string;
  content: string;
}

export interface AgentsViewMemory {
  // The open tab of the Agents page.
  tab: string;
  scenarioDraft: ScenarioDraft | null;
}

function newAgentsViewMemory(): AgentsViewMemory {
  return { tab: 'active', scenarioDraft: null };
}

export const AgentsViewMemoryContext = createContext<AgentsViewMemory | null>(null);

// The memory the view router gives the Agents view. Leaving or reloading the
// page would discard an unsaved scenario edit, so the browser asks first.
export function useAgentsViewMemoryRoot(): AgentsViewMemory {
  const [memory] = useState(newAgentsViewMemory);
  useEffect(() => {
    const warn = (event: BeforeUnloadEvent) => {
      if (memory.scenarioDraft === null) return;
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [memory]);
  return memory;
}

// The memory of the Agents view. Outside the view router, such as in a test
// that renders the page alone, each component has memory of its own.
export function useAgentsViewMemory(): AgentsViewMemory {
  const [own] = useState(newAgentsViewMemory);
  return useContext(AgentsViewMemoryContext) ?? own;
}
