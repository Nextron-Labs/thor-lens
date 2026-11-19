import { describe, expect, it } from 'vitest';
import type { MCPInfo, NetworkIngestResponse } from '../api/types';
import { OPERATING_MODES, modeAccent, modeFacts, resolveOperatingMode } from './operatingMode';

const mcp = (overrides: Partial<MCPInfo>): MCPInfo => ({
  enabled: true,
  available: false,
  endpoint: 'http://127.0.0.1:8080/mcp',
  transport: 'streamable_http',
  local_only: true,
  authentication: 'none',
  server_name: 'thor-lens',
  version: '0.7',
  tool_count: 49,
  resource_count: 1,
  active_case: '',
  ...overrides,
});
const receiver = (enabled: boolean): NetworkIngestResponse => ({ enabled });

describe('resolveOperatingMode', () => {
  it('takes the mode the service reports', () => {
    expect(resolveOperatingMode('service', mcp({ local_only: true }))).toBe('service');
    expect(resolveOperatingMode('workstation', mcp({ local_only: false }))).toBe('workstation');
  });

  it('reads an earlier service, which reports none, from where MCP is reached', () => {
    expect(resolveOperatingMode(undefined, mcp({ local_only: false }))).toBe('service');
    expect(resolveOperatingMode(undefined, mcp({ local_only: true }))).toBe('workstation');
    expect(resolveOperatingMode('something else', undefined)).toBe('workstation');
  });
});

describe('mode colors', () => {
  it('gives each mode a color of its own', () => {
    expect(OPERATING_MODES.workstation.color).toBe('forensicBlue');
    expect(OPERATING_MODES.service.color).toBe('forensicGreen');
    expect(modeAccent('workstation')).toBe('var(--mantine-color-forensicBlue-5)');
    expect(modeAccent('service')).toBe('var(--mantine-color-forensicGreen-5)');
  });
});

describe('modeFacts', () => {
  const values = (...args: Parameters<typeof modeFacts>) => modeFacts(...args).map((fact) => fact.value);

  it('describes a workstation', () => {
    expect(values('workstation', mcp({}), receiver(false))).toEqual([
      'This system only',
      'None',
      'File import',
    ]);
    // Only an earlier version reports a receiver on a workstation.
    expect(values('workstation', mcp({}), receiver(true))[2]).toBe('File import and network receiver');
  });

  it('describes a service that only receives scans', () => {
    expect(values('service', mcp({ local_only: true }), receiver(true))).toEqual([
      'This system only',
      'None',
      'Network receiver and file import',
    ]);
  });

  it('describes a service with its access token and receiver', () => {
    expect(values('service', mcp({ local_only: false, authentication: 'token' }), receiver(true))).toEqual([
      'Other systems on the network',
      'Access token',
      'Network receiver and file import',
    ]);
  });

  it('says what a service without a token still answers', () => {
    expect(values('service', mcp({ local_only: false }), receiver(false))).toEqual([
      'Other systems on the network',
      'None; answers local requests only',
      'File import; the receiver is off',
    ]);
  });

  it('names a token on a workstation that was given one', () => {
    expect(values('workstation', mcp({ authentication: 'token' }), undefined)[1]).toBe('Access token');
  });
});
