import { describe, expect, it } from 'vitest';
import type { ImportJob, ImportStatus } from '../api/types';
import {
  ACTIVE_IMPORT_STATUSES,
  CASE_NAME_REJECTION,
  LOG_TIMEZONE_REJECTION,
  MAX_IMPORT_FILES,
  deriveCaseName,
  displayPhase,
  displaySourceFileName,
  duplicateLogicalSources,
  formatDuration,
  formatImportTime,
  importProgress,
  importRejectionMessage,
  isActiveCaseConflict,
  isUnknownImportJob,
  readableError,
} from './setupImport';

const file = (name: string) => new File([''], name);

function job(overrides: Partial<ImportJob>): ImportJob {
  return {
    id: 'job-1',
    status: 'importing',
    phase: '',
    case_name: 'case',
    file_name: 'a.jsonl',
    total_bytes: 1000,
    processed_bytes: 0,
    input_lines: 0,
    timeline_rows: 0,
    diagnostics: 0,
    ...overrides,
  };
}

describe('deriveCaseName', () => {
  it.each([
    ['host-a.jsonl', 'host-a'],
    ['host-a.jsonl.gz', 'host-a'],
    ['Host-A.JSONL.GZ', 'Host-A'],
    ['audit.json.zst', 'audit'],
    ['thor.log.zstd', 'thor'],
    ['  spaced .jsonl', 'spaced'],
    ['notes.txt', 'notes.txt'],
    // Only the last log extension goes.
    ['host.log.jsonl', 'host.log'],
    // A hidden-file name keeps its dot; the server refuses it later.
    ['.thor.jsonl', '.thor'],
    ['.jsonl', 'new-case'],
    ['.jsonl.gz', 'new-case'],
  ])('%j -> %j', (fileName, expected) => {
    expect(deriveCaseName(fileName)).toBe(expected);
  });
});

describe('duplicateLogicalSources', () => {
  it('groups a log with its compressed copies, ignoring case', () => {
    const groups = duplicateLogicalSources([
      file('host-a.jsonl'),
      file('other.jsonl'),
      file('HOST-A.jsonl.gz'),
      file('host-a.jsonl.zst'),
    ]);
    expect(groups).toEqual([
      { logicalName: 'host-a.jsonl', fileNames: ['host-a.jsonl', 'HOST-A.jsonl.gz', 'host-a.jsonl.zst'] },
    ]);
  });

  it('lists every duplicated source once, in selection order', () => {
    const groups = duplicateLogicalSources([
      file('b.log.gz'),
      file('a.json'),
      file('b.log'),
      file('a.json.zstd'),
    ]);
    expect(groups.map((group) => group.logicalName)).toEqual(['b.log', 'a.json']);
  });

  it('finds nothing when every source is distinct', () => {
    expect(duplicateLogicalSources([file('a.jsonl'), file('a.json'), file('a.jsonl.txt')])).toEqual([]);
    expect(duplicateLogicalSources([])).toEqual([]);
  });
});

describe('displaySourceFileName', () => {
  it.each([
    ['C:\\evidence\\host-a.jsonl', 'host-a.jsonl'],
    ['/var/thor/host-a.jsonl.gz', 'host-a.jsonl.gz'],
    ['mixed\\dirs/host.log', 'host.log'],
    ['host.log', 'host.log'],
    // Without a last component the value stays as it is.
    ['/var/thor/', '/var/thor/'],
  ])('%j -> %j', (value, expected) => {
    expect(displaySourceFileName(value)).toBe(expected);
  });
});

describe('formatDuration', () => {
  it.each([
    [undefined, '—'],
    [0, '0 ms'],
    [999, '999 ms'],
    [1000, '1.0 s'],
    [1550, '1.6 s'],
    [59_999, '60.0 s'],
    [60_000, '1m 0s'],
    [125_500, '2m 6s'],
  ])('%j -> %j', (milliseconds, expected) => {
    expect(formatDuration(milliseconds)).toBe(expected);
  });
});

describe('formatImportTime', () => {
  it('formats a timestamp as a medium date and short time', () => {
    const value = '2026-03-14T09:26:53Z';
    const expected = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })
      .format(new Date(value));
    expect(formatImportTime(value)).toBe(expected);
  });

  it('keeps an unparsable value and has nothing for an empty one', () => {
    expect(formatImportTime('yesterday')).toBe('yesterday');
    expect(formatImportTime('')).toBeNull();
    expect(formatImportTime(undefined)).toBeNull();
  });
});

describe('displayPhase', () => {
  // Every phase the service reports for a browser import.
  it.each([
    ['queued', 'Waiting to start'],
    ['starting', 'Starting the import'],
    ['detecting', 'Detecting the log format'],
    ['processing', 'Importing records'],
    ['finalizing', 'Finishing the timeline files'],
    ['persisting', 'Writing the case summary'],
    ['publishing', 'Saving the case'],
    ['activating', 'Opening the case'],
    ['activation_failed', 'Opening the case failed'],
    ['completed', 'Import completed'],
    ['failed', 'Import failed'],
    ['cancelled', 'Import cancelled'],
  ])('names the server phase %s', (phase, expected) => {
    expect(displayPhase(job({ phase }))).toBe(expected);
  });

  it('shows another server phase as a sentence', () => {
    expect(displayPhase(job({ phase: 'reading_source_records' }))).toBe('Reading source records');
  });

  it.each([
    ['queued', 'Waiting to start'],
    ['importing', 'Importing records'],
    ['activating', 'Opening the case'],
    ['completed', 'Import completed'],
    ['failed', 'Import failed'],
    ['cancelled', 'Import cancelled'],
  ] as const)('names a blank %s phase by its status', (status, expected) => {
    expect(displayPhase(job({ status, phase: '  ' }))).toBe(expected);
  });
});

describe('importProgress', () => {
  it.each([
    [{ status: 'queued', processed_bytes: 0 }, 0],
    [{ status: 'importing', processed_bytes: 250 }, 25],
    [{ status: 'importing', processed_bytes: 1500 }, 100],
    [{ status: 'importing', processed_bytes: -5 }, 0],
    [{ status: 'importing', processed_bytes: 10, total_bytes: 0 }, 0],
    [{ status: 'failed', processed_bytes: 400 }, 40],
    // Activation and completion are full, whatever the byte count says.
    [{ status: 'activating', processed_bytes: 10 }, 100],
    [{ status: 'completed', processed_bytes: 0, total_bytes: 0 }, 100],
  ] as const)('%j -> %d', (overrides, expected) => {
    expect(importProgress(job(overrides))).toBe(expected);
  });
});

describe('ACTIVE_IMPORT_STATUSES', () => {
  it('holds the statuses that are still polled', () => {
    const statuses: ImportStatus[] = ['queued', 'importing', 'activating', 'completed', 'failed'];
    expect(statuses.filter((status) => ACTIVE_IMPORT_STATUSES.has(status))).toEqual([
      'queued',
      'importing',
      'activating',
    ]);
  });

  it('allows as many files as the server (maxSetupImportFiles)', () => {
    expect(MAX_IMPORT_FILES).toBe(256);
  });
});

describe('server refusals', () => {
  it('reads an error message, or a fixed sentence for anything else', () => {
    expect(readableError(new Error('boom'))).toBe('boom');
    expect(readableError('boom')).toBe('An unexpected error occurred.');
    expect(readableError(undefined)).toBe('An unexpected error occurred.');
  });

  it.each([
    ['API error: 409 Conflict: a case is currently active', true],
    ['API error: a case is already active', true],
    ['A CASE IS ALREADY ACTIVE', true],
    ['API error: 409 Conflict: a case import is currently running', false],
    ['API error: 409 Conflict: this case is bound to the active network ingestion session', false],
  ])('%j is an active-case conflict: %s', (message, expected) => {
    expect(isActiveCaseConflict(new Error(message))).toBe(expected);
  });

  it('does not take a non-error for an active-case conflict', () => {
    expect(isActiveCaseConflict('a case is already active')).toBe(false);
  });

  it.each([
    ['API error: 404 Not Found: import job not found', true],
    ['API error: 404 Not Found', true],
    ['import job not found', true],
    ['API error: 500 Internal Server Error: job store unavailable', false],
    ['API error: 409 Conflict: import diagnostics are available after the import finishes', false],
    ['Failed to fetch', false],
  ])('%j is an unknown import job: %s', (message, expected) => {
    expect(isUnknownImportJob(new Error(message))).toBe(expected);
  });

  it.each([
    ['API error: not enough disk space in the cases directory to store the upload', 'Not enough disk space in the cases directory to store the upload.'],
    ['API error: invalid log timezone "Mars/Base"', 'Invalid log timezone "Mars/Base".'],
    ['API error: 502 Bad Gateway', '502 Bad Gateway.'],
    ['The upload could not reach the THOR Lens server.', 'The upload could not reach the THOR Lens server.'],
    ['API error: is this a question?', 'Is this a question?'],
    ['API error: done!', 'Done!'],
  ])('presents %j as %j', (message, expected) => {
    expect(importRejectionMessage(new Error(message))).toBe(expected);
  });

  it('presents a non-error as the fixed sentence', () => {
    expect(importRejectionMessage(42)).toBe('An unexpected error occurred.');
  });

  // The upload refusals of internal/server (case_host.go and setup_api.go),
  // as the import form reads them.
  it.each([
    ['case name is required', 'case name'],
    ['case name must not start or end with whitespace', 'case name'],
    ['case name must be 128 characters or fewer', 'case name'],
    ['case name must not be a relative or hidden path', 'case name'],
    ['case name must not contain path separators', 'case name'],
    ['case name must not contain control characters', 'case name'],
    ['case name must not contain any of < > : " | ? * (Windows does not allow them in folder names)', 'case name'],
    ['case name must not end with a period (Windows removes it from folder names)', 'case name'],
    ['case name "CON" is a device name reserved by Windows', 'case name'],
    ['a case with this name already exists', 'case name'],
    ['this case name is reserved by the active network ingestion session', 'case name'],
    ['invalid log timezone "Mars/Base"', 'log timezone'],
    ['not enough disk space in the cases directory to store the upload', null],
    ['a case import is currently running', null],
    ['at most 256 source files can be imported at a time', null],
  ])('%j belongs to the %s field', (serverMessage, field) => {
    const message = importRejectionMessage(new Error(`API error: ${serverMessage}`));
    const matched = CASE_NAME_REJECTION.test(message)
      ? 'case name'
      : LOG_TIMEZONE_REJECTION.test(message) ? 'log timezone' : null;
    expect(matched).toBe(field);
  });
});
