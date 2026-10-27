import { describe, expect, it } from 'vitest';
import type { MCPInfo } from '../api/types';
import { mcpBindingLabel, mcpStatus } from './mcpStatus';

const info: MCPInfo = {
  enabled: true,
  available: false,
  endpoint: 'http://127.0.0.1:8080/mcp',
  transport: 'streamable-http',
  local_only: true,
  authentication: 'none',
  server_name: 'thor-lens',
  version: '1',
  tool_count: 0,
  resource_count: 0,
  active_case: '',
};

describe('mcpStatus', () => {
  it.each([
    { name: 'a disabled service', mcp: { enabled: false, available: true }, label: 'Disabled' },
    { name: 'a failed activation', mcp: { available: true, status_reason: 'activation_failed' }, label: 'Activation failed' },
    { name: 'a deactivation', mcp: { available: true, status_reason: 'deactivated' }, label: 'Deactivated' },
    { name: 'an available endpoint', mcp: { available: true, status_reason: 'waiting_for_first_batch' }, label: 'Ready' },
  ] as Array<{ name: string; mcp: Partial<MCPInfo>; label: string }>)('lets $name decide first', ({ mcp, label }) => {
    expect(mcpStatus({ ...info, ...mcp }, 'case-a').label).toBe(label);
  });

  it('needs a case name that is not blank to ask for a connection check', () => {
    expect(mcpStatus({ ...info, active_case: '  ' }, ' ').label).toBe('Waiting for service case');
    expect(mcpStatus({ ...info, active_case: '  ' }, 'case-a').label).toBe('Check connection');
    expect(mcpStatus({ ...info, active_case: 'case-a' }).label).toBe('Check connection');
  });
});

describe('mcpBindingLabel', () => {
  it('pauses only a receiver binding', () => {
    expect(mcpBindingLabel({ ...info, binding_mode: 'receiver', status_reason: 'deactivated' }))
      .toBe('Receiver following paused');
    expect(mcpBindingLabel({ ...info, binding_mode: 'manual', status_reason: 'deactivated' }))
      .toBe('Manual service case');
    expect(mcpBindingLabel(undefined)).toBe('Active service case');
  });
});
