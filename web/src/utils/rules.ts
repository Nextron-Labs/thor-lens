import type { MutedReason, Rule, RuleBands, RuleImpact, RuleRef } from '../api/types';
import { formatCount } from './format';
import { reasonKey } from './mutedReasons';

// The orders of the list of rules in the Rules view. Objects first: the
// noisiest rule at the top.
export type RuleOrder = 'objects' | 'score' | 'only' | 'name';

export const RULE_ORDERS: Array<{ value: RuleOrder; label: string }> = [
  { value: 'objects', label: 'Most objects' },
  { value: 'score', label: 'Highest score' },
  { value: 'only', label: 'Most objects it alone matched' },
  { value: 'name', label: 'Name' },
];

// What narrows the list of rules: a text in the name or the kind, a kind, and
// whether only muted rules are kept.
export interface RuleFilter {
  text: string;
  kind: string | null;
  mutedOnly: boolean;
}

export function sameRule(left: RuleRef | null | undefined, right: RuleRef | null | undefined): boolean {
  return Boolean(left && right && left.kind === right.kind && left.name === right.name);
}

// A rule is muted when the list holds an entry for it: in the whole case or
// on a host.
export function isMuted(rule: Pick<Rule, 'muted'>): boolean {
  return rule.muted.length > 0;
}

// The entry that mutes a rule in the whole case, if one does.
export function caseWideEntry(muted: readonly MutedReason[]): MutedReason | undefined {
  return muted.find((entry) => !entry.host);
}

// The kinds of the rules, the one with most rules first.
export function ruleKinds(rules: readonly Rule[]): Array<{ kind: string; rules: number }> {
  const counts = new Map<string, number>();
  for (const rule of rules) counts.set(rule.kind, (counts.get(rule.kind) ?? 0) + 1);
  return [...counts.entries()]
    .map(([kind, count]) => ({ kind, rules: count }))
    .sort((left, right) => right.rules - left.rules || left.kind.localeCompare(right.kind));
}

const byName = (left: Rule, right: Rule) => left.name.localeCompare(right.name) || left.kind.localeCompare(right.kind);

// The rules the filter keeps, in the order asked for. The server lists the
// rules with most objects first; the other orders break ties by objects.
export function shownRules(rules: readonly Rule[], filter: RuleFilter, order: RuleOrder): Rule[] {
  const needle = filter.text.trim().toLowerCase();
  const kept = rules.filter((rule) => (!filter.kind || rule.kind === filter.kind)
    && (!filter.mutedOnly || isMuted(rule))
    && (!needle || rule.name.toLowerCase().includes(needle) || rule.kind.toLowerCase().includes(needle)));
  const compare: Record<RuleOrder, (left: Rule, right: Rule) => number> = {
    objects: (left, right) => right.objects - left.objects || byName(left, right),
    score: (left, right) => right.score - left.score || right.objects - left.objects || byName(left, right),
    only: (left, right) => right.only_rule - left.only_rule || right.objects - left.objects || byName(left, right),
    name: byName,
  };
  return [...kept].sort(compare[order]);
}

// The key of a rule for React and for maps.
export function ruleKey(rule: RuleRef): string {
  return reasonKey(rule);
}

// The score bands of a rule's objects, the highest first, with the score a
// band starts at (for its colour) and its name.
export const BANDS: Array<{ key: keyof RuleBands; label: string; score: number }> = [
  { key: 'alert', label: 'Alerts', score: 81 },
  { key: 'warning', label: 'Warnings', score: 60 },
  { key: 'notice', label: 'Notices', score: 40 },
  { key: 'info', label: 'Info', score: 21 },
  { key: 'low', label: 'Low', score: 0 },
];

function plural(count: number, one: string, many: string): string {
  return `${formatCount(count)} ${count === 1 ? one : many}`;
}

// What muting a rule would do, in sentences: how many objects lose their
// score, how many keep one and why, and which lose a high one.
export interface ImpactText {
  // One sentence: "1,993 objects lose their score. 2 keep one: …".
  summary: string;
  // Set when objects with an Alert or Warning would lose their score.
  warning: string | null;
}

export function describeImpact(impact: RuleImpact, where: string): ImpactText {
  const loses = BANDS.reduce((sum, band) => sum + impact.loses[band.key], 0);
  const keeps = impact.keep_other + impact.keep_unexplained;
  const parts: string[] = [];
  if (loses > 0) {
    parts.push(`${plural(loses, 'object', 'objects')} ${where} would lose ${loses === 1 ? 'its' : 'their'} score.`);
  } else {
    parts.push(`No object ${where} would lose its score.`);
  }
  if (keeps > 0) {
    const reasons: string[] = [];
    if (impact.keep_other > 0) reasons.push(`${formatCount(impact.keep_other)} because another rule matched ${impact.keep_other === 1 ? 'it' : 'them'}`);
    if (impact.keep_unexplained > 0) {
      reasons.push(`${formatCount(impact.keep_unexplained)} because ${impact.keep_unexplained === 1 ? 'its' : 'their'} score comes from more than ${impact.keep_unexplained === 1 ? 'its' : 'their'} reasons`);
    }
    parts.push(`${plural(keeps, 'object keeps', 'objects keep')} a score: ${reasons.join(', ')}.`);
    if (impact.lowered > 0) parts.push(`${plural(impact.lowered, 'of them gets', 'of them get')} a lower one.`);
  }
  if (impact.unscored > 0) {
    parts.push(`${plural(impact.unscored, 'object has', 'objects have')} no score already.`);
  }
  const high = [
    impact.loses.alert > 0 ? plural(impact.loses.alert, 'Alert', 'Alerts') : '',
    impact.loses.warning > 0 ? plural(impact.loses.warning, 'Warning', 'Warnings') : '',
  ].filter(Boolean);
  return {
    summary: parts.join(' '),
    warning: high.length > 0
      ? `${high.join(' and ')} would lose ${impact.loses.alert + impact.loses.warning === 1 ? 'its' : 'their'} score. `
        + 'Look at them in Objects before you mute the rule.'
      : null,
  };
}

// A rule's own score: one number, or the range where its objects differ.
export function ruleScoreText(rule: Pick<Rule, 'score' | 'score_min'>): string {
  const high = Math.round(rule.score);
  const low = Math.round(rule.score_min);
  return low && low !== high ? `${low}–${high}` : String(high);
}

// The share of a rule's objects that no other rule matched, as a whole
// percentage; null for a rule without objects.
export function onlyRuleShare(rule: Pick<Rule, 'objects' | 'only_rule'>): number | null {
  if (rule.objects <= 0) return null;
  return Math.round((rule.only_rule / rule.objects) * 100);
}
