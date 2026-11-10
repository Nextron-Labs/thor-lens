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

// What Overview reads from a subject, in the order it shows them. THOR's own
// records use the lower-case keys, and Windows event log entries the others
// (Security 4688 and 4624, Sysmon 1 and 11).
const KEY_SUBJECT_FIELDS = {
  command_line: ['command', 'CommandLine', 'launch_string'],
  parent: ['ParentCommandLine', 'ParentImage', 'ParentProcessName'],
  user: ['owner', 'user', 'User', 'SubjectUserName', 'TargetUserName'],
  path: ['path', 'NewProcessName', 'Image', 'TargetFilename'],
} as const satisfies FieldSpec;
const PARENT_INFO_FIELDS = { parent: ['command', 'exe'] } as const satisfies FieldSpec;
// The strongest hash first. Sysmon writes all of them in one string.
const HASH_FIELDS = {
  sha256: ['sha256'],
  sha1: ['sha1'],
  md5: ['md5'],
  hashes: ['Hashes'],
} as const satisfies FieldSpec;

// The subject fields an analyst reads first, by the keys a field grid shows: of
// a process the command line, parent, user and image, and of a file its path
// and hash. The subject's own fields come before those of its entry and image.
export function keySubjectFields(raw: string | undefined): Array<[string, StructuredScalar]> {
  const parsed = parseStructuredData(raw);
  if (!parsed.valid || !isRecord(parsed.value)) return [];

  const subject = parsed.value;
  const nested = (value: StructuredValue | undefined) => (isRecord(value) ? value : {});
  // Windows writes "-" for a field without a value.
  const entry = Object.fromEntries(
    Object.entries(nested(subject.entry)).filter(([, value]) => value !== '-'),
  );
  const image = nested(subject.image);
  const file = nested(subject.file);
  const first = (keys: readonly string[], sources: StructuredRecord[] = [subject, entry, image, file]) => {
    for (const source of sources) {
      const value = firstScalar(source, keys);
      if (value !== undefined) return value;
    }
    return undefined;
  };

  const fields: Array<[string, StructuredScalar | undefined]> = [
    ['command_line', first(KEY_SUBJECT_FIELDS.command_line)],
    [
      'parent',
      first(KEY_SUBJECT_FIELDS.parent)
        ?? first(PARENT_INFO_FIELDS.parent, [nested(subject.parent_info)]),
    ],
    ['user', first(KEY_SUBJECT_FIELDS.user)],
    ['path', first(KEY_SUBJECT_FIELDS.path)],
  ];
  const hashSources = [subject.hashes, image.hashes, file.hashes, subject, entry].filter(isRecord);
  for (const source of hashSources) {
    const hash = Object.entries(HASH_FIELDS)
      .map(([name, keys]): [string, StructuredScalar | undefined] => [name, firstScalar(source, keys)])
      .find(([, value]) => value !== undefined);
    if (hash) {
      fields.push(hash);
      break;
    }
  }
  return fields.filter((field): field is [string, StructuredScalar] => field[1] !== undefined);
}

// The same fields as Overview's Copy text.
export function keySubjectFieldLines(raw: string | undefined): string[] {
  return keySubjectFields(raw).map(([key, value]) => `${humanizeKey(key)}: ${scalarText(value)}`);
}
