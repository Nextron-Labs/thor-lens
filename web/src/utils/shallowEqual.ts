// Compares two flat objects key by key. Polled responses are fresh objects even
// when nothing changed; keeping the previous object in that case lets React skip
// the re-render. Nested values compare by identity, so a response with nested
// objects is never treated as unchanged by mistake.
export function shallowEqual<T extends object>(
  left: T | null | undefined,
  right: T | null | undefined,
): boolean {
  if (Object.is(left, right)) return true;
  if (!left || !right) return false;
  const leftRecord = left as Record<string, unknown>;
  const rightRecord = right as Record<string, unknown>;
  const leftKeys = Object.keys(leftRecord);
  if (leftKeys.length !== Object.keys(rightRecord).length) return false;
  return leftKeys.every((key) => (
    Object.prototype.hasOwnProperty.call(rightRecord, key)
    && Object.is(leftRecord[key], rightRecord[key])
  ));
}
