import {
  ActionIcon,
  Alert,
  Box,
  Button,
  Collapse,
  Group,
  Paper,
  ScrollArea,
  Stack,
  Text,
  TextInput,
  ThemeIcon,
  Title,
  UnstyledButton,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconAlertTriangle,
  IconBriefcase,
  IconChevronDown,
  IconClock,
  IconFile,
  IconFileImport,
  IconFolderOff,
  IconTrash,
  IconUpload,
} from '@tabler/icons-react';
import { useEffect, useRef, useState } from 'react';
import type { CaseSummary } from '../api/types';
import type { ImportRequest } from '../hooks/useImportJob';
import type { ImportSelection } from '../hooks/useImportSelection';
import { formatBytes } from '../utils/format';
import type { ImportFormErrors } from '../utils/importFlow';
import { MAX_IMPORT_FILES, duplicateLogicalSources } from '../utils/setupImport';
import { RoleAlert } from './RoleAlert';
import { tourAnchor } from '../tour/tours';

interface ImportFormProps {
  selection: ImportSelection;
  // The open case: nothing can be imported while there is one.
  activeServiceCase: CaseSummary | null;
  formErrors: ImportFormErrors;
  // The service is asked whether an import can start.
  checkingImportAvailability: boolean;
  // Shows why the selection cannot be submitted.
  rejectSubmission: (message: string) => void;
  // Checks the service and uploads the request. Resolves to the form errors
  // of a refused upload, or null.
  onSubmit: (request: ImportRequest) => Promise<Partial<ImportFormErrors> | null>;
}

/**
 * The form of a browser import: the files the analyst chooses or drops, the
 * case name and the log timezone. A selection the server would reject is
 * refused before the service is asked.
 */
export function ImportForm({
  selection,
  activeServiceCase,
  formErrors: { submitError, caseNameError, logTimezoneError },
  checkingImportAvailability,
  rejectSubmission,
  onSubmit,
}: ImportFormProps) {
  const caseNameInputRef = useRef<HTMLInputElement>(null);
  const [dragActive, setDragActive] = useState(false);
  const {
    fileInputRef,
    files,
    caseName,
    logTimezone,
    advancedOpen,
    setAdvancedOpen,
    addFiles,
    removeFile,
    clearFiles,
    editCaseName,
    editLogTimezone,
  } = selection;
  const importBlocked = activeServiceCase !== null;
  const selectedBytes = files.reduce((total, file) => total + file.size, 0);
  const duplicateSourceGroups = duplicateLogicalSources(files);
  const emptyFiles = files.filter((file) => file.size === 0);
  const tooManyFiles = files.length > MAX_IMPORT_FILES;

  const startImport = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const trimmedCaseName = caseName.trim();
    if (files.length === 0) {
      rejectSubmission('Choose at least one THOR log file first.');
      return;
    }
    if (emptyFiles.length > 0) {
      rejectSubmission('Remove empty files before starting the import.');
      return;
    }
    if (duplicateSourceGroups.length > 0) {
      rejectSubmission('Remove duplicate logical sources before starting the import.');
      return;
    }
    if (tooManyFiles) {
      rejectSubmission(`Select no more than ${MAX_IMPORT_FILES} files for one browser import.`);
      return;
    }
    if (!trimmedCaseName) {
      rejectSubmission('Enter a name for the case.');
      return;
    }

    const refusal = await onSubmit({
      files: [...files],
      caseName: trimmedCaseName,
      logTimezone: logTimezone.trim() || 'Local',
    });
    // A refused timezone is in the advanced settings: show them.
    if (refusal?.logTimezoneError) setAdvancedOpen(true);
  };

  // A refused name is fixed in its field: return the focus there once the
  // form is back.
  useEffect(() => {
    if (caseNameError) caseNameInputRef.current?.focus();
  }, [caseNameError]);

  return (
    <Box component="section">
      <form onSubmit={(event) => void startImport(event)}>
        <Stack gap="lg">
          <Box>
            <Group gap="sm" mb={5}>
              <ThemeIcon variant="light" color="forensicBlue" size="lg">
                <IconFileImport size={18} />
              </ThemeIcon>
              <Title order={2} size="h3" tabIndex={-1} data-import-focus>Import THOR evidence</Title>
            </Group>
            <Text size="sm" c="dimmed">
              Choose a THOR Audit Trail or standard THOR log. Optionally add more files
              to compare hosts in one case.
            </Text>
          </Box>

          {activeServiceCase ? (
            <RoleAlert color="orange" icon={<IconFolderOff size={16} />} role="status">
              Import is paused while case{' '}
              <Text component="span" inherit fw={700}>{activeServiceCase.name}</Text>{' '}
              is open. Use the controls above to return to its analysis or close it for the
              entire service.
            </RoleAlert>
          ) : null}

          <input
            ref={fileInputRef}
            type="file"
            multiple
            disabled={importBlocked}
            accept=".jsonl,.json,.log,.gz,.zst,.zstd,application/json,application/x-ndjson,application/gzip,application/zstd"
            onChange={(event) => {
              if (event.currentTarget.files) addFiles(event.currentTarget.files);
              event.currentTarget.value = '';
            }}
            style={{ display: 'none' }}
            aria-hidden="true"
            tabIndex={-1}
          />
          <UnstyledButton
            type="button"
            className="setup-dropzone"
            disabled={importBlocked}
            data-active={dragActive || undefined}
            onClick={() => {
              if (!importBlocked) fileInputRef.current?.click();
            }}
            onDragEnter={(event) => {
              event.preventDefault();
              if (importBlocked) return;
              setDragActive(true);
            }}
            onDragOver={(event) => {
              event.preventDefault();
              event.dataTransfer.dropEffect = importBlocked ? 'none' : 'copy';
            }}
            onDragLeave={(event) => {
              const nextTarget = event.relatedTarget;
              if (!(nextTarget instanceof Node) || !event.currentTarget.contains(nextTarget)) {
                setDragActive(false);
              }
            }}
            onDrop={(event) => {
              event.preventDefault();
              setDragActive(false);
              if (importBlocked) return;
              addFiles(event.dataTransfer.files);
            }}
            aria-describedby="audit-file-help"
            {...tourAnchor('start-import')}
          >
            <Stack align="center" gap="xs">
              <ThemeIcon size={48} radius="xl" variant="light" color={files.length ? 'forensicGreen' : 'forensicBlue'}>
                {files.length ? <IconFile size={24} /> : <IconUpload size={24} />}
              </ThemeIcon>
              <Text fw={600}>{files.length ? 'Add more files or drop them here' : 'Choose a log or drop it here'}</Text>
              <Text id="audit-file-help" size="xs" c="dimmed">
                JSONL, JSON or LOG, including GZ and Zstandard (.zst/.zstd) · add more files to compare hosts in one case
              </Text>
            </Stack>
          </UnstyledButton>

          {files.length ? (
            <Paper p="sm" bg="dark.8" withBorder>
              <Group justify="space-between" align="flex-start" mb="sm">
                <Box>
                  <Text size="sm" fw={600}>
                    {files.length} {files.length === 1 ? 'file' : 'files'} selected
                  </Text>
                  <Text size="xs" c="dimmed">
                    {formatBytes(selectedBytes)} total
                    {files.length === 1
                      ? ' · imported into this case'
                      : ' · imported together into this case'}
                  </Text>
                </Box>
                <Button
                  type="button"
                  variant="subtle"
                  color="gray"
                  size="compact-xs"
                  onClick={clearFiles}
                  disabled={importBlocked}
                >
                  Clear all
                </Button>
              </Group>
              <ScrollArea.Autosize mah={220} type="auto" offsetScrollbars scrollbars="y">
                <Stack gap={6} role="list" aria-label="Files selected for this case">
                  {files.map((selectedFile, index) => (
                    <Paper
                      key={`${selectedFile.name}-${selectedFile.size}-${selectedFile.lastModified}-${index}`}
                      p="xs"
                      bg="dark.7"
                      withBorder
                      role="listitem"
                    >
                      <Group justify="space-between" wrap="nowrap" gap="sm">
                        <Group wrap="nowrap" gap="xs" style={{ minWidth: 0 }}>
                          <IconFile size={16} style={{ flexShrink: 0 }} />
                          <Box style={{ minWidth: 0 }}>
                            <Text size="sm" truncate title={selectedFile.name}>{selectedFile.name}</Text>
                            <Text size="xs" c="dimmed">{formatBytes(selectedFile.size)}</Text>
                          </Box>
                        </Group>
                        <ActionIcon
                          type="button"
                          variant="subtle"
                          color="red"
                          onClick={() => removeFile(index)}
                          disabled={importBlocked}
                          aria-label={`Remove ${selectedFile.name}`}
                        >
                          <IconTrash size={15} />
                        </ActionIcon>
                      </Group>
                    </Paper>
                  ))}
                </Stack>
              </ScrollArea.Autosize>
            </Paper>
          ) : null}

          {duplicateSourceGroups.length ? (
            <Alert color="orange" icon={<IconAlertTriangle size={16} />} role="alert">
              <Text size="sm" fw={600}>Remove duplicate source files before importing.</Text>
              <Text size="xs" mt={3}>
                A plain log and its compressed copies (.gz, .zst or .zstd) count as the same source; importing more than one would duplicate evidence.
              </Text>
              <Box component="ul" pl="lg" mt="xs" style={{ fontSize: 'var(--mantine-font-size-xs)' }}>
                {duplicateSourceGroups.map((group) => (
                  <li key={group.logicalName.toLowerCase()}>
                    <Text component="span" size="xs" fw={600}>{group.logicalName}</Text>
                    {`: ${group.fileNames.join(', ')}`}
                  </li>
                ))}
              </Box>
            </Alert>
          ) : null}

          {tooManyFiles ? (
            <Alert color="orange" icon={<IconAlertTriangle size={16} />} role="alert">
              A browser import can contain at most {MAX_IMPORT_FILES} files. Remove{' '}
              {files.length - MAX_IMPORT_FILES} before importing this case.
            </Alert>
          ) : null}

          {emptyFiles.length ? (
            <Alert color="orange" icon={<IconAlertTriangle size={16} />} role="alert">
              Empty files cannot be imported. Remove: {emptyFiles.map((file) => file.name).join(', ')}.
            </Alert>
          ) : null}

          <TextInput
            label="Case name"
            description={files.length > 1
              ? 'THOR Lens combines the selected files in one case folder with this name.'
              : 'THOR Lens creates a case folder with this name.'}
            ref={caseNameInputRef}
            value={caseName}
            onChange={(event) => editCaseName(event.currentTarget.value)}
            error={caseNameError}
            placeholder="investigation-name"
            required
            disabled={importBlocked}
            autoComplete="off"
            leftSection={<IconBriefcase size={15} />}
          />

          <Box>
            <Button
              type="button"
              variant="subtle"
              color="gray"
              disabled={importBlocked}
              rightSection={(
                <IconChevronDown
                  size={14}
                  style={{ transform: advancedOpen ? 'rotate(180deg)' : undefined }}
                />
              )}
              onClick={() => setAdvancedOpen((open) => !open)}
              aria-expanded={advancedOpen}
              aria-controls="advanced-import-settings"
            >
              Advanced settings
            </Button>
            <Collapse in={advancedOpen}>
              <Box id="advanced-import-settings" pt="xs">
                <TextInput
                  label="Log timezone"
                  description="Used only for timestamps without an explicit offset. Enter Local, UTC or an IANA timezone such as Europe/Berlin."
                  value={logTimezone}
                  onChange={(event) => editLogTimezone(event.currentTarget.value)}
                  error={logTimezoneError}
                  required
                  disabled={importBlocked}
                  leftSection={<IconClock size={15} />}
                />
              </Box>
            </Collapse>
          </Box>

          {submitError ? (
            <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
              {submitError}
            </Alert>
          ) : null}

          <Button
            type="submit"
            size="sm"
            loading={checkingImportAvailability}
            disabled={importBlocked
              || checkingImportAvailability
              || files.length === 0
              || duplicateSourceGroups.length > 0
              || emptyFiles.length > 0
              || tooManyFiles
              || !caseName.trim()}
            leftSection={<IconFileImport size={16} />}
            style={{ alignSelf: 'flex-start' }}
          >
            Import and create case
          </Button>
        </Stack>
      </form>
    </Box>
  );
}
