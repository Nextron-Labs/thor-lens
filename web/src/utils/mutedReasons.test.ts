import { describe, expect, it } from 'vitest';
import { reasonIdentity, reasonKey } from './mutedReasons';

describe('reasonIdentity', () => {
  it('names a rule by its kind and its rule name', () => {
    expect(reasonIdentity({
      summary: 'Sigma rule matched',
      signature: { kind: ' Sigma Rule ', rule_name: ' WinSxS Executable File Creation ', score: 50 },
    })).toEqual({ kind: 'Sigma Rule', name: 'WinSxS Executable File Creation' });
  });

  it('names a heuristic, which has no rule name, by its summary', () => {
    expect(reasonIdentity({
      summary: 'PE-Sieve found process with implanted section',
      signature: { kind: 'Internal Heuristic', score: 70 },
    })).toEqual({ kind: 'Internal Heuristic', name: 'PE-Sieve found process with implanted section' });
  });

  it('has none for what gives no score or has no name', () => {
    expect(reasonIdentity({ summary: 'Filter matched', signature: { kind: 'Filter', rule_name: 'Known Good', score: -40 } })).toBeNull();
    expect(reasonIdentity({ summary: 'No score', signature: { kind: 'YARA Rule', rule_name: 'X' } })).toBeNull();
    expect(reasonIdentity({ signature: { kind: 'YARA Rule', score: 70 } })).toBeNull();
    expect(reasonIdentity('a line of text')).toBeNull();
    expect(reasonIdentity(null)).toBeNull();
  });

  it('keeps the same name of another kind apart', () => {
    expect(reasonKey({ kind: 'Sigma Rule', name: 'Noisy' })).not.toBe(reasonKey({ kind: 'YARA Rule', name: 'Noisy' }));
    // As the server builds it: kind, a unit separator, name.
    expect(reasonKey({ kind: 'Sigma Rule', name: 'Noisy' })).toBe('Sigma Rule\u001fNoisy');
  });
});
