import type { MCPInfo } from '../api/types';

// Where an AI client reaches MCP, as the Connect AI panel and the Operations
// overview show it.

const LOOPBACK_HOSTS = new Set(['127.0.0.1', '::1', 'localhost']);

export function isLoopbackHost(hostname: string): boolean {
  return LOOPBACK_HOSTS.has(hostname.trim().replace(/^\[|\]$/g, '').toLowerCase());
}

// The service reports the endpoint on its own system. Where it is reachable
// from others and this page was opened under such a name, that name replaces
// the loopback host: it is an address that reaches the service.
export function endpointURL(endpoint: string | undefined, reachableFromNetwork: boolean): string {
  const fallback = `${window.location.origin}/mcp`;
  if (!endpoint?.trim()) return fallback;
  try {
    const url = new URL(endpoint, window.location.origin);
    if (reachableFromNetwork && isLoopbackHost(url.hostname) && !isLoopbackHost(window.location.hostname)) {
      url.hostname = window.location.hostname;
    }
    return url.toString().replace(/\/$/, '');
  } catch {
    return fallback;
  }
}

export interface MCPConnection {
  endpoint: string;
  // Only clients on the service's own system reach the endpoint.
  localOnly: boolean;
  needsToken: boolean;
  // The endpoint names this system itself although other systems may
  // connect: a client elsewhere needs this system's name in its place.
  loopbackForRemote: boolean;
}

export function mcpConnection(info: MCPInfo | undefined): MCPConnection {
  const reported = endpointURL(info?.endpoint, false);
  const hostIsLoopback = (value: string) => {
    try {
      return isLoopbackHost(new URL(value).hostname);
    } catch {
      return true;
    }
  };
  const localOnly = info?.local_only ?? hostIsLoopback(reported);
  const endpoint = endpointURL(info?.endpoint, !localOnly);
  return {
    endpoint,
    localOnly,
    needsToken: info?.authentication?.toLowerCase() === 'token',
    loopbackForRemote: !localOnly && hostIsLoopback(endpoint),
  };
}

export function displayTransport(value: string | undefined): string {
  if (!value) return 'Streamable HTTP';
  const label = value
    .replace(/[-_]/g, ' ')
    .replace(/\b\w/g, (character) => character.toUpperCase());
  return label.replace(/\bHttp\b/g, 'HTTP');
}
