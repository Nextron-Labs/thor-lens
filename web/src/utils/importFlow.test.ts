import { describe, expect, it } from 'vitest';
import type { ImportDiagnosticsResponse, ImportJob, ImportStatus } from '../api/types';
import {
  importCancellable,
  importCancelling,
  importFlowJob,
  importFlowReducer,
  importFormErrors,
  initialImportFlow,
  uploadCancellable,
  type DiagnosticsPreview,
  type ImportFlowAction,
  type ImportFlowPhase,
  type ImportFlowState,
} from './importFlow';

function job(status: ImportStatus, overrides: Partial<ImportJob> = {}): ImportJob {
  return {
    id: 'job-1',
    status,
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

const diagnostics: ImportDiagnosticsResponse = { total: 0, items: [] };
const formErrors = { submitError: 'refused', caseNameError: 'taken', logTimezoneError: 'unknown zone' };

// One state of every phase, with data in every field.
const states: Record<ImportFlowPhase, ImportFlowState> = {
  idle: { phase: 'idle', ...formErrors },
  checking: { phase: 'checking', ...formErrors },
  uploading: { phase: 'uploading', progress: { loaded: 10, total: 100 } },
  processing: {
    phase: 'processing',
    job: job('importing'),
    pollError: 'poll failed',
    cancelling: false,
    cancelError: 'cancel refused',
  },
  completed: { phase: 'completed', job: job('completed', { diagnostics: 3 }), diagnostics: { status: 'loading' } },
  failed: { phase: 'failed', job: job('failed', { error: 'bad input' }) },
  lost: { phase: 'lost', job: job('importing', { processed_bytes: 400 }) },
};

// One action of every type.
const actions: ImportFlowAction[] = [
  { type: 'submitRejected', message: 'Choose at least one THOR log file first.' },
  { type: 'formErrorCleared', error: 'caseNameError' },
  { type: 'checkStarted' },
  { type: 'checkBlocked' },
  { type: 'checkFailed', message: 'could not verify' },
  { type: 'uploadStarted', total: 500 },
  { type: 'uploadProgressed', loaded: 250, total: 500 },
  { type: 'uploadSucceeded', job: job('queued') },
  { type: 'uploadFailed', errors: { submitError: 'disk full' } },
  { type: 'uploadCancelled' },
  { type: 'jobUpdated', job: job('activating') },
  { type: 'pollFailed', message: 'poll failed again' },
  { type: 'cancelRequested' },
  { type: 'cancelFailed', message: 'cancel refused again' },
  { type: 'jobLost' },
  { type: 'diagnosticsRequested' },
  { type: 'diagnosticsLoaded', diagnostics },
  { type: 'diagnosticsFailed', message: 'preview failed' },
  { type: 'reset' },
];

// The actions each phase accepts; every other action leaves it unchanged.
const accepted: Record<ImportFlowPhase, ImportFlowAction['type'][]> = {
  idle: ['submitRejected', 'formErrorCleared', 'checkStarted'],
  checking: ['formErrorCleared', 'checkBlocked', 'checkFailed', 'uploadStarted'],
  uploading: ['uploadProgressed', 'uploadSucceeded', 'uploadFailed', 'uploadCancelled'],
  processing: ['jobUpdated', 'pollFailed', 'cancelRequested', 'cancelFailed', 'jobLost'],
  completed: ['diagnosticsRequested', 'diagnosticsLoaded', 'diagnosticsFailed'],
  failed: ['reset'],
  lost: ['reset'],
};

// The fields each phase may hold, at run time.
const fieldsOf: Record<ImportFlowPhase, string[]> = {
  idle: ['caseNameError', 'logTimezoneError', 'phase', 'submitError'],
  checking: ['caseNameError', 'logTimezoneError', 'phase', 'submitError'],
  uploading: ['phase', 'progress'],
  processing: ['cancelError', 'cancelling', 'job', 'phase', 'pollError'],
  completed: ['diagnostics', 'job', 'phase'],
  failed: ['job', 'phase'],
  lost: ['job', 'phase'],
};

const phases = Object.keys(states) as ImportFlowPhase[];

describe('importFlowReducer', () => {
  describe.each(phases)('in %s', (phase) => {
    it.each(actions.filter((action) => !accepted[phase].includes(action.type)))(
      'ignores $type',
      (action) => {
        expect(importFlowReducer(states[phase], action)).toBe(states[phase]);
      },
    );

    it('builds only states of a known phase with that phase\'s fields', () => {
      actions.forEach((action) => {
        const next = importFlowReducer(states[phase], action);
        expect(Object.keys(fieldsOf)).toContain(next.phase);
        expect(Object.keys(next).sort()).toEqual(fieldsOf[next.phase]);
      });
    });
  });

  describe('idle', () => {
    const idle = initialImportFlow();

    it('is where a page without an import starts', () => {
      expect(idle).toEqual({ phase: 'idle', submitError: null, caseNameError: null, logTimezoneError: null });
    });

    it('shows a refused selection and keeps the field errors', () => {
      expect(importFlowReducer(states.idle, { type: 'submitRejected', message: 'Enter a name for the case.' }))
        .toEqual({ ...states.idle, submitError: 'Enter a name for the case.' });
    });

    it('clears one error at a time, and only once', () => {
      const cleared = importFlowReducer(states.idle, { type: 'formErrorCleared', error: 'logTimezoneError' });
      expect(cleared).toEqual({ ...states.idle, logTimezoneError: null });
      expect(importFlowReducer(cleared, { type: 'formErrorCleared', error: 'logTimezoneError' })).toBe(cleared);
    });

    it('starts the availability check with the errors still on screen', () => {
      expect(importFlowReducer(states.idle, { type: 'checkStarted' })).toEqual({ ...states.checking });
    });
  });

  describe('checking', () => {
    it('keeps the field errors when a case is active, without an alert', () => {
      expect(importFlowReducer(states.checking, { type: 'checkBlocked' }))
        .toEqual({ ...states.idle, submitError: null });
    });

    it('returns to the form with the reason the check failed', () => {
      expect(importFlowReducer(states.checking, { type: 'checkFailed', message: 'could not verify' }))
        .toEqual({ ...states.idle, submitError: 'could not verify' });
    });

    it('lets the analyst clear an error while it waits', () => {
      expect(importFlowReducer(states.checking, { type: 'formErrorCleared', error: 'submitError' }))
        .toEqual({ ...states.checking, submitError: null });
    });

    it('starts the upload at zero bytes and drops the previous errors', () => {
      expect(importFlowReducer(states.checking, { type: 'uploadStarted', total: 500 }))
        .toEqual({ phase: 'uploading', progress: { loaded: 0, total: 500 } });
    });
  });

  describe('uploading', () => {
    it('follows the bytes sent', () => {
      expect(importFlowReducer(states.uploading, { type: 'uploadProgressed', loaded: 250, total: 500 }))
        .toEqual({ phase: 'uploading', progress: { loaded: 250, total: 500 } });
    });

    it.each([
      ['queued', 'processing'],
      ['importing', 'processing'],
      ['activating', 'processing'],
      ['completed', 'completed'],
      ['failed', 'failed'],
    ] as const)('goes on with an accepted job that is %s', (status, phase) => {
      const accepted = job(status);
      const next = importFlowReducer(states.uploading, { type: 'uploadSucceeded', job: accepted });
      expect(next.phase).toBe(phase);
      expect(importFlowJob(next)).toBe(accepted);
    });

    it.each([
      [{ caseNameError: 'A case with this name already exists.' }],
      [{ logTimezoneError: 'Invalid log timezone "Mars/Base".' }],
      [{ submitError: 'The upload could not reach the THOR Lens server.' }],
      [{}],
    ])('returns to the form with only the refusal %j', (errors) => {
      expect(importFlowReducer(states.uploading, { type: 'uploadFailed', errors }))
        .toEqual({ phase: 'idle', submitError: null, caseNameError: null, logTimezoneError: null, ...errors });
    });

    it('returns to the form without an error when cancelled', () => {
      expect(importFlowReducer(states.uploading, { type: 'uploadCancelled' })).toEqual(initialImportFlow());
    });
  });

  describe('processing', () => {
    it('follows the job and clears a poll error', () => {
      const next = importFlowReducer(states.processing, { type: 'jobUpdated', job: job('activating') });
      expect(next).toEqual({ ...states.processing, job: job('activating'), pollError: null });
    });

    it('sends a cancel and keeps it underway until the job ends', () => {
      const cancelling = importFlowReducer(states.processing, { type: 'cancelRequested' });
      expect(cancelling).toEqual({ ...states.processing, cancelling: true, cancelError: null });
      const answered = job('importing', { cancel_requested: true });
      expect(importFlowReducer(cancelling, { type: 'jobUpdated', job: answered }))
        .toEqual({ ...cancelling, job: answered, pollError: null });
      // A poll answered before the service saw the cancel does not end it.
      expect(importFlowReducer(cancelling, { type: 'jobUpdated', job: job('importing') }))
        .toEqual({ ...cancelling, job: job('importing'), pollError: null });
    });

    it('shows why the service refused a cancel', () => {
      const cancelling = importFlowReducer(states.processing, { type: 'cancelRequested' });
      expect(importFlowReducer(cancelling, { type: 'cancelFailed', message: 'already created its case' }))
        .toEqual({ ...states.processing, cancelling: false, cancelError: 'already created its case' });
    });

    it('returns to an empty form once the job is cancelled', () => {
      const cancelling = importFlowReducer(states.processing, { type: 'cancelRequested' });
      expect(importFlowReducer(cancelling, { type: 'jobUpdated', job: job('cancelled', { cancel_requested: true }) }))
        .toEqual(initialImportFlow());
    });

    it('keeps the job when a poll fails', () => {
      expect(importFlowReducer(states.processing, { type: 'pollFailed', message: 'offline' }))
        .toEqual({ ...states.processing, pollError: 'offline' });
    });

    it('ends with the summary, its preview not yet requested', () => {
      const completed = job('completed', { diagnostics: 2 });
      expect(importFlowReducer(states.processing, { type: 'jobUpdated', job: completed }))
        .toEqual({ phase: 'completed', job: completed, diagnostics: { status: 'idle' } });
    });

    it('ends with the failure', () => {
      const failed = job('failed', { error: 'bad input' });
      expect(importFlowReducer(states.processing, { type: 'jobUpdated', job: failed }))
        .toEqual({ phase: 'failed', job: failed });
    });

    it('ends with the job last seen when the service no longer knows it', () => {
      const lastSeen = job('importing', { processed_bytes: 400 });
      const processing: ImportFlowState = {
        phase: 'processing',
        job: lastSeen,
        pollError: 'offline',
        cancelling: true,
        cancelError: null,
      };
      expect(importFlowReducer(processing, { type: 'jobLost' }))
        .toEqual({ phase: 'lost', job: lastSeen });
    });
  });

  describe('completed', () => {
    it('loads the diagnostic preview', () => {
      const loading = importFlowReducer(states.completed, { type: 'diagnosticsRequested' });
      expect(loading).toEqual({ ...states.completed, diagnostics: { status: 'loading' } });
      expect(importFlowReducer(loading, { type: 'diagnosticsLoaded', diagnostics }))
        .toEqual({ ...states.completed, diagnostics: { status: 'loaded', diagnostics } });
      expect(importFlowReducer(loading, { type: 'diagnosticsFailed', message: 'preview failed' }))
        .toEqual({ ...states.completed, diagnostics: { status: 'failed', error: 'preview failed' } });
    });
  });

  describe.each(['failed', 'lost'] as const)('%s', (phase) => {
    it('goes back to an empty form', () => {
      expect(importFlowReducer(states[phase], { type: 'reset' })).toEqual(initialImportFlow());
    });
  });
});

describe('initialImportFlow', () => {
  it.each([
    ['queued', 'processing'],
    ['importing', 'processing'],
    ['activating', 'processing'],
    ['completed', 'completed'],
    ['failed', 'failed'],
  ] as const)('resumes a %s import in %s', (status, phase) => {
    const resumed = initialImportFlow(job(status));
    expect(resumed.phase).toBe(phase);
    expect(importFlowJob(resumed)).toEqual(job(status));
  });

  it('opens the form for a cancelled import', () => {
    expect(initialImportFlow(job('cancelled', { cancel_requested: true }))).toEqual(initialImportFlow());
  });

  it('ends an import with a status the server does not send like a failed one', () => {
    const unknown = job('paused' as ImportStatus);
    expect(initialImportFlow(unknown)).toEqual({ phase: 'failed', job: unknown });
  });
});

describe('selectors', () => {
  it('give the job only in the phases that have one', () => {
    expect(phases.filter((phase) => importFlowJob(states[phase]) !== null))
      .toEqual(['processing', 'completed', 'failed', 'lost']);
  });

  it('let an upload be cancelled until its last byte is sent', () => {
    expect(phases.filter((phase) => uploadCancellable(states[phase]))).toEqual(['uploading']);
    expect(uploadCancellable({ phase: 'uploading', progress: { loaded: 0, total: 100 } })).toBe(true);
    expect(uploadCancellable({ phase: 'uploading', progress: { loaded: 99, total: 100 } })).toBe(true);
    expect(uploadCancellable({ phase: 'uploading', progress: { loaded: 100, total: 100 } })).toBe(false);
  });

  it('let a running import be cancelled until the service opens its case', () => {
    expect(phases.filter((phase) => importCancellable(states[phase]))).toEqual(['processing']);
    const processing = (status: ImportStatus, overrides: Partial<ImportJob> = {}, cancelling = false): ImportFlowState => ({
      phase: 'processing',
      job: job(status, overrides),
      pollError: null,
      cancelling,
      cancelError: null,
    });
    expect(importCancellable(processing('queued'))).toBe(true);
    expect(importCancellable(processing('importing'))).toBe(true);
    expect(importCancellable(processing('activating'))).toBe(false);
    expect(importCancellable(processing('importing', {}, true))).toBe(false);
    expect(importCancellable(processing('importing', { cancel_requested: true }))).toBe(false);

    expect(phases.filter((phase) => importCancelling(states[phase]))).toEqual([]);
    expect(importCancelling(processing('importing', {}, true))).toBe(true);
    // After a reload the job says that a cancel is underway.
    expect(importCancelling(processing('importing', { cancel_requested: true }))).toBe(true);
    // A cancel that came too late: the service opens the case it created.
    expect(importCancelling(processing('activating', { cancel_requested: true }, true))).toBe(false);
  });

  it('give the form errors only in the form phases', () => {
    expect(importFormErrors(states.idle)).toEqual(formErrors);
    expect(importFormErrors(states.checking)).toEqual(formErrors);
    (['uploading', 'processing', 'completed', 'failed', 'lost'] as const).forEach((phase) => {
      expect(importFormErrors(states[phase])).toEqual({ submitError: null, caseNameError: null, logTimezoneError: null });
    });
  });
});

describe('ImportFlowState', () => {
  it('cannot express a state that mixes phases', () => {
    const failedJob = job('failed');
    const impossible: ImportFlowState[] = [
      // @ts-expect-error an upload has no job yet
      { phase: 'uploading', progress: { loaded: 0, total: 1 }, job: failedJob },
      // @ts-expect-error a poll error belongs to a running import
      { phase: 'completed', job: failedJob, diagnostics: { status: 'idle' }, pollError: 'offline' },
      // @ts-expect-error form errors belong to the form
      { phase: 'processing', job: failedJob, pollError: null, submitError: 'refused' },
      // @ts-expect-error the summary and the failure need their job
      { phase: 'failed' },
      // @ts-expect-error the form has no upload progress
      { phase: 'checking', submitError: null, caseNameError: null, logTimezoneError: null, progress: { loaded: 0, total: 1 } },
    ];
    // Each of these fails to compile (tsc -b checks this file); at run time
    // they carry fields their phase does not have.
    impossible.forEach((state) => {
      expect(Object.keys(state).sort()).not.toEqual(fieldsOf[state.phase]);
    });
  });

  it('cannot express a loaded preview without its diagnostics', () => {
    // @ts-expect-error a loaded preview has its diagnostics
    const loadedWithoutData: DiagnosticsPreview = { status: 'loaded' };
    expect(loadedWithoutData).not.toHaveProperty('diagnostics');
  });
});
