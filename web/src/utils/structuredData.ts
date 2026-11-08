// JSON stored with an event (its subject, reasons and references) as the
// inspector's views read it.

export type StructuredScalar = string | number | boolean | null;
export type StructuredValue = StructuredScalar | StructuredValue[] | StructuredRecord;
export type StructuredRecord = { [key: string]: StructuredValue };

export interface ParsedData {
  value: StructuredValue;
  valid: boolean;
  empty: boolean;
}

// For each field read from a record, the keys it is read from, in order of
// preference.
export type FieldSpec = Readonly<Record<string, readonly string[]>>;

export function isRecord(value: StructuredValue | undefined): value is StructuredRecord {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

export function isScalar(value: StructuredValue): value is StructuredScalar {
  return value === null || typeof value !== 'object';
}

export function parseStructuredData(raw: string | undefined): ParsedData {
  const trimmed = raw?.trim();
  if (!trimmed || trimmed === 'null') {
    return { value: null, valid: true, empty: true };
  }

  try {
    const value = JSON.parse(trimmed) as StructuredValue;
    const empty =
      value === null ||
      (Array.isArray(value) && value.length === 0) ||
      (isRecord(value) && Object.keys(value).length === 0);
    return { value, valid: true, empty };
  } catch {
    return { value: trimmed, valid: false, empty: false };
  }
}

export function humanizeKey(key: string): string {
  return key
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/[_-]+/g, ' ')
    .replace(/\b\w/g, (character) => character.toUpperCase());
}

export function scalarText(value: StructuredScalar): string {
  if (value === null) return 'Not set';
  if (typeof value === 'boolean') return value ? 'True' : 'False';
  return String(value);
}

export function optionalScalar(
  value: StructuredValue | undefined
): StructuredScalar | undefined {
  return value === undefined || !isScalar(value) ? undefined : value;
}

export function firstScalar(
  record: StructuredRecord,
  keys: readonly string[]
): StructuredScalar | undefined {
  for (const key of keys) {
    const value = optionalScalar(record[key]);
    if (value !== undefined && value !== null && value !== '') return value;
  }
  return undefined;
}
