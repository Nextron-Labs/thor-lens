import type { MCPInfo } from '../api/types';
import { formatCount } from './format';

// MCP's status, case binding and activity as the setup page's Connect AI
// tab, the Connect AI panel, the Operations view and the Receiver panel name
// them, so the screens cannot disagree about one state.

export interface MCPStatusPresentation {
  label: string;
  color: string;
}

/**
 * The MCP status badge. `activeCaseName` is the service case the page knows
 * to be active: MCP that serves no case while one is active needs its
 * connection checked.
 */
export function mcpStatus(
  info: MCPInfo | undefined,
  activeCaseName?: string,
): MCPStatusPresentation {
  if (!info) return { label: 'Status unknown', color: 'gray' };
  if (info.enabled === false) return { label: 'Disabled', color: 'gray' };
  if (info.status_reason === 'activation_failed') return { label: 'Activation failed', color: 'red' };
  if (info.status_reason === 'deactivated') return { label: 'Deactivated', color: 'orange' };
  if (info.available) return { label: 'Ready', color: 'green' };
  if (info.active_case?.trim() || activeCaseName?.trim()) {
    return { label: 'Check connection', color: 'orange' };
  }
  if (info.status_reason === 'waiting_for_first_batch') {
    return { label: 'Waiting for receiver data', color: 'blue' };
  }
  return { label: 'Waiting for service case', color: 'gray' };
}

/** How MCP chooses the case it serves. */
export function mcpBindingLabel(info: MCPInfo | undefined): string {
  if (info?.binding_mode === 'receiver') {
    return info.status_reason === 'deactivated' ? 'Receiver following paused' : 'Follows receiver';
  }
  if (info?.binding_mode === 'manual') return 'Manual service case';
  return 'Active service case';
}

/**
 * "2 active MCP requests · 1 running AI worker", or '' when the server reports
 * neither count.
 */
export function mcpActivity(info: MCPInfo | undefined): string {
  if (!info || (info.active_requests === undefined && info.active_agent_runs === undefined)) return '';
  const requests = info.active_requests ?? 0;
  const workers = info.active_agent_runs ?? 0;
  return `${formatCount(requests)} active MCP ${requests === 1 ? 'request' : 'requests'}`
    + ` · ${formatCount(workers)} running AI ${workers === 1 ? 'worker' : 'workers'}`;
}
