import type { MCPInfo, NetworkIngestResponse } from '../api/types';

// THOR Lens runs in two profiles, which the service reports in its app state.
// Each has one color, used wherever the interface says which profile this is:
// the header's edge and badge, the start page, and the documentation's
// diagram (images/profiles.svg).
export type ServiceProfile = 'workstation' | 'service';

export interface ProfilePresentation {
  profile: ServiceProfile;
  label: string;
  // A color of the Mantine theme.
  color: 'forensicBlue' | 'forensicGreen';
  // One sentence for a tooltip or a screen reader.
  description: string;
}

export const PROFILES: Record<ServiceProfile, ProfilePresentation> = {
  workstation: {
    profile: 'workstation',
    label: 'Workstation',
    color: 'forensicBlue',
    description: 'Workstation profile: only this system reaches the web interface and MCP.',
  },
  service: {
    profile: 'service',
    label: 'Service',
    color: 'forensicGreen',
    description: 'Service profile: other systems reach the web interface and MCP over the network.',
  },
};

// profileAccent is the color of a profile as a CSS value, for the edge of a
// header or a card.
export function profileAccent(profile: ServiceProfile): string {
  return `var(--mantine-color-${PROFILES[profile].color}-5)`;
}

// resolveProfile returns the profile the service reports. A service that
// reports none is an earlier version, which says only whether MCP is reached
// on this system alone.
export function resolveProfile(reported: string | undefined, mcp?: MCPInfo): ServiceProfile {
  if (reported === 'service' || reported === 'workstation') return reported;
  return mcp?.local_only === false ? 'service' : 'workstation';
}

export interface ProfileFact {
  label: string;
  value: string;
}

// profileFacts are the three things that differ between the profiles, as
// they are on this service right now.
export function profileFacts(
  profile: ServiceProfile,
  mcp: MCPInfo | undefined,
  ingestion: NetworkIngestResponse | undefined,
): ProfileFact[] {
  const token = mcp?.authentication?.toLowerCase() === 'token';
  const receiver = ingestion?.enabled === true;
  return [
    {
      label: 'Reached from',
      value: profile === 'service' ? 'Other systems on the network' : 'This system only',
    },
    {
      label: 'Sign-in',
      value: token
        ? 'Access token'
        : profile === 'service'
          ? 'None; answers local requests only'
          : 'None',
    },
    {
      label: 'Evidence arrives by',
      value: receiver
        ? profile === 'service' ? 'Network receiver and file import' : 'File import and network receiver'
        : 'File import; the receiver is off',
    },
  ];
}
