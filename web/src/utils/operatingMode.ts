import type { MCPInfo, NetworkIngestResponse } from '../api/types';

// THOR Lens runs in two modes, which the service reports in its app state.
// Each has one color, used wherever the interface says which mode this is:
// the header's edge and badge, the start page, and the documentation's
// diagram (images/modes.svg).
export type OperatingMode = 'workstation' | 'service';

export interface ModePresentation {
  mode: OperatingMode;
  label: string;
  // A color of the Mantine theme.
  color: 'forensicBlue' | 'forensicGreen';
  // One sentence for a tooltip or a screen reader.
  description: string;
}

export const OPERATING_MODES: Record<OperatingMode, ModePresentation> = {
  workstation: {
    mode: 'workstation',
    label: 'Workstation',
    color: 'forensicBlue',
    description: 'Workstation mode: works on imported THOR logs; only this system reaches the web interface and MCP.',
  },
  service: {
    mode: 'service',
    label: 'Service',
    color: 'forensicGreen',
    description: 'Service mode: receives THOR scans over the network, or other systems reach the web interface and MCP.',
  },
};

// modeAccent is the color of a mode as a CSS value, for the edge of a
// header or a card.
export function modeAccent(mode: OperatingMode): string {
  return `var(--mantine-color-${OPERATING_MODES[mode].color}-5)`;
}

// resolveOperatingMode returns the mode the service reports. A service that
// reports none is an earlier version, which says only whether MCP is reached
// on this system alone.
export function resolveOperatingMode(reported: string | undefined, mcp?: MCPInfo): OperatingMode {
  if (reported === 'service' || reported === 'workstation') return reported;
  return mcp?.local_only === false ? 'service' : 'workstation';
}

export interface ModeFact {
  label: string;
  value: string;
}

// modeFacts are the three things that differ between the modes, as
// they are on this service right now.
export function modeFacts(
  mode: OperatingMode,
  mcp: MCPInfo | undefined,
  ingestion: NetworkIngestResponse | undefined,
): ModeFact[] {
  const token = mcp?.authentication?.toLowerCase() === 'token';
  const receiver = ingestion?.enabled === true;
  // A service that only receives scans keeps its web interface and MCP on
  // its own system.
  const reachedFromNetwork = mode === 'service' && mcp?.local_only !== true;
  return [
    {
      label: 'Web interface and MCP reached from',
      value: reachedFromNetwork ? 'Other systems on the network' : 'This system only',
    },
    {
      label: 'Sign-in',
      value: token
        ? 'Access token'
        : reachedFromNetwork
          ? 'None; answers local requests only'
          : 'None',
    },
    {
      label: 'Evidence arrives by',
      value: mode === 'service'
        ? receiver ? 'Network receiver and file import' : 'File import; the receiver is off'
        // A workstation imports files. Only an earlier version, which called
        // every local service a workstation, can report a receiver here.
        : receiver ? 'File import and network receiver' : 'File import',
    },
  ];
}
