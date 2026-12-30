import { createContext, useContext } from 'react';
import type { MutedReason } from '../api/types';

// A rule or heuristic is identified by its kind and its name: the name of
// the rule, or the summary of a reason that has no rule, such as an internal
// heuristic. The server builds the same key from a stored reason
// (storage.ReasonKey).
export interface ReasonIdentity {
  kind: string;
  name: string;
}

export function reasonKey({ kind, name }: ReasonIdentity): string {
  return `${kind}\u001f${name}`;
}

function text(value: unknown): string {
  return typeof value === 'string' ? value.trim() : '';
}

// The identity of one reason of an event, or null for one that cannot be
// muted: without a name, or without a score that counts.
export function reasonIdentity(reason: unknown): ReasonIdentity | null {
  if (typeof reason !== 'object' || reason === null) return null;
  const { summary, signature } = reason as { summary?: unknown; signature?: unknown };
  const { kind, rule_name: ruleName, score } = (typeof signature === 'object' && signature !== null ? signature : {}) as {
    kind?: unknown;
    rule_name?: unknown;
    score?: unknown;
  };
  const name = text(ruleName) || text(summary);
  if (!name || !(Number(score) > 0)) return null;
  return { kind: text(kind), name };
}

// A host as the server compares hosts (storage.HostKey): a rule muted on
// "WS-01" is muted on "ws-01 ".
export function hostKey(host: string | null | undefined): string {
  return (host ?? '').trim().toLowerCase();
}

// The entry of the list that mutes a rule on host: the one of the whole
// case, else the one of that host. Without host, the one of the whole case.
export function findMutedReason(
  reasons: readonly MutedReason[],
  identity: ReasonIdentity,
  host?: string | null,
): MutedReason | undefined {
  const key = reasonKey(identity);
  const own = hostKey(host);
  let onHost: MutedReason | undefined;
  for (const reason of reasons) {
    if (reasonKey(reason) !== key) continue;
    if (!reason.host) return reason;
    if (own && hostKey(reason.host) === own) onHost = reason;
  }
  return onHost;
}

// The hosts a case names, each once, as its log first names it.
export function distinctHosts(hosts: readonly string[] | null | undefined): string[] {
  const seen = new Map<string, string>();
  for (const host of hosts ?? []) {
    const key = hostKey(host);
    if (key && !seen.has(key)) seen.set(key, host.trim());
  }
  return [...seen.values()];
}

// What the views need of the case's muted rules.
export interface MutedReasonsControl {
  reasons: MutedReason[];
  // The case shows THOR's own scores while it keeps the list.
  paused: boolean;
  // The hosts of the case: with more than one, a rule can be muted on one.
  hosts: string[];
  // The entry of the list that mutes a rule on host (see findMutedReason).
  find: (identity: ReasonIdentity, host?: string | null) => MutedReason | undefined;
  // Mutes a rule in the whole case, or with host on that host alone.
  mute: (identity: ReasonIdentity, host?: string) => Promise<void>;
  unmute: (reason: MutedReason) => Promise<void>;
  setPaused: (paused: boolean) => Promise<void>;
  // Opens the list of muted rules and of the rules that reach most.
  openList: () => void;
  // Shows a rule in the Rules view, where there is one.
  showRule?: (identity: ReasonIdentity) => void;
}

// Null where rules cannot be muted, such as in a component test.
export const MutedReasonsContext = createContext<MutedReasonsControl | null>(null);

export function useMutedReasonsControl(): MutedReasonsControl | null {
  return useContext(MutedReasonsContext);
}
