import { useEffect, useRef, useState } from 'react';
import {
  Alert,
  Box,
  Button,
  Group,
  Paper,
  Progress,
  SimpleGrid,
  Stack,
  Text,
  ThemeIcon,
  Title,
  VisuallyHidden,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconAlertTriangle,
  IconFileImport,
  IconRefresh,
  IconX,
} from '@tabler/icons-react';
import type { ImportJob } from '../api/types';
import { formatBytes, formatCount } from '../utils/format';
import { importAnnouncement, importEndTakesFocus } from '../utils/importAnnouncement';
import type { ImportFlowState, UploadProgress } from '../utils/importFlow';
import { displayPhase, displaySourceFileName, importProgress } from '../utils/setupImport';
import { SummaryMetric } from './ImportSummary';

// The import tab between the form and the summary: the upload and the
// import while they run, and the two ends that lead back to the form.

// The import tab's one live region, which stays mounted while the views of
// the tab change beside it. It speaks at the import's milestones only, and
// when the import ends it moves the focus to the heading of the view that
// shows the end: the one marked data-import-focus.
export function ImportStatusAnnouncer({ state }: { state: ImportFlowState }) {
  const [tracked, setTracked] = useState(() => ({
    state,
    message: importAnnouncement(null, state),
    focusRequests: 0,
  }));
  if (tracked.state !== state) {
    setTracked({
      state,
      message: importAnnouncement(tracked.state, state),
      focusRequests: tracked.focusRequests + (importEndTakesFocus(tracked.state, state) ? 1 : 0),
    });
  }

  const regionRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (tracked.focusRequests === 0) return;
    regionRef.current?.parentElement?.querySelector<HTMLElement>('[data-import-focus]')?.focus();
  }, [tracked.focusRequests]);

  return (
    <VisuallyHidden ref={regionRef} role="status" aria-label="Import status">
      {tracked.message}
    </VisuallyHidden>
  );
}

interface ImportProgressViewProps {
  // The browser is sending the files; the service has no job yet.
  uploading: boolean;
  uploadProgress: UploadProgress;
  // The job of a running import, once the service accepted the upload.
  activeJob: ImportJob | null;
  // The selection and the case name of the form, shown during the upload.
  files: File[];
  caseName: string;
  uploadCancellable: boolean;
  onCancelUpload: () => void;
  // The running import: whether it can be cancelled now, whether a cancel is
  // underway, and why the service refused one.
  importCancellable: boolean;
  cancellingImport: boolean;
  cancelImportError: string | null;
  onCancelImport: () => void;
  pollError: string | null;
}

export function ImportProgressView({
  uploading,
  uploadProgress,
  activeJob,
  files,
  caseName,
  uploadCancellable,
  onCancelUpload,
  importCancellable,
  cancellingImport,
  cancelImportError,
  onCancelImport,
  pollError,
}: ImportProgressViewProps) {
  const uploadPercent = uploadProgress.total > 0
    ? Math.max(0, Math.min(100, (uploadProgress.loaded / uploadProgress.total) * 100))
    : 0;
  const progress = uploading ? uploadPercent : importProgress(activeJob!);
  const phase = uploading
    ? 'Uploading evidence'
    : cancellingImport ? 'Cancelling' : displayPhase(activeJob!);
  const processedBytes = uploading ? uploadProgress.loaded : activeJob!.processed_bytes;
  const totalBytes = uploading ? uploadProgress.total : activeJob!.total_bytes;
  const currentFile = activeJob?.current_file
    ? displaySourceFileName(activeJob.current_file)
    : activeJob?.file_count && activeJob.file_count > 1
      ? null
      : activeJob?.file_names?.[0] || activeJob?.file_name;
  const fileCount = activeJob?.file_count ?? files.length;
  const currentFileIndex = activeJob?.current_file_index;
  const activeFileCount = activeJob?.file_count;
  const currentFilePosition = currentFileIndex
    && activeFileCount
    && currentFileIndex <= activeFileCount
    ? `File ${currentFileIndex} of ${activeFileCount}`
    : null;
  const progressTitle = uploading
    ? files.length === 1
      ? `Uploading ${files[0].name}`
      : `Uploading ${files.length} files`
    : currentFile
      ? `Importing ${currentFile}`
      : `Importing ${fileCount || 'THOR'} ${fileCount === 1 ? 'file' : 'files'}`;

  return (
    <Paper p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
      <Stack gap="xl">
        <Group gap="md" wrap="nowrap">
          <ThemeIcon size={48} radius="xl" color="forensicBlue" variant="light">
            <IconFileImport size={25} />
          </ThemeIcon>
          <Box>
            <Title order={2} size="h3">{progressTitle}</Title>
            <Text c="dimmed" mt={3}>
              {currentFilePosition ? `${currentFilePosition} · ` : ''}
              Creating case {activeJob?.case_name || caseName}
            </Text>
          </Box>
        </Group>

        <Box>
          <Group justify="space-between" mb={7}>
            <Text size="sm" fw={600}>{phase}</Text>
            <Text size="xs" c="dimmed" ff="monospace">
              {formatBytes(processedBytes)} / {formatBytes(totalBytes)}
            </Text>
          </Group>
          <Progress
            value={progress}
            size="lg"
            striped
            animated
            aria-label={`${phase}: ${Math.round(progress)} percent`}
          />
        </Box>

        <SimpleGrid cols={{ base: 1, sm: 3, lg: 5 }} spacing="sm">
          <SummaryMetric label="Records read" value={activeJob?.input_lines ?? 0} />
          <SummaryMetric
            label="Assessments with timeline time"
            value={activeJob?.assessment_source_records
              ? `${formatCount(activeJob.timed_assessment_records)} / ${formatCount(activeJob.assessment_source_records)}`
              : '—'}
          />
          <SummaryMetric
            label="Detection-bearing assessments"
            value={activeJob?.assessment_source_records
              ? activeJob.detection_bearing_source_records ?? 0
              : '—'}
            color="forensicYellow.3"
          />
          <SummaryMetric
            label="Timeline points generated"
            value={activeJob?.timeline_timed_rows ?? 0}
          />
          <SummaryMetric label="Diagnostics" value={activeJob?.diagnostics ?? 0} color="orange.3" />
        </SimpleGrid>

        <Text size="xs" c="dimmed">
          Keep this window open while THOR Lens processes the selected {fileCount === 1 ? 'file' : 'files'} as one case.
          {' '}Large or compressed logs can take a while.
        </Text>

        {uploading ? (
          <Group justify="flex-end">
            <Button
              variant="default"
              leftSection={<IconX size={15} />}
              disabled={!uploadCancellable}
              onClick={onCancelUpload}
            >
              Cancel upload
            </Button>
          </Group>
        ) : (
          <Group justify="flex-end">
            <Button
              variant="default"
              leftSection={<IconX size={15} />}
              disabled={!importCancellable}
              loading={cancellingImport}
              onClick={onCancelImport}
            >
              Cancel import
            </Button>
          </Group>
        )}

        {cancelImportError ? (
          <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
            The import could not be cancelled: {cancelImportError}.
          </Alert>
        ) : null}

        {pollError ? (
          <Alert color="orange" icon={<IconAlertTriangle size={16} />}>
            Progress could not be refreshed: {pollError}. THOR Lens will keep trying.
          </Alert>
        ) : null}
      </Stack>
    </Paper>
  );
}

interface ImportEndViewProps {
  job: ImportJob;
  // Clears the import and shows the form again.
  onBack: () => void;
}

export function ImportFailedView({ job, onBack }: ImportEndViewProps) {
  return (
    <Paper p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
      <Stack gap="lg">
        <Group gap="md" wrap="nowrap" align="flex-start">
          <ThemeIcon size={46} radius="xl" color="red" variant="light">
            <IconAlertCircle size={24} />
          </ThemeIcon>
          <Box>
            <Title order={2} size="h3" tabIndex={-1} data-import-focus>Import failed</Title>
            <Text c="dimmed" mt={3}>
              No incomplete case was opened. You can correct the problem and try again.
            </Text>
          </Box>
        </Group>
        <Alert color="red" icon={<IconAlertCircle size={17} />} role="alert">
          {job.error || 'The import stopped before it could be completed.'}
        </Alert>
        <Group justify="flex-end">
          <Button
            variant="light"
            leftSection={<IconRefresh size={15} />}
            onClick={onBack}
          >
            Back to import
          </Button>
        </Group>
      </Stack>
    </Paper>
  );
}

// The service no longer knows the job, most likely after a restart.
export function ImportLostView({ job, onBack }: ImportEndViewProps) {
  const lostCaseName = job.case_name;
  return (
    <Paper p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
      <Stack gap="lg">
        <Group gap="md" wrap="nowrap" align="flex-start">
          <ThemeIcon size={46} radius="xl" color="orange" variant="light">
            <IconAlertTriangle size={24} />
          </ThemeIcon>
          <Box>
            <Title order={2} size="h3" tabIndex={-1} data-import-focus>Import status unknown</Title>
            <Text c="dimmed" mt={3}>
              The service no longer knows the import of case “{lostCaseName}”, most likely because it restarted.
            </Text>
          </Box>
        </Group>
        <Alert color="orange" icon={<IconAlertTriangle size={17} />}>
          A restart stops an import that is still running, without creating its case.
          {' '}If “{lostCaseName}” is listed under Open case, the import finished before the restart;
          {' '}otherwise, import the files again.
        </Alert>
        <Group justify="flex-end">
          <Button
            variant="light"
            leftSection={<IconRefresh size={15} />}
            onClick={onBack}
          >
            Back to import
          </Button>
        </Group>
      </Stack>
    </Paper>
  );
}
