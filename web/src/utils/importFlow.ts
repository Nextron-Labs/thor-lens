import type { ImportDiagnosticsResponse, ImportJob } from '../api/types';
import { ACTIVE_IMPORT_STATUSES } from './setupImport';

// The browser import as one state machine:
//
//   idle --checkStarted--> checking --uploadStarted--> uploading
//   checking --checkBlocked | checkFailed--> idle
//   uploading --uploadSucceeded--> processing | completed | failed
//   uploading --uploadFailed--> idle (with the refusal)
//   uploading --uploadCancelled--> idle
//   processing --jobUpdated--> processing | completed | failed | idle (cancelled)
//   processing --cancelRequested | cancelFailed--> processing
//   processing --jobLost--> lost
//   failed | lost --reset--> idle
//
// Each phase carries only the data it can show, so an upload with a job, a
// poll error outside processing or a form error during an import cannot be
// represented. An action that does not apply to the current phase returns the
// state unchanged.

export interface ImportFormErrors {
  // A refusal of the whole submission, shown above the submit button.
  submitError: string | null;
  caseNameError: string | null;
  logTimezoneError: string | null;
}

export interface UploadProgress {
  loaded: number;
  total: number;
}

export type DiagnosticsPreview =
  | { status: 'idle' }
  | { status: 'loading' }
  | { status: 'loaded'; diagnostics: ImportDiagnosticsResponse }
  | { status: 'failed'; error: string };

export type ImportFlowState =
  | ({ phase: 'idle' } & ImportFormErrors)
  | ({ phase: 'checking' } & ImportFormErrors)
  | { phase: 'uploading'; progress: UploadProgress }
  // cancelling: the page asked the service to cancel the import, and the
  // service did not refuse.
  | { phase: 'processing'; job: ImportJob; pollError: string | null; cancelling: boolean; cancelError: string | null }
  | { phase: 'completed'; job: ImportJob; diagnostics: DiagnosticsPreview }
  | { phase: 'failed'; job: ImportJob }
  // The service no longer knows the job; it keeps the last state polled.
  | { phase: 'lost'; job: ImportJob };

export type ImportFlowPhase = ImportFlowState['phase'];

export type ImportFlowAction =
  // idle: the selection was refused before the service was asked.
  | { type: 'submitRejected'; message: string }
  // idle or checking: the analyst changed what an error was about.
  | { type: 'formErrorCleared'; error: keyof ImportFormErrors }
  | { type: 'checkStarted' }
  // checking: a case is active, which the page shows instead of an error.
  | { type: 'checkBlocked' }
  | { type: 'checkFailed'; message: string }
  | { type: 'uploadStarted'; total: number }
  | { type: 'uploadProgressed'; loaded: number; total: number }
  | { type: 'uploadSucceeded'; job: ImportJob }
  | { type: 'uploadFailed'; errors: Partial<ImportFormErrors> }
  // uploading: the analyst cancelled the upload; the selection stays.
  | { type: 'uploadCancelled' }
  | { type: 'jobUpdated'; job: ImportJob }
  | { type: 'pollFailed'; message: string }
  // processing: the analyst cancels the import; the service refused.
  | { type: 'cancelRequested' }
  | { type: 'cancelFailed'; message: string }
  // processing: the service no longer knows the job, as after a restart.
  | { type: 'jobLost' }
  | { type: 'diagnosticsRequested' }
  | { type: 'diagnosticsLoaded'; diagnostics: ImportDiagnosticsResponse }
  | { type: 'diagnosticsFailed'; message: string }
  | { type: 'reset' };

const NO_FORM_ERRORS: ImportFormErrors = {
  submitError: null,
  caseNameError: null,
  logTimezoneError: null,
};

const IDLE: ImportFlowState = { phase: 'idle', ...NO_FORM_ERRORS };

// The phase an import job puts the page in. The server sends only the six
// statuses of ImportStatus; anything else ends like a failed import. A
// cancelled import created nothing, so the form shows the selection again.
function stateForJob(job: ImportJob): ImportFlowState {
  if (ACTIVE_IMPORT_STATUSES.has(job.status)) {
    return { phase: 'processing', job, pollError: null, cancelling: false, cancelError: null };
  }
  if (job.status === 'completed') return { phase: 'completed', job, diagnostics: { status: 'idle' } };
  if (job.status === 'cancelled') return IDLE;
  return { phase: 'failed', job };
}

/** The state of a page that opens without an import or resumes one. */
export function initialImportFlow(initialImport?: ImportJob): ImportFlowState {
  return initialImport ? stateForJob(initialImport) : IDLE;
}

export function importFlowReducer(state: ImportFlowState, action: ImportFlowAction): ImportFlowState {
  switch (state.phase) {
    case 'idle':
      switch (action.type) {
        case 'submitRejected':
          return { ...state, submitError: action.message };
        case 'formErrorCleared':
          return state[action.error] === null ? state : { ...state, [action.error]: null };
        case 'checkStarted':
          return { ...state, phase: 'checking' };
        default:
          return state;
      }
    case 'checking':
      switch (action.type) {
        case 'formErrorCleared':
          return state[action.error] === null ? state : { ...state, [action.error]: null };
        case 'checkBlocked':
          return { ...state, phase: 'idle', submitError: null };
        case 'checkFailed':
          return { ...state, phase: 'idle', submitError: action.message };
        case 'uploadStarted':
          return { phase: 'uploading', progress: { loaded: 0, total: action.total } };
        default:
          return state;
      }
    case 'uploading':
      switch (action.type) {
        case 'uploadProgressed':
          return { phase: 'uploading', progress: { loaded: action.loaded, total: action.total } };
        case 'uploadSucceeded':
          return stateForJob(action.job);
        case 'uploadFailed':
          return { phase: 'idle', ...NO_FORM_ERRORS, ...action.errors };
        case 'uploadCancelled':
          return IDLE;
        default:
          return state;
      }
    case 'processing':
      switch (action.type) {
        case 'jobUpdated': {
          const next = stateForJob(action.job);
          // A cancel that was sent stays underway until the job ends.
          return next.phase === 'processing'
            ? { ...next, cancelling: state.cancelling, cancelError: state.cancelError }
            : next;
        }
        case 'pollFailed':
          return { ...state, pollError: action.message };
        case 'cancelRequested':
          return { ...state, cancelling: true, cancelError: null };
        case 'cancelFailed':
          return { ...state, cancelling: false, cancelError: action.message };
        case 'jobLost':
          return { phase: 'lost', job: state.job };
        default:
          return state;
      }
    case 'completed':
      switch (action.type) {
        case 'diagnosticsRequested':
          return { ...state, diagnostics: { status: 'loading' } };
        case 'diagnosticsLoaded':
          return { ...state, diagnostics: { status: 'loaded', diagnostics: action.diagnostics } };
        case 'diagnosticsFailed':
          return { ...state, diagnostics: { status: 'failed', error: action.message } };
        default:
          return state;
      }
    case 'failed':
    case 'lost':
      return action.type === 'reset' ? IDLE : state;
  }
}

/** The job of an import the server accepted, if the page shows one. */
export function importFlowJob(state: ImportFlowState): ImportJob | null {
  return state.phase === 'processing'
    || state.phase === 'completed'
    || state.phase === 'failed'
    || state.phase === 'lost'
    ? state.job
    : null;
}

/**
 * Whether the running upload can still be cancelled: until its last byte is
 * sent. The service may start the import as soon as it has every byte, even
 * if the browser goes away, so a later cancel could leave that import running
 * unseen.
 */
export function uploadCancellable(state: ImportFlowState): boolean {
  return state.phase === 'uploading' && state.progress.loaded < state.progress.total;
}

// Whether the service may still cancel the job: until it starts to open the
// case it created.
function jobCancellable(job: ImportJob): boolean {
  return job.status === 'queued' || job.status === 'importing';
}

/**
 * Whether the page shows that the running import is being cancelled. A cancel
 * that came too late shows the case being opened instead.
 */
export function importCancelling(state: ImportFlowState): boolean {
  return state.phase === 'processing'
    && jobCancellable(state.job)
    && (state.cancelling || state.job.cancel_requested === true);
}

/** Whether the running import can be cancelled, unless a cancel is underway. */
export function importCancellable(state: ImportFlowState): boolean {
  return state.phase === 'processing' && jobCancellable(state.job) && !importCancelling(state);
}

/** The errors the import form shows; none while an import runs. */
export function importFormErrors(state: ImportFlowState): ImportFormErrors {
  if (state.phase !== 'idle' && state.phase !== 'checking') return NO_FORM_ERRORS;
  const { submitError, caseNameError, logTimezoneError } = state;
  return { submitError, caseNameError, logTimezoneError };
}
