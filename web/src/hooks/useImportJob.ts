import { useCallback, useEffect, useReducer, useRef } from 'react';
import * as api from '../api/client';
import type { ImportJob, ServerAppState } from '../api/types';
import {
  importCancellable,
  importCancelling,
  importFlowJob,
  importFlowReducer,
  importFormErrors,
  initialImportFlow,
  uploadCancellable,
  type ImportFormErrors,
} from '../utils/importFlow';
import {
  CASE_NAME_REJECTION,
  DIAGNOSTIC_PREVIEW_LIMIT,
  LOG_TIMEZONE_REJECTION,
  importRejectionMessage,
  isActiveCaseConflict,
  isUnknownImportJob,
  readableError,
} from '../utils/setupImport';

export interface ImportRequest {
  files: File[];
  caseName: string;
  logTimezone: string;
}

// What a submission needs from the launcher state: a fresh read of the
// service, and where to report that the read failed.
export interface ImportLauncher {
  refreshLauncherState: () => Promise<ServerAppState>;
  setLauncherStateError: (message: string) => void;
}

// The form errors of an upload the server refused. A refusal because a case
// became active is explained once the service state has been read again.
async function uploadRefusal(error: unknown, launcher: ImportLauncher): Promise<Partial<ImportFormErrors>> {
  if (isActiveCaseConflict(error)) {
    try {
      const appState = await launcher.refreshLauncherState();
      if (appState.mode !== 'ready') {
        return { submitError: 'Another case became active before the import was admitted. No import was started. Review the service state and submit again when no case is open.' };
      }
      return {};
    } catch (refreshError: unknown) {
      launcher.setLauncherStateError(readableError(refreshError));
      return { submitError: 'Another case became active before the import was admitted. No import was started. Refresh the service state and try again.' };
    }
  }
  const message = importRejectionMessage(error);
  if (CASE_NAME_REJECTION.test(message)) return { caseNameError: message };
  if (LOG_TIMEZONE_REJECTION.test(message)) return { logTimezoneError: message };
  return { submitError: message };
}

/**
 * The browser import of the setup page in the phases of importFlowReducer:
 * the availability check and the upload of a submission, which the analyst
 * can cancel until its last byte is sent, the poll of the accepted job every
 * 750 ms until it ends or the service no longer knows it, the cancel of that
 * job until the service opens its case, and the diagnostic preview of a
 * completed one.
 */
export function useImportJob(initialImport?: ImportJob) {
  const [state, dispatch] = useReducer(importFlowReducer, initialImport, initialImportFlow);
  const uploadRef = useRef<AbortController | null>(null);
  const job = importFlowJob(state);
  const cancellable = uploadCancellable(state);
  const jobCancellable = importCancellable(state);
  const currentJobId = job?.id;
  const currentJobStatus = job?.status;
  const currentDiagnosticCount = job?.diagnostics;
  // Only a running import is polled. A lost job keeps the running status it
  // was last seen with, so the phase decides.
  const polling = state.phase === 'processing';

  useEffect(() => {
    if (!polling || !currentJobId) return;

    const controller = new AbortController();
    let requestInFlight = false;

    const refreshJob = async () => {
      if (requestInFlight) return;
      requestInFlight = true;
      try {
        const nextJob = await api.getImportJob(currentJobId, controller.signal);
        dispatch({ type: 'jobUpdated', job: nextJob });
      } catch (error: unknown) {
        if (!(error instanceof DOMException && error.name === 'AbortError')) {
          dispatch(isUnknownImportJob(error)
            ? { type: 'jobLost' }
            : { type: 'pollFailed', message: readableError(error) });
        }
      } finally {
        requestInFlight = false;
      }
    };

    void refreshJob();
    const interval = window.setInterval(() => void refreshJob(), 750);
    return () => {
      controller.abort();
      window.clearInterval(interval);
    };
  }, [currentJobId, currentJobStatus, polling]);

  useEffect(() => {
    if (!currentJobId || currentJobStatus !== 'completed' || !currentDiagnosticCount) return;

    const controller = new AbortController();
    dispatch({ type: 'diagnosticsRequested' });
    void api.getImportDiagnostics(currentJobId, DIAGNOSTIC_PREVIEW_LIMIT, controller.signal)
      .then((diagnostics) => dispatch({ type: 'diagnosticsLoaded', diagnostics }))
      .catch((error: unknown) => {
        if (error instanceof DOMException && error.name === 'AbortError') return;
        dispatch({ type: 'diagnosticsFailed', message: readableError(error) });
      });

    return () => controller.abort();
  }, [currentDiagnosticCount, currentJobId, currentJobStatus]);

  // Checks that no case is active, then uploads the selection. Resolves to
  // the form errors of a refused upload, or null.
  const submit = useCallback(async (
    request: ImportRequest,
    launcher: ImportLauncher,
  ): Promise<Partial<ImportFormErrors> | null> => {
    dispatch({ type: 'checkStarted' });
    try {
      const appState = await launcher.refreshLauncherState();
      if (appState.mode === 'ready') {
        dispatch({ type: 'checkBlocked' });
        return null;
      }
    } catch (error: unknown) {
      launcher.setLauncherStateError(readableError(error));
      dispatch({
        type: 'checkFailed',
        message: 'THOR Lens could not verify that imports are available. No file was uploaded. Refresh the service state and try again.',
      });
      return null;
    }

    const importBytes = request.files.reduce((total, file) => total + file.size, 0);
    const upload = new AbortController();
    uploadRef.current = upload;
    dispatch({ type: 'uploadStarted', total: importBytes });
    try {
      const importJob = await api.createImport({
        files: request.files,
        caseName: request.caseName,
        logTimezone: request.logTimezone,
        onProgress: (loaded, total) => dispatch({ type: 'uploadProgressed', loaded, total }),
        signal: upload.signal,
      });
      dispatch({ type: 'uploadSucceeded', job: importJob });
      return null;
    } catch (error: unknown) {
      if (upload.signal.aborted) {
        dispatch({ type: 'uploadCancelled' });
        return null;
      }
      const errors = await uploadRefusal(error, launcher);
      dispatch({ type: 'uploadFailed', errors });
      return errors;
    } finally {
      uploadRef.current = null;
    }
  }, []);

  const cancelUpload = useCallback(() => {
    if (cancellable) uploadRef.current?.abort();
  }, [cancellable]);

  // The poll follows the cancel: the job ends as cancelled once the service
  // has stopped the import.
  const cancelImport = useCallback(async () => {
    if (!jobCancellable || !currentJobId) return;
    dispatch({ type: 'cancelRequested' });
    try {
      dispatch({ type: 'jobUpdated', job: await api.cancelImport(currentJobId) });
    } catch (error: unknown) {
      dispatch({ type: 'cancelFailed', message: readableError(error) });
    }
  }, [currentJobId, jobCancellable]);

  const rejectSubmission = useCallback((message: string) => {
    dispatch({ type: 'submitRejected', message });
  }, []);

  const clearFormError = useCallback((error: keyof ImportFormErrors) => {
    dispatch({ type: 'formErrorCleared', error });
  }, []);

  const reset = useCallback(() => {
    dispatch({ type: 'reset' });
  }, []);

  return {
    state,
    job,
    formErrors: importFormErrors(state),
    submit,
    uploadCancellable: cancellable,
    cancelUpload,
    importCancellable: jobCancellable,
    cancellingImport: importCancelling(state),
    cancelImportError: state.phase === 'processing' ? state.cancelError : null,
    cancelImport,
    rejectSubmission,
    clearFormError,
    reset,
  };
}
