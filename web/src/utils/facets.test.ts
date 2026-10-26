import { describe, expect, it } from 'vitest';
import { hasMeaningfulFacetValue } from './facets';

describe('hasMeaningfulFacetValue', () => {
  it.each<[string, Record<string, number> | undefined]>([
    ['no counts', undefined],
    ['empty counts', {}],
    ['zero and negative counts', { assessment: 0, message: -1 }],
    ['placeholders', { '': 3, '(empty)': 2, '(unknown)': 1, legacy: 4, unknown: 5 }],
    ['placeholders in another spelling', { ' Unknown ': 2, LEGACY: 1, ' (EMPTY) ': 1, '   ': 1 }],
    // Unparsed input lines: a legacy audit trail has no other record role.
    ['the diagnostic role', { diagnostic: 2, legacy: 3 }],
    ['the diagnostic role in another spelling', { ' Diagnostic ': 1 }],
  ])('is false for %s', (_, counts) => {
    expect(hasMeaningfulFacetValue(counts)).toBe(false);
  });

  it.each<[string, Record<string, number>]>([
    ['a value with a count', { assessment: 1 }],
    ['a value next to placeholders', { unknown: 9, message: 1 }],
    ['a value next to the diagnostic role', { diagnostic: 2, assessment: 1 }],
    ['a value in another spelling', { ' Assessment ': 1 }],
  ])('is true for %s', (_, counts) => {
    expect(hasMeaningfulFacetValue(counts)).toBe(true);
  });

  it('ignores the additional value after trimming and lower-casing', () => {
    expect(hasMeaningfulFacetValue({ none: 4 }, 'none')).toBe(false);
    expect(hasMeaningfulFacetValue({ ' NONE ': 4 }, 'none')).toBe(false);
    expect(hasMeaningfulFacetValue({ none: 4, modified: 1 }, 'none')).toBe(true);
    expect(hasMeaningfulFacetValue({ none: 4 })).toBe(true);
  });
});
