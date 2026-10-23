import { Alert, Button, Group, Stack, Text } from '@mantine/core';
import { IconAlertTriangle } from '@tabler/icons-react';
import type { CaseMeta } from '../api/types';

interface CaseWarningsProps {
  meta: CaseMeta | null;
  importWarningDismissed: boolean;
  ingestionWarningDismissed: boolean;
  onDismissImportWarning: () => void;
  onDismissIngestionWarning: () => void;
  onShowUnparsedRecords: () => void;
}

// Warnings about the case as a whole, above the Timeline's evidence table:
// network receiver diagnostics, import warnings, legacy import losses and
// skipped input files. App owns the dismissals so they survive view switches.
export function CaseWarnings({
  meta,
  importWarningDismissed,
  ingestionWarningDismissed,
  onDismissImportWarning,
  onDismissIngestionWarning,
  onShowUnparsedRecords,
}: CaseWarningsProps) {
  const unparsedImportRecords = meta?.fallback_lines || 0;
  const importRecordsNeedingReview = Math.max(
    meta?.import_diagnostics || 0,
    unparsedImportRecords,
  );
  const recordsImportedWithWarnings = Math.max(
    0,
    importRecordsNeedingReview - unparsedImportRecords,
  );
  const hasCurrentImportWarnings = importRecordsNeedingReview > 0;
  const hasLegacyUnpreservedErrors = Boolean(
    meta &&
    meta.parse_errors > 0 &&
    importRecordsNeedingReview === 0,
  );
  const networkIngestion = meta?.ingestion?.network_received ? meta.ingestion : null;
  const networkIngestionHealth = networkIngestion?.ingestion_health ?? networkIngestion?.health;
  const networkRejectedRecords = networkIngestion?.rejected_records
    ?? networkIngestion?.rejected
    ?? 0;
  const networkIngestionNeedsReview = Boolean(
    networkIngestion
    && networkIngestion.lifecycle !== 'open'
    && networkIngestion.lifecycle !== 'finalizing'
    && (
      (networkIngestionHealth !== undefined && networkIngestionHealth !== 'healthy')
      || networkRejectedRecords > 0
    ),
  );

  return (
    <>
      {networkIngestion && networkIngestionNeedsReview && !ingestionWarningDismissed ? (
        <Alert
          variant="light"
          color="forensicYellow"
          icon={<IconAlertTriangle size={16} />}
          title="Network receiver diagnostics need review"
          withCloseButton
          closeButtonLabel="Dismiss network ingestion warning"
          onClose={onDismissIngestionWarning}
          m="xs"
          py="xs"
        >
          <Stack gap={3}>
            {networkIngestionHealth !== 'healthy' ? (
              <Text size="sm">
                {networkIngestionHealth === 'failed'
                  ? 'THOR Lens recorded a receiver error while collecting this case.'
                  : networkIngestionHealth === 'degraded'
                    ? 'Some received records need attention.'
                    : 'Receiver health could not be verified.'}
              </Text>
            ) : null}
            {networkRejectedRecords > 0 ? (
              <Text size="sm">
                {networkRejectedRecords.toLocaleString()} received {networkRejectedRecords === 1 ? 'record needs' : 'records need'} review.
              </Text>
            ) : null}
          </Stack>
        </Alert>
      ) : null}

      {meta && hasCurrentImportWarnings && !importWarningDismissed && (
        <Alert
          variant="light"
          color="forensicYellow"
          icon={<IconAlertTriangle size={16} />}
          title="Import completed with warnings"
          withCloseButton
          closeButtonLabel="Dismiss import warning"
          onClose={onDismissImportWarning}
          m="xs"
          py="xs"
        >
          <Group justify="space-between" gap="sm" align="flex-end">
            <span>
              <strong>{importRecordsNeedingReview}</strong>{' '}
              {importRecordsNeedingReview === 1 ? 'record needs' : 'records need'} review.{' '}
              {unparsedImportRecords > 0 && (
                <>
                  <strong>{unparsedImportRecords}</strong>{' '}
                  {unparsedImportRecords === 1 ? 'record could' : 'records could'} not be parsed,
                  but {unparsedImportRecords === 1 ? 'its' : 'their'} raw content was preserved as{' '}
                  {unparsedImportRecords === 1 ? 'an “Unparsed input record”' : '“Unparsed input records”'}.{' '}
                </>
              )}
              {recordsImportedWithWarnings > 0 && (
                <>
                  <strong>{recordsImportedWithWarnings}</strong>{' '}
                  {recordsImportedWithWarnings === 1 ? 'record was' : 'records were'} imported
                  with missing or invalid fields.{' '}
                </>
              )}
              No source records were discarded. Review{' '}
              <strong>{meta.parse_error_report || 'import_diagnostics.jsonl'}</strong> for details.
            </span>
            {unparsedImportRecords > 0 && (
              <Button
                size="compact-xs"
                variant="light"
                color="forensicYellow"
                onClick={onShowUnparsedRecords}
                style={{ flexShrink: 0 }}
              >
                Show unparsed records
              </Button>
            )}
          </Group>
        </Alert>
      )}

      {/* Legacy cases imported before lossless fallback records were introduced. */}
      {meta && hasLegacyUnpreservedErrors && !importWarningDismissed && (
		<Alert
		  variant="light"
		  color="forensicRed"
		  icon={<IconAlertTriangle size={16} />}
		  title="This legacy import may have lost source records"
		  withCloseButton
		  closeButtonLabel="Dismiss legacy import warning"
		  onClose={onDismissImportWarning}
		  m="xs"
		  py="xs"
		>
		  {meta.parse_errors} source {meta.parse_errors === 1 ? 'record was' : 'records were'} not
		  imported or preserved. Review{' '}
		  {meta.parse_error_report || 'parse_errors.jsonl'} before relying on this legacy case.
		</Alert>
      )}

      {meta?.skipped_files && meta.skipped_files.length > 0 && (
        <Alert
          variant="light"
          color="forensicRed"
          icon={<IconAlertTriangle size={16} />}
          m="xs"
          py="xs"
        >
          {meta.skipped_files.length} input file(s) were skipped because their format could not be
          detected.
        </Alert>
      )}
    </>
  );
}
