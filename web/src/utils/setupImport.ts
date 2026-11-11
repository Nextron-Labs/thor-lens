import type { ImportJob, ImportStatus } from '../api/types';

// Pure helpers of the browser import on the setup page: file selection
// checks, the case name proposed for a selection, import progress and the
// reading of server refusals.

const CASE_FILE_EXTENSION = /\.(?:jsonl|json|log)$/i;
const COMPRESSED_EXTENSION = /\.(?:gz|zst|zstd)$/i;
export const ACTIVE_IMPORT_STATUSES = new Set<ImportStatus>(['queued', 'importing', 'activating']);
export const DIAGNOSTIC_PREVIEW_LIMIT = 100;
export const MAX_IMPORT_FILES = 256;

export interface DuplicateSourceGroup {
  logicalName: string;
  fileNames: string[];
}

export function readableError(error: unknown): string {
  return error instanceof Error ? error.message : 'An unexpected error occurred.';
}

export function isActiveCaseConflict(error: unknown): boolean {
  return /case is (?:already|currently) active/i.test(readableError(error));
}

// The service answers 404 for an import job it does not know. It keeps every
// job until it stops, so a job it no longer knows was lost to a restart.
export function isUnknownImportJob(error: unknown): boolean {
  return /^API error: 404\b|\bimport job not found\b/i.test(readableError(error));
}

// The server refuses a taken or invalid case name and an unknown timezone
// before any file is transferred; these messages belong to their fields.
export const CASE_NAME_REJECTION = /^(?:case name|a case with this name|this case name)\b/i;
export const LOG_TIMEZONE_REJECTION = /^invalid log timezone\b/i;

// Import refusals are written for the user; drop the client's "API error:"
// prefix and present them as a sentence.
export function importRejectionMessage(error: unknown): string {
  const message = readableError(error).replace(/^API error:\s*/, '');
  const sentence = message.charAt(0).toUpperCase() + message.slice(1);
  return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`;
}

export function deriveCaseName(fileName: string): string {
  const withoutCompression = fileName.replace(COMPRESSED_EXTENSION, '');
  const withoutLogExtension = withoutCompression.replace(CASE_FILE_EXTENSION, '');
  return withoutLogExtension.trim() || 'new-case';
}

export function duplicateLogicalSources(files: File[]): DuplicateSourceGroup[] {
  const sourceGroups = new Map<string, DuplicateSourceGroup>();
  files.forEach((file) => {
    const logicalName = file.name.replace(COMPRESSED_EXTENSION, '');
    const key = logicalName.toLowerCase();
    const group = sourceGroups.get(key);
    if (group) {
      group.fileNames.push(file.name);
    } else {
      sourceGroups.set(key, { logicalName, fileNames: [file.name] });
    }
  });
  return Array.from(sourceGroups.values()).filter((group) => group.fileNames.length > 1);
}

export function displaySourceFileName(value: string): string {
  const components = value.split(/[\\/]/);
  return components[components.length - 1] || value;
}

export function formatDuration(milliseconds: number | undefined): string {
  if (milliseconds === undefined) return '—';
  if (milliseconds < 1000) return `${milliseconds} ms`;
  if (milliseconds < 60_000) return `${(milliseconds / 1000).toFixed(1)} s`;
  const minutes = Math.floor(milliseconds / 60_000);
  const seconds = Math.round((milliseconds % 60_000) / 1000);
  return `${minutes}m ${seconds}s`;
}

export function formatImportTime(value: string | undefined): string | null {
  if (!value) return null;
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(date);
}

// The phases the service reports for a browser import: the importer's
// progress phases and the job's own steps around them.
const IMPORT_PHASE_LABELS: Record<string, string> = {
  queued: 'Waiting to start',
  starting: 'Starting the import',
  detecting: 'Detecting the log format',
  processing: 'Importing records',
  finalizing: 'Finishing the timeline files',
  persisting: 'Writing the case summary',
  publishing: 'Saving the case',
  activating: 'Opening the case',
  activation_failed: 'Opening the case failed',
  completed: 'Import completed',
  failed: 'Import failed',
  cancelled: 'Import cancelled',
};

export function displayPhase(job: ImportJob): string {
  const phase = job.phase.trim();
  if (phase) {
    const label = IMPORT_PHASE_LABELS[phase];
    if (label) return label;
    // A phase this page does not know yet reads as a sentence.
    const words = phase.replace(/_/g, ' ');
    return words.charAt(0).toUpperCase() + words.slice(1);
  }
  switch (job.status) {
    case 'queued':
      return 'Waiting to start';
    case 'importing':
      return 'Importing records';
    case 'activating':
      return 'Opening the case';
    case 'completed':
      return 'Import completed';
    case 'failed':
      return 'Import failed';
    case 'cancelled':
      return 'Import cancelled';
  }
}

export function importProgress(job: ImportJob): number {
  if (job.status === 'activating' || job.status === 'completed') return 100;
  if (job.total_bytes <= 0) return 0;
  return Math.max(0, Math.min(100, (job.processed_bytes / job.total_bytes) * 100));
}
