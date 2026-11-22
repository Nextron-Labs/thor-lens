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

// What the views need of the case's muted rules.
export interface MutedReasonsControl {
  reasons: MutedReason[];
  // The case shows THOR's own scores while it keeps the list.
  paused: boolean;
  // The entry of the list that mutes a rule, if one does.
  find: (identity: ReasonIdentity) => MutedReason | undefined;
  mute: (identity: ReasonIdentity) => Promise<void>;
  unmute: (reason: MutedReason) => Promise<void>;
  setPaused: (paused: boolean) => Promise<void>;
  // Opens the list of muted rules and of the rules that reach most.
  openList: () => void;
}

// Null where rules cannot be muted, such as in a component test.
export const MutedReasonsContext = createContext<MutedReasonsControl | null>(null);

export function useMutedReasonsControl(): MutedReasonsControl | null {
  return useContext(MutedReasonsContext);
}
