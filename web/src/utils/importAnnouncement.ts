import { importCancelling, type ImportFlowState } from './importFlow';
import { displayPhase, importProgress } from './setupImport';

// A screen reader hears the progress in these steps, not at every poll.
const PROGRESS_STEP_PERCENT = 25;

function progressMilestone(label: string, percent: number): string {
  const step = Math.floor(percent / PROGRESS_STEP_PERCENT) * PROGRESS_STEP_PERCENT;
  return step > 0 ? `${label}: ${step} percent` : label;
}

/**
 * The status line of the browser import: it changes only at a milestone (a
 * phase, every quarter of the progress, the end), so that a live region
 * speaks only then. The phase before tells how the form came back: after an
 * import, the import was cancelled; after an upload that the server did not
 * refuse, the upload was.
 */
export function importAnnouncement(previous: ImportFlowState | null, current: ImportFlowState): string {
  switch (current.phase) {
    case 'uploading': {
      const { loaded, total } = current.progress;
      return progressMilestone('Uploading the evidence', total > 0 ? (loaded / total) * 100 : 0);
    }
    case 'processing':
      return importCancelling(current)
        ? 'Cancelling the import'
        : progressMilestone(displayPhase(current.job), importProgress(current.job));
    case 'completed':
      return `Import completed: case ${current.job.case_name} is ready.`;
    case 'failed':
      return 'Import failed.';
    case 'lost':
      return 'Import status unknown.';
    case 'idle':
      if (previous?.phase === 'processing') return 'Import cancelled.';
      if (previous?.phase === 'uploading' && !current.submitError && !current.caseNameError && !current.logTimezoneError) {
        return 'Upload cancelled.';
      }
      return '';
    case 'checking':
      return '';
  }
}

/**
 * Whether the import just ended in a view that takes the focus: the summary,
 * the failure, or the form after a cancel. A refused upload leaves the focus
 * to the form, which puts it on the field at fault.
 */
export function importEndTakesFocus(previous: ImportFlowState | null, current: ImportFlowState): boolean {
  if (previous?.phase !== 'uploading' && previous?.phase !== 'processing') return false;
  return current.phase === 'completed'
    || current.phase === 'failed'
    || current.phase === 'lost'
    || (current.phase === 'idle' && importAnnouncement(previous, current) !== '');
}
