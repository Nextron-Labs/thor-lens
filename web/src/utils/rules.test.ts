import { describe, expect, it } from 'vitest';
import type { Rule, RuleImpact } from '../api/types';
import { describeImpact, onlyRuleShare, ruleKinds, ruleScoreText, shownRules } from './rules';

const bands = { alert: 0, warning: 0, notice: 0, info: 0, low: 0 };

function rule(kind: string, name: string, objects: number, extra: Partial<Rule> = {}): Rule {
  return {
    kind, name, objects, rows: objects, hosts: 1, score: 50, score_min: 50, bands,
    only_rule: 0, scored: objects, muted: [], ...extra,
  };
}

const rules = [
  rule('Sigma Rule', 'WinSxS Executable File Creation', 1993, { only_rule: 1991, score: 40, score_min: 40 }),
  rule('YARA Rule', 'SUSP_Curl', 12, { score: 75, score_min: 60 }),
  rule('Sigma Rule', 'Muted one', 3, { muted: [{ id: 1, kind: 'Sigma Rule', name: 'Muted one', created_at: '' }] }),
  rule('Internal Heuristic', 'Rare process start', 12, { score: 75 }),
];

describe('shownRules', () => {
  it('lists the noisiest rule first, then by name', () => {
    expect(shownRules(rules, { text: '', kind: null, mutedOnly: false }, 'objects').map((shown) => shown.name))
      .toEqual(['WinSxS Executable File Creation', 'Rare process start', 'SUSP_Curl', 'Muted one']);
  });

  it('orders by score with the objects breaking ties', () => {
    expect(shownRules(rules, { text: '', kind: null, mutedOnly: false }, 'score').map((shown) => shown.name))
      .toEqual(['Rare process start', 'SUSP_Curl', 'Muted one', 'WinSxS Executable File Creation']);
  });

  it('keeps what the text, the kind and the muted switch keep', () => {
    expect(shownRules(rules, { text: 'curl', kind: null, mutedOnly: false }, 'objects').map((shown) => shown.name))
      .toEqual(['SUSP_Curl']);
    expect(shownRules(rules, { text: 'heuristic', kind: null, mutedOnly: false }, 'objects').map((shown) => shown.name))
      .toEqual(['Rare process start']);
    expect(shownRules(rules, { text: '', kind: 'Sigma Rule', mutedOnly: false }, 'name').map((shown) => shown.name))
      .toEqual(['Muted one', 'WinSxS Executable File Creation']);
    expect(shownRules(rules, { text: '', kind: null, mutedOnly: true }, 'objects').map((shown) => shown.name))
      .toEqual(['Muted one']);
  });
});

describe('ruleKinds', () => {
  it('counts the rules of each kind, the most first', () => {
    expect(ruleKinds(rules)).toEqual([
      { kind: 'Sigma Rule', rules: 2 },
      { kind: 'Internal Heuristic', rules: 1 },
      { kind: 'YARA Rule', rules: 1 },
    ]);
  });
});

describe('describeImpact', () => {
  const impact = (extra: Partial<RuleImpact>): RuleImpact => ({
    objects: 0, loses: bands, keep_other: 0, keep_unexplained: 0, lowered: 0, unscored: 0, ...extra,
  });

  it('says how many objects lose their score and why others keep one', () => {
    const text = describeImpact(impact({
      objects: 1995, loses: { ...bands, notice: 1991, info: 2 }, keep_other: 2, lowered: 2,
    }), 'in the case');
    expect(text.summary).toBe('1,993 objects in the case would lose their score. '
      + '2 objects keep a score: 2 because another rule matched them. 2 of them get a lower one.');
    expect(text.warning).toBeNull();
  });

  it('warns when Alerts or Warnings would lose their score', () => {
    const text = describeImpact(impact({ objects: 23, loses: { ...bands, warning: 18 }, keep_other: 5 }), 'on rune');
    expect(text.summary).toMatch(/^18 objects on rune would lose their score\./);
    expect(text.warning).toBe('18 Warnings would lose their score. Look at them in Objects before you mute the rule.');
  });

  it('names objects whose score does not come from their reasons', () => {
    const text = describeImpact(impact({ objects: 1, keep_unexplained: 1 }), 'in the case');
    expect(text.summary).toBe('No object in the case would lose its score. '
      + '1 object keeps a score: 1 because its score comes from more than its reasons.');
  });
});

describe('ruleScoreText and onlyRuleShare', () => {
  it('shows one score or the range', () => {
    expect(ruleScoreText({ score: 75, score_min: 60 })).toBe('60–75');
    expect(ruleScoreText({ score: 40, score_min: 40 })).toBe('40');
  });

  it('gives the share of objects the rule alone matched', () => {
    expect(onlyRuleShare({ objects: 1993, only_rule: 1991 })).toBe(100);
    expect(onlyRuleShare({ objects: 0, only_rule: 0 })).toBeNull();
  });
});
