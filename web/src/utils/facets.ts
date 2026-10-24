// Record roles and time bases are facet values. Placeholders written for
// missing data carry no meaning: a facet made of them alone hides its filters
// and columns. App and FiltersPanel share this check so they always agree.
const NON_MEANINGFUL_FACET_VALUES = new Set([
  '',
  '(empty)',
  '(unknown)',
  'legacy',
  'unknown',
]);

export function hasMeaningfulFacetValue(
  counts: Record<string, number> | null | undefined,
  additionallyIgnoredValue?: string,
): boolean {
  return Object.entries(counts || {}).some(([value, count]) => {
    const normalizedValue = value.trim().toLowerCase();
    return count > 0
      && !NON_MEANINGFUL_FACET_VALUES.has(normalizedValue)
      && normalizedValue !== additionallyIgnoredValue;
  });
}
