import { memo, useEffect, useMemo, useRef, useState } from 'react';
import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Group,
  Loader,
  Menu,
  Stack,
  Text,
  ThemeIcon,
  Tooltip,
  UnstyledButton,
} from '@mantine/core';
import {
  IconAlertTriangle,
  IconArrowRight,
  IconCheck,
  IconChevronDown,
  IconChevronRight,
  IconCopy,
  IconExternalLink,
  IconFingerprint,
  IconInfoCircle,
  IconListDetails,
  IconLink,
  IconVolumeOff,
  IconZoomCode,
} from '@tabler/icons-react';
import type { ReferenceTargetMatch } from '../api/types';
import { useReferenceResolution } from '../hooks/useReferenceResolution';
import { reasonIdentity, useMutedReasonsControl, type ReasonIdentity } from '../utils/mutedReasons';
import { tourAnchor } from '../tour/tours';
import { getComparisonHostnameColor, getObjectTypeColor } from '../theme';
import { formatEventTime, formatUtcDateTime, getEventTimeState } from '../utils/eventTime';
import {
  firstScalar,
  humanizeKey,
  isRecord,
  isScalar,
  keySubjectFields,
  optionalScalar,
  parseStructuredData,
  scalarText,
  type FieldSpec,
  type ParsedData,
  type StructuredRecord,
  type StructuredScalar,
  type StructuredValue,
} from '../utils/structuredData';
import {
  getThorLevelBand,
  getThorScoreBand,
  getThorScoreColor,
  getThorScoreLabel,
  scoreBandColor,
} from '../utils/thorScore';
import { timeKindLabel } from '../utils/timeKind';

const URL_PATTERN = /^https?:\/\//i;
// What the cards read from a record: for each field a card shows, the keys
// it is read from, in order of preference. pickFields leaves the record's
// other scalars to the card's remainder grid.
const REASON_FIELDS = {
  summary: ['summary', 'name', 'message'],
  score: ['score'],
  // Where a reason keeps the kind and origin its signature does not have.
  kind: ['sigclass'],
  origin: ['sigtype'],
  signature: ['signature'],
  matched: ['matched'],
  // THOR's record type, always "reason": not shown.
  type: ['type'],
} as const satisfies FieldSpec;
const SIGNATURE_FIELDS = {
  ruleName: ['rule_name', 'rulename'],
  description: ['description'],
  score: ['score'],
  kind: ['kind'],
  origin: ['origin'],
  tags: ['tags'],
  references: ['reference', 'ref'],
} as const satisfies FieldSpec;
const MATCH_FIELDS = {
  data: ['data'],
  context: ['context'],
  field: ['field'],
  offset: ['offset'],
  encoding: ['encoding'],
} as const satisfies FieldSpec;
// THOR writes a match's data and context as {data, encoding} records.
const MATCH_VALUE_KEYS = ['data', 'value', 'match', 'string'] as const;
const MATCH_DATA_FIELDS = {
  value: MATCH_VALUE_KEYS,
  encoding: ['encoding'],
} as const satisfies FieldSpec;
const MATCH_CONTEXT_FIELDS = { value: MATCH_VALUE_KEYS } as const satisfies FieldSpec;
const REFERENCE_FIELDS = {
  target: ['target_id', 'target', 'id'],
  relationName: ['relation_name'],
  relationNames: ['relation_names'],
  relationType: ['relation_type'],
} as const satisfies FieldSpec;
function scalarClass(value: StructuredScalar): string {
  if (value === null) return 'structured-value structured-value--null';
  return `structured-value structured-value--${typeof value}`;
}

function EmptyStructuredState({
  title,
  description,
}: {
  title: string;
  description: string;
}) {
  return (
    <Box className="structured-empty-state">
      <ThemeIcon variant="light" color="gray" size="lg">
        <IconListDetails size={18} />
      </ThemeIcon>
      <Text size="sm" fw={600}>
        {title}
      </Text>
      <Text size="xs" c="dimmed" ta="center">
        {description}
      </Text>
    </Box>
  );
}

function UnstructuredData({ value }: { value: StructuredValue }) {
  return (
    <Stack gap="sm">
      <Alert
        color="forensicYellow"
        variant="light"
        icon={<IconAlertTriangle size={16} />}
        title="This data could not be structured"
      >
        The stored value is not valid JSON, so it is shown as plain text.
      </Alert>
      <Box className="structured-plain-text">
        <ScalarValue value={isScalar(value) ? value : JSON.stringify(value)} />
      </Box>
    </Stack>
  );
}

// A web address in the evidence comes from the scanned host, so it is text
// with a copy control rather than a link one click opens. The pane replaces
// the native context menu, so without the control it could only be copied by
// selecting it.
function EvidenceUrl({ value }: { value: string }) {
  const [status, setStatus] = useState<'copied' | 'failed' | null>(null);
  const timerRef = useRef<number | null>(null);

  useEffect(() => () => {
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
  }, []);

  // navigator.clipboard is undefined outside a secure context (plain HTTP on a
  // non-loopback host); reading writeText from it then throws inside the try block.
  const copy = async () => {
    let copied = true;
    try {
      await navigator.clipboard.writeText(value);
    } catch {
      copied = false;
    }
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    setStatus(copied ? 'copied' : 'failed');
    timerRef.current = window.setTimeout(() => setStatus(null), copied ? 1_800 : 5_000);
  };

  return (
    <span className={`${scalarClass(value)} structured-value--url`}>
      <span>{value}</span>
      <Tooltip label={status === 'copied' ? 'Copied' : status === 'failed' ? 'Copy failed' : 'Copy URL'} withArrow>
        <ActionIcon
          type="button"
          size="xs"
          variant="subtle"
          color={status === 'copied' ? 'forensicGreen' : status === 'failed' ? 'red' : 'gray'}
          aria-label={status === 'copied' ? 'URL copied' : 'Copy URL'}
          onClick={() => void copy()}
        >
          {status === 'copied' ? <IconCheck size={12} /> : <IconCopy size={12} />}
        </ActionIcon>
      </Tooltip>
      <span
        role="status"
        className={`structured-url-status${status === 'failed' ? ' structured-url-status--failed' : ''}`}
      >
        {status === 'copied' ? 'Copied' : status === 'failed' ? 'Copy failed: select the URL to copy it' : ''}
      </span>
    </span>
  );
}

// Only a signature's references are links: the rule's author wrote them.
function ScalarValue({ value, link = false }: { value: StructuredScalar; link?: boolean }) {
  const content = scalarText(value);
  if (typeof value === 'string' && URL_PATTERN.test(value)) {
    if (!link) return <EvidenceUrl value={value} />;
    return (
      <Text
        component="a"
        href={value}
        target="_blank"
        rel="noopener noreferrer"
        className={`${scalarClass(value)} structured-value--link`}
      >
        <span>{content}</span>
        <IconExternalLink size={12} aria-hidden="true" />
      </Text>
    );
  }

  return (
    <Text component="span" className={scalarClass(value)}>
      {content}
    </Text>
  );
}

// An entry's third item, when given, shows on hover over its value.
function FieldGrid({ entries }: { entries: Array<[string, StructuredScalar, string?]> }) {
  if (entries.length === 0) return null;

  const wideFields = entries.map(
    ([, value]) => typeof value === 'string' && value.length > 60
  );
  let pendingHalfWidthIndex: number | null = null;
  for (let index = 0; index < entries.length; index += 1) {
    if (wideFields[index]) {
      if (pendingHalfWidthIndex !== null) {
        wideFields[pendingHalfWidthIndex] = true;
        pendingHalfWidthIndex = null;
      }
      continue;
    }

    pendingHalfWidthIndex =
      pendingHalfWidthIndex === null ? index : null;
  }
  if (pendingHalfWidthIndex !== null) {
    wideFields[pendingHalfWidthIndex] = true;
  }

  return (
    <Box component="dl" className="structured-field-grid">
      {entries.map(([key, value, title], index) => {
        return (
          <Box
            component="div"
            className={`structured-field${wideFields[index] ? ' structured-field--wide' : ''}`}
            key={key}
          >
            <Text component="dt" className="structured-key">
              {humanizeKey(key)}
            </Text>
            <Box component="dd" title={title}>
              <ScalarValue value={value} />
            </Box>
          </Box>
        );
      })}
    </Box>
  );
}

function getFlatRecordColumns(records: StructuredRecord[]): string[] | null {
  if (records.length === 0) return null;

  const columns: string[] = [];
  const seen = new Set<string>();
  for (const record of records) {
    for (const [key, value] of Object.entries(record)) {
      if (!isScalar(value)) return null;
      if (!seen.has(key)) {
        seen.add(key);
        columns.push(key);
      }
    }
  }

  return columns.length > 0 && columns.length <= 6 ? columns : null;
}

function CompactRecordTable({
  records,
  columns,
}: {
  records: StructuredRecord[];
  columns: string[];
}) {
  return (
    <Box className="structured-table-wrap">
      <table className="structured-table">
        <thead>
          <tr>
            {columns.map((column) => (
              <th key={column}>{humanizeKey(column)}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          {records.map((record, rowIndex) => (
            <tr key={rowIndex}>
              {columns.map((column) => {
                const value = optionalScalar(record[column]) ?? null;
                return (
                  <td key={column}>
                    <ScalarValue value={value} />
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </Box>
  );
}

function ScalarList({ values }: { values: StructuredScalar[] }) {
  return (
    <Group gap={6} className="structured-chip-list">
      {values.map((value, index) => (
        <Badge
          key={`${scalarText(value)}-${index}`}
          size="sm"
          variant="light"
          color={
            typeof value === 'number'
              ? 'forensicYellow'
              : typeof value === 'boolean'
                ? 'forensicPurple'
                : 'forensicGreen'
          }
          tt="none"
          className="structured-chip"
        >
          {scalarText(value)}
        </Badge>
      ))}
    </Group>
  );
}

function StructuredObject({
  value,
  label,
  depth = 0,
  bare = false,
}: {
  value: StructuredRecord;
  label?: string;
  depth?: number;
  bare?: boolean;
}) {
  const entries = Object.entries(value);
  const scalarEntries = entries.filter(
    (entry): entry is [string, StructuredScalar] => isScalar(entry[1])
  );
  const nestedEntries = entries.filter(([, entryValue]) => !isScalar(entryValue));

  const content = (
    <Stack gap="xs">
      <FieldGrid entries={scalarEntries} />
      {nestedEntries.map(([key, entryValue]) => (
        <StructuredProperty
          key={key}
          name={key}
          value={entryValue}
          depth={depth + 1}
        />
      ))}
    </Stack>
  );

  if (bare) {
    return <Box>{content}</Box>;
  }

  return (
    <Box component="details" className="structured-section" data-depth={depth}>
      <Box component="summary" className="structured-section-summary">
        <Text component="span" className="structured-section-title">
          {humanizeKey(label ?? 'Details')}
        </Text>
        <Text component="span" size="xs" c="dimmed">
          {entries.length} {entries.length === 1 ? 'field' : 'fields'}
        </Text>
      </Box>
      <Box className="structured-section-body">
        {content}
      </Box>
    </Box>
  );
}

function StructuredProperty({
  name,
  value,
  depth,
}: {
  name: string;
  value: StructuredValue;
  depth: number;
}) {
  if (isScalar(value)) {
    return <FieldGrid entries={[[name, value]]} />;
  }

  if (Array.isArray(value)) {
    const scalarValues = value.filter(isScalar);
    const complexValues = value.filter(
      (entry): entry is StructuredValue[] | StructuredRecord => !isScalar(entry)
    );
    const flatRecords = complexValues.filter(isRecord);
    const flatRecordColumns =
      flatRecords.length === complexValues.length
        ? getFlatRecordColumns(flatRecords)
        : null;

    return (
      <Box component="details" className="structured-section" data-depth={depth}>
        <Box component="summary" className="structured-section-summary">
          <Text component="span" className="structured-section-title">
            {humanizeKey(name)}
          </Text>
          <Text component="span" size="xs" c="dimmed">
            {value.length} {value.length === 1 ? 'item' : 'items'}
          </Text>
        </Box>
        <Box className="structured-section-body">
          <Stack gap="xs">
            {scalarValues.length > 0 ? <ScalarList values={scalarValues} /> : null}
            {flatRecordColumns ? (
              <CompactRecordTable records={flatRecords} columns={flatRecordColumns} />
            ) : (
              complexValues.map((entry, index) =>
                Array.isArray(entry) ? (
                  <StructuredProperty
                    key={index}
                    name={`Item ${index + 1}`}
                    value={entry}
                    depth={depth + 1}
                  />
                ) : (
                  <StructuredObject
                    key={index}
                    value={entry}
                    label={`Item ${index + 1}`}
                    depth={depth + 1}
                  />
                )
              )
            )}
          </Stack>
        </Box>
      </Box>
    );
  }

  return <StructuredObject value={value} label={name} depth={depth} />;
}

function StructuredValueView({ value }: { value: StructuredValue }) {
  if (isScalar(value)) {
    return (
      <Box className="structured-plain-text">
        <ScalarValue value={value} />
      </Box>
    );
  }
  if (Array.isArray(value)) {
    return <StructuredProperty name="Items" value={value} depth={0} />;
  }
  return <StructuredObject value={value} bare />;
}

function ViewHeading({
  icon,
  title,
  count,
}: {
  icon: React.ReactNode;
  title: string;
  count?: number;
}) {
  return (
    <Group className="structured-view-heading" gap="xs" wrap="nowrap">
      <ThemeIcon variant="light" color="forensicBlue" size="md">
        {icon}
      </ThemeIcon>
      <Group gap="xs" style={{ minWidth: 0, flex: 1 }}>
        <Text size="xs" fw={700}>
          {title}
        </Text>
        {count !== undefined ? (
          <Badge size="xs" variant="light" color="forensicBlue">
            {count}
          </Badge>
        ) : null}
      </Group>
    </Group>
  );
}

// The frame of a reason and a reference card: an eyebrow and its badges
// over the card's content, an icon before them, an aside after them, and
// the evidence details below at full width.
function EvidenceCard({
  className,
  accent,
  icon,
  eyebrow,
  badges,
  aside,
  children,
  details,
}: {
  className: string;
  // The colour of the left border.
  accent?: string;
  icon?: React.ReactNode;
  eyebrow: string;
  badges?: React.ReactNode;
  aside?: React.ReactNode;
  children: React.ReactNode;
  details?: React.ReactNode;
}) {
  return (
    <Box className={className} style={accent ? { borderLeftColor: accent } : undefined}>
      <Group justify="space-between" align="flex-start" gap="sm" wrap="nowrap">
        {icon}
        <Box style={{ minWidth: 0, flex: 1 }}>
          <Group gap="xs" mb={5}>
            <Text className="structured-eyebrow">{eyebrow}</Text>
            {badges}
          </Group>
          {children}
        </Box>
        {aside}
      </Group>
      {details !== undefined ? (
        <Stack gap="xs" mt="xs">
          {details}
        </Stack>
      ) : null}
    </Box>
  );
}

// An entry of a reason or reference list that is not a record, shown as it
// is under its number.
function ValueCard({
  className,
  eyebrow,
  value,
}: {
  className: string;
  eyebrow: string;
  value: StructuredValue;
}) {
  return (
    <EvidenceCard className={className} eyebrow={eyebrow}>
      <StructuredValueView value={value} />
    </EvidenceCard>
  );
}

// A collapsed section of a card, under its label.
function EvidenceDetails({
  className,
  label,
  children,
}: {
  className: string;
  label: string;
  children: React.ReactNode;
}) {
  return (
    <Box component="details" className={className}>
      <Text component="summary" className="structured-key">
        {label}
      </Text>
      <Stack gap="xs" mt={6}>
        {children}
      </Stack>
    </Box>
  );
}

export function OverviewDetails({
  score,
  objectType,
  time,
  timeKind,
  timeBasis,
  observedAt,
  hostname,
  comparedHostnames,
  level,
  module,
  scanId,
  recordKind,
  source,
  entity,
  objectId,
  rawSubject,
  verdict,
  tags,
  context,
}: {
  score: number;
  objectType: string;
  time: string;
  timeKind: string;
  timeBasis?: string;
  observedAt?: string;
  hostname?: string;
  comparedHostnames: string[];
  level?: string;
  module?: string;
  scanId?: string;
  recordKind?: string;
  source?: string;
  entity: string;
  objectId: string;
  rawSubject?: string;
  verdict?: React.ReactNode;
  tags?: React.ReactNode;
  // What surrounds the subject, such as a process's tree: shown after its key
  // fields and before the fields of the record.
  context?: React.ReactNode;
}) {
  // A subject can be large, and the pane renders again after every write.
  const keyFields = useMemo(() => keySubjectFields(rawSubject), [rawSubject]);
  const fields: Array<[string, StructuredScalar, string?]> = [
    ['type', objectType],
    ['timeline_time', time],
    // Named as the Time Kind filter names it, the stored value on hover.
    ['time_kind', timeKindLabel(timeKind), timeKind],
  ];
  if (timeBasis) fields.push(['time_basis', timeBasis]);
  if (observedAt) fields.push(['observed_at', observedAt]);
  if (recordKind) fields.push(['record_role', recordKind]);
  if (level) fields.push(['level', level]);
  if (module) fields.push(['module', module]);
  if (scanId) fields.push(['scan_id', scanId]);
  if (source) fields.push(['source_record', source]);
  // A process's entity is its command line, and a file's its path.
  if (!keyFields.some(([, value]) => value === entity)) fields.push(['entity', entity]);
  fields.push(['object_id', objectId]);
  // THOR's own level, when it names another band than the score's: THOR
  // writes an Alert only for a reason that scores 80 or more, so weaker
  // reasons that add up to 81–90 stay a Warning in its log.
  const levelBand = level ? getThorLevelBand(level) : null;
  const otherLevelBand = levelBand !== getThorScoreBand(score) ? levelBand : null;

  return (
    <Stack gap="xs">
      <ViewHeading
        icon={<IconInfoCircle size={15} />}
        title="Evidence overview"
      />
      {verdict}
      {score > 0 ? (
        <Box
          className="overview-score-card"
          style={{ borderLeftColor: getThorScoreColor(score, 'css') }}
        >
          <Badge
            size="md"
            variant="filled"
            className="overview-score-badge"
            style={{ backgroundColor: getThorScoreColor(score, 'css'), color: '#000' }}
          >
            {Math.round(score)}
          </Badge>
          <Box style={{ minWidth: 0 }}>
            <Text size="xs" fw={700}>
              {getThorScoreLabel(score)}
            </Text>
            <Text size="xs" c="dimmed">
              Aggregated score from findings
            </Text>
            {otherLevelBand ? (
              <Text size="xs" className="overview-score-level">
                THOR level:{' '}
                <Text span inherit fw={700} style={{ color: scoreBandColor(otherLevelBand, 'css') }}>
                  {level}
                </Text>
              </Text>
            ) : null}
          </Box>
        </Box>
      ) : null}
      {hostname ? (
        <Group gap={6} wrap="nowrap">
          <Box
            aria-hidden="true"
            style={{ width: 9, height: 9, borderRadius: 2, background: getComparisonHostnameColor(hostname, comparedHostnames), flexShrink: 0 }}
          />
          <Text size="xs" c="dimmed">Host</Text>
          <Text size="xs" ff="monospace" fw={600}>{hostname}</Text>
        </Group>
      ) : null}
      {tags}
      {keyFields.length > 0 ? (
        <Box component="section" aria-label="Key subject fields">
          <FieldGrid entries={keyFields} />
        </Box>
      ) : null}
      {context}
      <FieldGrid entries={fields} />
    </Stack>
  );
}

// The views of stored JSON are memoized on their text: a subject can have
// thousands of fields, and the pane renders again with a reloaded event, one
// with the same stored text, after every tag, bookmark or comment.
export const SubjectDetails = memo(function SubjectDetails({ raw }: { raw: string | undefined }) {
  const parsed = useMemo(() => parseStructuredData(raw), [raw]);

  if (parsed.empty) {
    return (
      <EmptyStructuredState
        title="No subject details"
        description="This event does not include a structured subject."
      />
    );
  }

  return (
    <Stack gap="xs">
      <ViewHeading
        icon={<IconFingerprint size={15} />}
        title="Subject details"
      />
      {parsed.valid ? <StructuredValueView value={parsed.value} /> : <UnstructuredData value={parsed.value} />}
    </Stack>
  );
});

interface PickedFields<Spec extends FieldSpec> {
  // Each field's first scalar that is neither null nor empty, for the
  // fields shown as text.
  scalars: { [Field in keyof Spec]?: StructuredScalar };
  // Each field's keys chained with ??, for the fields shown as records,
  // lists or with their null.
  values: { [Field in keyof Spec]?: StructuredValue };
  // The scalars under keys the spec does not name, in record order.
  rest: Array<[string, StructuredScalar]>;
  // The records and lists under keys the spec does not name, in record order.
  nested: Array<[string, StructuredValue]>;
}

function pickFields<Spec extends FieldSpec>(
  record: StructuredRecord,
  spec: Spec
): PickedFields<Spec> {
  const scalars: PickedFields<Spec>['scalars'] = {};
  const values: PickedFields<Spec>['values'] = {};
  const named = new Set<string>();
  for (const field of Object.keys(spec) as Array<keyof Spec & string>) {
    const keys = spec[field];
    scalars[field] = firstScalar(record, keys);
    values[field] = keys.reduce<StructuredValue | undefined>(
      (value, key) => value ?? record[key],
      undefined
    );
    for (const key of keys) named.add(key);
  }

  const rest: Array<[string, StructuredScalar]> = [];
  const nested: Array<[string, StructuredValue]> = [];
  for (const [key, value] of Object.entries(record)) {
    if (named.has(key)) continue;
    if (isScalar(value)) rest.push([key, value]);
    else nested.push([key, value]);
  }
  return { scalars, values, rest, nested };
}

// The records and lists under keys a card does not read itself. A list of
// values shows as chips and a record as its fields, under the key, as the
// tags and a match's context do; anything else, an empty value or a list of
// records or lists, in a section, as the Subject tab shows it.
function NestedFields({ entries }: { entries: Array<[string, StructuredValue]> }) {
  return entries.map(([key, value]) => {
    const content =
      Array.isArray(value) && value.length > 0 && value.every(isScalar) ? (
        <ScalarList values={value} />
      ) : isRecord(value) && Object.keys(value).length > 0 ? (
        <StructuredObject value={value} bare />
      ) : null;
    if (content === null) {
      return <StructuredProperty key={key} name={key} value={value} depth={0} />;
    }
    return (
      <Box key={key}>
        <Text className="structured-key" mb={5}>
          {humanizeKey(key)}
        </Text>
        {content}
      </Box>
    );
  });
}

function referenceValues(value: StructuredValue | undefined): StructuredValue[] {
  if (value === undefined || value === null) return [];
  return Array.isArray(value) ? value : [value];
}

function ReasonReferences({ values }: { values: StructuredValue[] }) {
  if (values.length === 0) return null;

  return (
    <Box>
      <Text className="structured-key" mb={5}>
        References
      </Text>
      <Stack gap={5}>
        {values.map((value, index) => (
          <Group key={index} gap={6} wrap="nowrap" className="reason-reference">
            <IconLink size={13} aria-hidden="true" />
            {isScalar(value) ? <ScalarValue value={value} link /> : <StructuredValueView value={value} />}
          </Group>
        ))}
      </Stack>
    </Box>
  );
}

function MatchedStrings({ matched }: { matched: StructuredValue }) {
  const matches = Array.isArray(matched) ? matched : [matched];
  if (matches.length === 0) return null;

  return (
    <Box>
      <Group gap="xs" mb="xs">
        <Text className="structured-section-title">Matched strings</Text>
        <Badge size="xs" variant="light" color="forensicGreen">
          {matches.length}
        </Badge>
      </Group>
      <Stack gap="xs">
        {matches.map((match, index) => {
          if (!isRecord(match)) {
            return (
              <Box className="evidence-card" key={index}>
                <Text className="matched-string-index" mb={5}>
                  String {index + 1}
                </Text>
                <Box className="matched-string-value">
                  <ScalarValue value={isScalar(match) ? match : JSON.stringify(match)} />
                </Box>
              </Box>
            );
          }

          const {
            scalars,
            values,
            rest: extraEntries,
            nested: extraNestedEntries,
          } = pickFields(match, MATCH_FIELDS);
          const data = values.data;
          const dataFields = isRecord(data) ? pickFields(data, MATCH_DATA_FIELDS) : undefined;
          const matchedValue = dataFields ? dataFields.scalars.value : optionalScalar(data);
          // A data record without a value is shown whole in its place.
          const pickedData = matchedValue !== undefined ? dataFields : undefined;
          const encoding = pickedData?.scalars.encoding ?? scalars.encoding;
          const context = values.context;
          const contextFields = isRecord(context)
            ? pickFields(context, MATCH_CONTEXT_FIELDS)
            : undefined;
          const contextText = contextFields
            ? contextFields.scalars.value
            : optionalScalar(context);
          const pickedContext = contextText !== undefined ? contextFields : undefined;
          const field = optionalScalar(values.field);
          const offset = optionalScalar(values.offset);
          const extraDataEntries = pickedData?.rest ?? [];
          const extraContextEntries = (pickedContext?.rest ?? []).map(
            ([key, value]): [string, StructuredScalar] => [`context_${key}`, value]
          );
          const nestedEntries = [
            ...(pickedData?.nested ?? []),
            ...(pickedContext?.nested ?? []).map(
              ([key, value]): [string, StructuredValue] => [`context_${key}`, value]
            ),
            ...extraNestedEntries,
          ];
          const hasDetails =
            context !== undefined ||
            extraEntries.length > 0 ||
            extraDataEntries.length > 0 ||
            nestedEntries.length > 0;

          return (
            <Box className="evidence-card" key={index}>
              <Text className="matched-string-index" mb={5}>
                String {index + 1}
              </Text>

              {data !== undefined ? (
                <Box className="matched-string-value">
                  {matchedValue !== undefined ? (
                    <ScalarValue value={matchedValue} />
                  ) : (
                    <StructuredValueView value={data} />
                  )}
                </Box>
              ) : null}

              {field !== undefined || offset !== undefined || encoding !== undefined ? (
                <Group gap={8} className="matched-string-meta" mt={4}>
                  {field !== undefined ? (
                    <Text component="span">
                      field <strong>{scalarText(field)}</strong>
                    </Text>
                  ) : null}
                  {offset !== undefined ? (
                    <Text component="span">
                      offset <strong>{scalarText(offset)}</strong>
                    </Text>
                  ) : null}
                  {encoding !== undefined ? (
                    <Text component="span" className="matched-string-encoding">
                      encoding <strong>{scalarText(encoding)}</strong>
                    </Text>
                  ) : null}
                </Group>
              ) : null}

              {hasDetails ? (
                <EvidenceDetails className="matched-string-details" label="String details">
                  {context !== undefined ? (
                    <Box className="evidence-context">
                      <Text className="structured-key" mb={4}>
                        Context
                      </Text>
                      {contextText !== undefined ? (
                        <Text component="pre">{scalarText(contextText)}</Text>
                      ) : (
                        <StructuredValueView value={context} />
                      )}
                    </Box>
                  ) : null}
                  <FieldGrid
                    entries={[...extraDataEntries, ...extraContextEntries, ...extraEntries]}
                  />
                  <NestedFields entries={nestedEntries} />
                </EvidenceDetails>
              ) : null}
            </Box>
          );
        })}
      </Stack>
    </Box>
  );
}

function descriptionFromSummary(
  summary: StructuredScalar,
  ruleName: StructuredScalar | undefined
): string | undefined {
  if (typeof summary !== 'string' || typeof ruleName !== 'string') return undefined;

  const slashIndex = summary.indexOf(' / ');
  if (slashIndex >= 0) {
    const afterSlash = summary.slice(slashIndex + 3).trim();
    if (afterSlash) return afterSlash;
  }

  const ruleIndex = summary.indexOf(ruleName);
  if (ruleIndex >= 0) {
    const afterRuleName = summary
      .slice(ruleIndex + ruleName.length)
      .replace(/^[\s:–—/-]+/, '')
      .trim();
    if (afterRuleName) return afterRuleName;
  }

  return undefined;
}

// Mutes the rule of a reason for the whole case or, in a case of several
// hosts, for the event's host alone; or lets it count again. A muted rule
// stays on every event that carries it; its score no longer counts. Without
// the case's list (MutedReasonsContext) there is no control.
function ReasonMute({ identity, host }: { identity: ReasonIdentity | null; host?: string }) {
  const control = useMutedReasonsControl();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);
  if (!control || !identity) return null;
  const muted = control.find(identity, host);
  const run = async (change: () => Promise<void>) => {
    setBusy(true);
    setFailure(null);
    try {
      await change();
    } catch (error) {
      setFailure(error instanceof Error ? error.message : 'The list of muted rules could not be changed');
    } finally {
      setBusy(false);
    }
  };
  const showRule = control.showRule ? (
    <Button
      size="compact-xs"
      variant="subtle"
      color="gray"
      leftSection={<IconZoomCode size={13} />}
      title="Every object this rule matched, and what muting it would do"
      onClick={() => control.showRule?.(identity)}
    >
      Rules view
    </Button>
  ) : null;
  // A choice of where to mute only where it makes a difference.
  const onHost = Boolean(host?.trim()) && control.hosts.length > 1;
  return (
    <Box mt={6}>
      {muted ? (
        <Group gap={6} wrap="wrap" {...tourAnchor('reason-mute')}>
          <Badge size="xs" variant="light" color="gray" tt="none">
            {control.paused ? 'Muted, paused' : muted.host ? `Muted on ${muted.host}` : 'Muted'}
          </Badge>
          <Text size="xs" c="dimmed">
            {control.paused
              ? 'The list of muted rules is paused: this rule counts.'
              : muted.host
                ? 'This rule does not count towards the scores of this host.'
                : 'This rule does not count towards the scores of this case.'}
          </Text>
          <Button size="compact-xs" variant="subtle" color="gray" loading={busy} onClick={() => void run(() => control.unmute(muted))}>
            Unmute
          </Button>
          {showRule}
          <Button
            size="compact-xs"
            variant="subtle"
            color="gray"
            title="Every muted rule of the case, in the Rules view"
            onClick={control.openList}
          >
            Muted rules
          </Button>
        </Group>
      ) : (
        <Group gap={6} wrap="wrap">
          {onHost && host ? (
            <Menu position="bottom-start" withinPortal>
              <Menu.Target>
                <Button
                  size="compact-xs"
                  variant="subtle"
                  color="gray"
                  leftSection={<IconVolumeOff size={13} />}
                  rightSection={<IconChevronDown size={12} />}
                  title="Leave this rule out of the scores. Every event keeps it, and no row disappears."
                  loading={busy}
                  {...tourAnchor('reason-mute')}
                >
                  Mute this rule
                </Button>
              </Menu.Target>
              <Menu.Dropdown>
                <Menu.Item onClick={() => void run(() => control.mute(identity))}>In the whole case</Menu.Item>
                <Menu.Item onClick={() => void run(() => control.mute(identity, host.trim()))}>
                  Only on {host.trim()}
                </Menu.Item>
              </Menu.Dropdown>
            </Menu>
          ) : (
            <Button
              size="compact-xs"
              variant="subtle"
              color="gray"
              leftSection={<IconVolumeOff size={13} />}
              title="Leave this rule out of the scores of the whole case. Every event keeps it, and no row disappears."
              loading={busy}
              onClick={() => void run(() => control.mute(identity))}
              {...tourAnchor('reason-mute')}
            >
              Mute this rule
            </Button>
          )}
          {showRule}
        </Group>
      )}
      {failure ? <Text size="xs" c="red" role="alert" mt={4}>{failure}</Text> : null}
    </Box>
  );
}

function ReasonCard({
  reason,
  index,
  host,
}: {
  reason: StructuredRecord;
  index: number;
  // The event's host: a rule may be muted on it alone.
  host?: string;
}) {
  const identity = reasonIdentity(reason);
  const control = useMutedReasonsControl();
  // Muted and applied: the score of this reason does not count.
  const silenced = Boolean(control && identity && !control.paused && control.find(identity, host));
  const {
    scalars: reasonFields,
    values,
    rest: extraReasonEntries,
    nested: nestedReasonEntries,
  } = pickFields(reason, REASON_FIELDS);
  const signature = pickFields(
    isRecord(values.signature) ? values.signature : {},
    SIGNATURE_FIELDS
  );
  const rule = signature.scalars;
  const summary = reasonFields.summary ?? `Finding ${index + 1}`;
  const ruleName = rule.ruleName;
  const title = ruleName ?? summary;
  const description = rule.description ?? descriptionFromSummary(summary, ruleName);
  const scoreValue = rule.score ?? reasonFields.score;
  const score = typeof scoreValue === 'number' ? scoreValue : Number(scoreValue);
  const validScore = Number.isFinite(score);
  const kind = rule.kind ?? reasonFields.kind;
  const origin = rule.origin ?? reasonFields.origin;
  const tags = Array.isArray(signature.values.tags)
    ? signature.values.tags.filter(isScalar)
    : [];
  // First, where THOR writes them; a reason without them in its signature
  // carries them as sigtype and sigclass.
  const detailEntries: Array<[string, StructuredScalar]> = [];
  if (origin !== undefined) detailEntries.push(['origin', origin]);
  if (kind !== undefined) detailEntries.push(['kind', kind]);
  detailEntries.push(...signature.rest);
  const references = referenceValues(signature.values.references);
  const hasRuleDetails =
    detailEntries.length > 0 ||
    extraReasonEntries.length > 0 ||
    tags.length > 0 ||
    references.length > 0 ||
    signature.nested.length > 0 ||
    nestedReasonEntries.length > 0;

  return (
    <EvidenceCard
      className={silenced ? 'reason-card reason-card-muted' : 'reason-card'}
      accent={validScore && !silenced ? getThorScoreColor(score, 'css') : 'var(--mantine-color-dark-4)'}
      eyebrow={`Finding ${index + 1}`}
      aside={
        validScore ? (
          <Badge
            size="lg"
            variant="filled"
            className="reason-score"
            aria-label={silenced ? `Score ${Math.round(score)}, muted` : `Score ${Math.round(score)}`}
            style={silenced
              ? { backgroundColor: 'var(--mantine-color-dark-4)', color: 'var(--mantine-color-dark-1)', textDecoration: 'line-through' }
              : { backgroundColor: getThorScoreColor(score, 'css'), color: '#000' }}
          >
            {Math.round(score)}
          </Badge>
        ) : null
      }
      details={
        <>
          {values.matched !== undefined ? <MatchedStrings matched={values.matched} /> : null}
          {hasRuleDetails ? (
            <EvidenceDetails className="reason-details" label="Rule details">
              <FieldGrid entries={detailEntries} />
              {tags.length > 0 ? (
                <Box>
                  <Text className="structured-key" mb={5}>
                    Tags
                  </Text>
                  <ScalarList values={tags} />
                </Box>
              ) : null}
              <ReasonReferences values={references} />
              <NestedFields entries={signature.nested} />
              <FieldGrid entries={extraReasonEntries} />
              <NestedFields entries={nestedReasonEntries} />
            </EvidenceDetails>
          ) : null}
        </>
      }
    >
      <Text className="reason-rule-name">{scalarText(title)}</Text>
      {description !== undefined ? (
        <Text className="reason-primary-description" mt={4}>
          {scalarText(description)}
        </Text>
      ) : null}
      <ReasonMute identity={identity} host={host} />
    </EvidenceCard>
  );
}

// The entries of a stored list, or the stored value as the only one.
function listEntries(parsed: ParsedData): StructuredValue[] {
  if (!parsed.valid) return [];
  return Array.isArray(parsed.value) ? parsed.value : [parsed.value];
}

export const ReasonsDetails = memo(function ReasonsDetails({ raw, host }: { raw: string | undefined; host?: string }) {
  const parsed = useMemo(() => parseStructuredData(raw), [raw]);
  const entries = listEntries(parsed);

  if (parsed.empty) {
    return (
      <EmptyStructuredState
        title="No detection reasons"
        description="This event has no rules, heuristics, or indicators attached to it."
      />
    );
  }

  if (!entries.some(isRecord)) {
    return <UnstructuredData value={parsed.value} />;
  }

  return (
    <Stack gap="xs">
      <ViewHeading
        icon={<IconAlertTriangle size={15} />}
        title="Detection reasons"
        count={entries.length}
      />
      {entries.map((entry, index) =>
        isRecord(entry) ? (
          <ReasonCard key={index} reason={entry} index={index} host={host} />
        ) : (
          <ValueCard key={index} className="reason-card" eyebrow={`Finding ${index + 1}`} value={entry} />
        )
      )}
    </Stack>
  );
});

// The events a reference's target matches, each a button that opens it.
function ReferenceMatchList({
  targetId,
  events,
  hasMore,
  openingEventId,
  onOpen,
}: {
  targetId: string;
  events: ReferenceTargetMatch[];
  hasMore: boolean;
  // The event being opened, with a spinner instead of its arrow.
  openingEventId?: string;
  onOpen: (event: ReferenceTargetMatch) => void;
}) {
  return (
    <Stack gap={5} mt="xs" aria-label={`Events matching ${targetId}`}>
      <Text size="xs" c="dimmed">
        {events.length} matching timeline events
        {hasMore ? ' · more matches available' : ''}
      </Text>
      {events.map((event) => {
        const opening = openingEventId === event.event_id;
        return (
          <UnstyledButton
            key={event.event_id}
            onClick={() => onOpen(event)}
            aria-label={`Open ${event.title || event.entity || event.event_id}`}
            p={6}
            style={{
              width: '100%',
              textAlign: 'left',
              border: '1px solid var(--mantine-color-dark-5)',
              borderRadius: 'var(--mantine-radius-xs)',
              background: 'rgba(0, 0, 0, 0.14)',
            }}
          >
            <Group gap={6} wrap="nowrap" align="flex-start">
              {event.score > 0 ? (
                <Badge
                  size="xs"
                  variant="filled"
                  color="gray"
                  style={{ backgroundColor: getThorScoreColor(event.score, 'css'), color: '#000' }}
                >
                  {Math.round(event.score)}
                </Badge>
              ) : null}
              <Box style={{ minWidth: 0, flex: 1 }}>
                <Group gap={6} wrap="wrap">
                  <Text size="xs" c="dimmed" ff="monospace">
                    {getEventTimeState(event) === 'timed'
                      ? formatUtcDateTime(event.ts)
                      : formatEventTime(event, true)}
                  </Text>
                  <Badge
                    size="xs"
                    variant="light"
                    color={getObjectTypeColor(event.object_type)}
                    tt="none"
                  >
                    {event.object_type}
                  </Badge>
                </Group>
                <Text size="xs" fw={600} lineClamp={1} mt={2}>
                  {event.title || event.entity || 'Untitled event'}
                </Text>
                <Text size="xs" c="dimmed" lineClamp={1} title={event.time_kind}>
                  {timeKindLabel(event.time_kind)}
                </Text>
              </Box>
              {opening ? (
                <Loader size={13} color="forensicBlue" />
              ) : (
                <IconArrowRight size={14} color="var(--mantine-color-dimmed)" />
              )}
            </Group>
          </UnstyledButton>
        );
      })}
    </Stack>
  );
}

function ReferenceCard({
  reference,
  index,
  onSelectEvent,
}: {
  reference: StructuredRecord;
  index: number;
  onSelectEvent?: (
    event: ReferenceTargetMatch,
    targetId: string,
  ) => void | Promise<void>;
}) {
  const {
    scalars,
    values,
    rest: extraEntries,
    nested: nestedEntries,
  } = pickFields(reference, REFERENCE_FIELDS);
  const relationName = scalars.relationName;
  const relationNames = Array.isArray(values.relationNames)
    ? values.relationNames.filter(isScalar)
    : [];
  const relationType = scalars.relationType;
  const target = scalars.target;
  const targetId = target === undefined || target === null ? '' : String(target).trim();
  const targetIsUrl = typeof target === 'string' && URL_PATTERN.test(target);
  const { resolution, openMatch, resolveTarget } = useReferenceResolution(
    targetId,
    onSelectEvent,
  );

  return (
    <EvidenceCard
      className="reference-card"
      icon={
        <ThemeIcon variant="light" color="forensicBlue" size="md">
          <IconArrowRight size={15} />
        </ThemeIcon>
      }
      eyebrow={`Reference ${index + 1}`}
      badges={
        <>
          {relationName !== undefined ? (
            <Badge size="xs" variant="light" color="forensicBlue" tt="none">
              {scalarText(relationName)}
            </Badge>
          ) : null}
          {relationType !== undefined ? (
            <Badge size="xs" variant="outline" color="gray" tt="none">
              {scalarText(relationType)}
            </Badge>
          ) : null}
        </>
      }
    >
      {target !== undefined ? (
        <Box className="reference-target">
          {onSelectEvent && targetId && !targetIsUrl ? (
            <UnstyledButton
              onClick={() => void resolveTarget()}
              aria-label={`Open referenced object ${targetId}`}
              className="reference-target__button"
            >
              <Group gap="xs" justify="space-between" wrap="nowrap" align="center">
                <Box style={{ minWidth: 0, flex: 1 }}>
                  <Text className="structured-key" mb={3}>
                    Target
                  </Text>
                  <ScalarValue value={target} />
                </Box>
                <Tooltip label="Open reference" position="left" withArrow>
                  <Box component="span" className="reference-target__action" aria-hidden="true">
                    {resolution.status === 'loading' || resolution.status === 'opening' ? (
                      <Loader size={13} color="forensicBlue" />
                    ) : (
                      <IconChevronRight size={17} stroke={2} />
                    )}
                  </Box>
                </Tooltip>
              </Group>
            </UnstyledButton>
          ) : (
            <Box style={{ minWidth: 0 }}>
              <Text className="structured-key" mb={3}>
                Target
              </Text>
              <ScalarValue value={target} />
            </Box>
          )}

          {resolution.status === 'resolved' && resolution.events.length === 0 ? (
            <Text size="xs" c="dimmed" mt="xs" role="status">
              No imported timeline event matches this object.
            </Text>
          ) : null}

          {resolution.events.length > 1 ? (
            <ReferenceMatchList
              targetId={targetId}
              events={resolution.events}
              hasMore={resolution.hasMore}
              openingEventId={
                resolution.status === 'opening' ? resolution.openingEventId : undefined
              }
              onOpen={(event) => void openMatch(event)}
            />
          ) : null}

          {resolution.status === 'error' ? (
            <Text size="xs" c="forensicRed.3" mt="xs" role="alert">
              {resolution.error}
            </Text>
          ) : null}
        </Box>
      ) : null}

      {relationNames.length > 0 ? (
        <Box mt="xs">
          <Text className="structured-key" mb={5}>
            Also known as
          </Text>
          <ScalarList values={relationNames} />
        </Box>
      ) : null}

      {extraEntries.length > 0 ? (
        <Box mt="xs">
          <FieldGrid entries={extraEntries} />
        </Box>
      ) : null}

      {nestedEntries.length > 0 ? (
        <Stack gap="xs" mt="xs">
          <NestedFields entries={nestedEntries} />
        </Stack>
      ) : null}
    </EvidenceCard>
  );
}

export const ReferencesDetails = memo(function ReferencesDetails({
  raw,
  onSelectEvent,
}: {
  raw: string | undefined;
  onSelectEvent?: (
    event: ReferenceTargetMatch,
    targetId: string,
  ) => void | Promise<void>;
}) {
  const parsed = useMemo(() => parseStructuredData(raw), [raw]);
  const entries = listEntries(parsed);

  if (parsed.empty) {
    return (
      <EmptyStructuredState
        title="No references"
        description="This event does not point to related timeline objects."
      />
    );
  }

  if (!parsed.valid) {
    return <UnstructuredData value={parsed.value} />;
  }

  return (
    <Stack gap="xs">
      <ViewHeading
        icon={<IconLink size={15} />}
        title="Related objects"
        count={entries.length}
      />
      {entries.some(isRecord) ? (
        entries.map((entry, index) =>
          isRecord(entry) ? (
            <ReferenceCard
              key={`${index}:${String(firstScalar(entry, REFERENCE_FIELDS.target) ?? '')}`}
              reference={entry}
              index={index}
              onSelectEvent={onSelectEvent}
            />
          ) : (
            <ValueCard key={index} className="reference-card" eyebrow={`Reference ${index + 1}`} value={entry} />
          )
        )
      ) : (
        <StructuredValueView value={parsed.value} />
      )}
    </Stack>
  );
});
