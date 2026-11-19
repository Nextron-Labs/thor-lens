import {
  ActionIcon,
  Alert,
  Badge,
  Box,
  Button,
  Group,
  Loader,
  NativeSelect,
  Paper,
  Stack,
  Text,
  TextInput,
  ThemeIcon,
  Title,
  Tooltip,
} from '@mantine/core';
import {
  IconAlertCircle,
  IconAlertTriangle,
  IconCheck,
  IconDatabase,
  IconFileImport,
  IconFolderOpen,
  IconNetwork,
  IconRefresh,
  IconSearch,
  IconTags,
  IconTrash,
  IconX,
} from '@tabler/icons-react';
import { Fragment, useMemo, useState, type Ref } from 'react';
import type { CaseSummary } from '../api/types';
import {
  CASE_SORT_OPTIONS,
  caseAnnotationStatus,
  caseFacts,
  caseMatches,
  sortCases,
  type CaseSort,
} from '../utils/caseListing';
import { formatCount } from '../utils/format';
import { deriveHostCoverage } from '../utils/hostCoverage';
import { scanState } from '../utils/ingestScan';
import { CaseSystemDetails } from './CaseSystemDetails';
import { RoleAlert } from './RoleAlert';

export interface CaseRemovalNotice {
  kind: 'success' | 'warning';
  message: string;
}

/** Facts about a case on one line, each kept whole when the line wraps. */
export function CaseFactLine({ facts }: { facts: string[] }) {
  return (
    <Text size="xs" c="dimmed">
      {facts.map((fact, index) => (
        <Fragment key={fact}>
          {index > 0 ? ' · ' : null}
          <span style={{ whiteSpace: 'nowrap' }}>{fact}</span>
        </Fragment>
      ))}
    </Text>
  );
}

interface CaseActions {
  // The lower-cased name of the receiver's case, which cannot be deleted.
  receiverBoundCaseName: string;
  // The case being opened, if any; no other case can be opened meanwhile.
  activatingCase: string | null;
  removingCase: boolean;
  // A case is open: no other case can be opened or deleted.
  importBlocked: boolean;
  onOpenCase: (existingCase: CaseSummary) => void;
  onRemoveCase: (existingCase: CaseSummary) => void;
}

interface CaseListItemProps extends CaseActions {
  existingCase: CaseSummary;
}

function CaseListItem({
  existingCase,
  receiverBoundCaseName,
  activatingCase,
  removingCase,
  importBlocked,
  onOpenCase,
  onRemoveCase,
}: CaseListItemProps) {
  const networkIngestion = existingCase.ingestion?.network_received
    ? existingCase.ingestion
    : null;
  const networkCompletionConfirmed = networkIngestion?.completeness === 'reported_complete'
    && networkIngestion?.coverage === 'count_consistent';
  const ingestionLifecycle = networkIngestion?.lifecycle;
  const hostCoverage = deriveHostCoverage(networkIngestion?.scans ?? [], [], {
    identifiedScans: networkIngestion?.identified_scans,
    unidentifiedRecords: networkIngestion?.unidentified_records,
  });
  const receivingScanCount = (networkIngestion?.scans ?? []).filter(
    (scan) => scanState(scan, ingestionLifecycle) === 'receiving',
  ).length;
  const completeScanCount = (networkIngestion?.scans ?? []).filter(
    (scan) => scanState(scan, ingestionLifecycle) === 'complete',
  ).length;
  const receiverBound = receiverBoundCaseName !== ''
    && existingCase.name.trim().toLowerCase() === receiverBoundCaseName;
  const caseOrigin = networkIngestion
    ? {
        label: 'Network receiver',
        color: 'cyan',
        icon: <IconNetwork size={11} />,
        description: 'Created from THOR records received through the network receiver.',
      }
    : {
        label: 'File import',
        color: 'forensicPurple',
        icon: <IconFileImport size={11} />,
        description: 'Created from one or more log files imported into THOR Lens.',
      };
  const networkCaseStatus = ingestionLifecycle === 'open'
    ? { label: 'Open for receiving', color: 'cyan' }
    : ingestionLifecycle === 'finalizing'
      ? { label: 'Sealing', color: 'blue' }
      : hostCoverage.state === 'complete'
        ? { label: 'Sealed · host coverage complete', color: 'green' }
        : hostCoverage.state === 'partial'
          ? { label: 'Sealed · partial host coverage', color: 'orange' }
          : networkCompletionConfirmed
            ? { label: 'Sealed · complete', color: 'green' }
            : { label: 'Sealed · partial', color: 'orange' };
  const retainedAttemptCount = hostCoverage.retainedIncompleteAttemptCount;
  const annotationStatus = caseAnnotationStatus(existingCase);
  const showRetainedAttemptStatus = Boolean(networkIngestion)
    && ingestionLifecycle !== 'open'
    && ingestionLifecycle !== 'finalizing'
    && hostCoverage.state !== 'unknown'
    && retainedAttemptCount > 0;
  return (
    <Paper
      p="sm"
      bg="dark.7"
      withBorder
      role="listitem"
      style={{
        minWidth: 0,
        overflow: 'hidden',
        borderLeft: `3px solid var(--mantine-color-${caseOrigin.color}-6)`,
      }}
    >
      {/* The actions move below the facts when the card is too narrow for both. */}
      <Group justify="space-between" wrap="wrap" align="center" gap="sm" style={{ minWidth: 0 }}>
        <Box style={{ minWidth: 0, flex: '1 1 16rem' }}>
          <Group gap={6} wrap="wrap">
            <Tooltip label={caseOrigin.description} withArrow>
              <Badge
                size="xs"
                variant="outline"
                color={caseOrigin.color}
                leftSection={caseOrigin.icon}
              >
                {caseOrigin.label}
              </Badge>
            </Tooltip>
            {networkIngestion ? (
              <Tooltip
                label={hostCoverage.state !== 'unknown'
                  ? `${hostCoverage.coveredHostCount}/${hostCoverage.observedHostCount} observed hosts have a completed scan.`
                  : undefined}
                disabled={hostCoverage.state === 'unknown'}
                withArrow
              >
                <Badge size="xs" variant="light" color={networkCaseStatus.color}>
                  {networkCaseStatus.label}
                </Badge>
              </Tooltip>
            ) : null}
            {annotationStatus ? (
              <Tooltip label={annotationStatus.detail} withArrow multiline maw={320}>
                <Badge
                  size="xs"
                  variant={annotationStatus.untouched ? 'outline' : 'light'}
                  color={annotationStatus.untouched ? 'gray' : 'forensicPurple'}
                  leftSection={<IconTags size={10} />}
                  aria-label={`${annotationStatus.label}: ${annotationStatus.detail}`}
                >
                  {annotationStatus.label}
                </Badge>
              </Tooltip>
            ) : null}
            {showRetainedAttemptStatus ? (
              <Tooltip
                label={retainedAttemptCount === 1
                  ? 'The affected host also has at least one completed scan.'
                  : 'Every affected host also has at least one completed scan.'}
                withArrow
              >
                <Badge size="xs" variant="light" color="orange">
                  {retainedAttemptCount} incomplete {retainedAttemptCount === 1 ? 'attempt' : 'attempts'} retained
                </Badge>
              </Tooltip>
            ) : null}
          </Group>
          <Text fw={600} mt={5} truncate title={existingCase.name}>
            {existingCase.name}
          </Text>
          <Group gap="xs" mt={4}>
            <CaseFactLine facts={caseFacts(existingCase)} />
            {(ingestionLifecycle === 'open' || ingestionLifecycle === 'finalizing')
              && (receivingScanCount > 0 || completeScanCount > 0) ? (
                <Text size="xs" c="cyan.3">
                  · {completeScanCount} complete · {receivingScanCount} receiving
                </Text>
              ) : null}
          </Group>
          {existingCase.source_files?.length ? (
            <Text size="xs" c="dimmed" mt={3} truncate>
              {existingCase.source_files.join(', ')}
            </Text>
          ) : null}
        </Box>
        <Group gap="xs" wrap="nowrap" style={{ flexShrink: 0 }}>
          <Button
            variant="light"
            color="forensicPurple"
            style={{ flexShrink: 0 }}
            leftSection={<IconFolderOpen size={14} />}
            loading={activatingCase === existingCase.name}
            disabled={importBlocked || activatingCase !== null || removingCase}
            onClick={() => onOpenCase(existingCase)}
            aria-label={`Open case ${existingCase.name}`}
          >
            Open
          </Button>
          <Tooltip
            label={receiverBound
              ? 'This case belongs to the configured network receiver and cannot be deleted while the receiver is bound to it.'
              : 'Delete case'}
          >
            <ActionIcon
              variant="light"
              color="red"
              size={30}
              disabled={importBlocked || activatingCase !== null || removingCase || receiverBound}
              onClick={() => onRemoveCase(existingCase)}
              aria-label={receiverBound
                ? `Case ${existingCase.name} is bound to the network receiver and cannot be deleted`
                : `Delete case ${existingCase.name}`}
            >
              <IconTrash size={16} />
            </ActionIcon>
          </Tooltip>
        </Group>
      </Group>
      <CaseSystemDetails
        key={`${existingCase.name}:${existingCase.import_time ?? ''}`}
        caseName={existingCase.name}
        hostnames={existingCase.hostnames}
      />
    </Paper>
  );
}

interface CaseListProps extends CaseActions {
  cases: CaseSummary[];
  casesLoading: boolean;
  casesError: string | null;
  caseRemovalNotice: CaseRemovalNotice | null;
  caseRemovalNoticeRef: Ref<HTMLDivElement>;
  onRetry: () => void;
}

/** The "Open case" tab: the stored cases, each with Open and Delete. */
export function CaseList({
  cases,
  casesLoading,
  casesError,
  caseRemovalNotice,
  caseRemovalNoticeRef,
  onRetry,
  ...actions
}: CaseListProps) {
  const [query, setQuery] = useState('');
  const [sort, setSort] = useState<CaseSort>('opened');
  const shownCases = useMemo(
    () => sortCases(cases.filter((existingCase) => caseMatches(existingCase, query)), sort),
    [cases, query, sort],
  );
  const searching = query.trim() !== '';
  return (
    <Paper component="section" p={{ base: 'md', sm: 'xl' }} withBorder shadow="md">
        <Stack gap="lg">
          <Box>
            <Group gap="sm" mb={5}>
              <ThemeIcon variant="light" color="forensicPurple" size="lg">
                <IconFolderOpen size={18} />
              </ThemeIcon>
              <Title order={2} size="h3">Open an existing case</Title>
            </Group>
            <Text size="sm" c="dimmed">
              Continue with a case already stored in the configured cases folder.
            </Text>
          </Box>

          {caseRemovalNotice ? (
            <RoleAlert
              ref={caseRemovalNoticeRef}
              color={caseRemovalNotice.kind === 'success' ? 'green' : 'yellow'}
              icon={caseRemovalNotice.kind === 'success'
                ? <IconCheck size={16} />
                : <IconAlertTriangle size={16} />}
              role="status"
              tabIndex={-1}
            >
              {caseRemovalNotice.message}
            </RoleAlert>
          ) : null}

          {casesLoading ? (
            <Group justify="center" py="xl" role="status">
              <Loader size="sm" />
              <Text size="sm" c="dimmed">Loading cases…</Text>
            </Group>
          ) : casesError ? (
            <Alert color="red" icon={<IconAlertCircle size={16} />} role="alert">
              <Stack gap="sm">
                <Text size="sm">{casesError}</Text>
                <Button
                  variant="light"
                  color="red"
                  leftSection={<IconRefresh size={14} />}
                  onClick={onRetry}
                >
                  Try again
                </Button>
              </Stack>
            </Alert>
          ) : cases.length === 0 ? (
            <Box py="xl" ta="center">
              <ThemeIcon size={44} radius="xl" variant="light" color="gray" mb="sm">
                <IconDatabase size={22} />
              </ThemeIcon>
              <Text fw={600}>No saved cases yet</Text>
              <Text size="sm" c="dimmed" mt={4}>
                Import a log to create the first case. You can add more files when needed.
              </Text>
            </Box>
          ) : (
            <Stack gap="sm">
              {cases.length > 1 ? (
                <Group gap="sm" align="flex-end" wrap="wrap">
                  <TextInput
                    type="search"
                    aria-label="Search cases"
                    placeholder="Search by case, host or file"
                    leftSection={<IconSearch size={14} />}
                    value={query}
                    onChange={(event) => setQuery(event.currentTarget.value)}
                    style={{ flex: '1 1 14rem' }}
                  />
                  <NativeSelect
                    label="Sort by"
                    data={CASE_SORT_OPTIONS.map(({ value, label }) => ({ value, label }))}
                    value={sort}
                    onChange={(event) => setSort(event.currentTarget.value as CaseSort)}
                    style={{ flex: '0 0 auto' }}
                  />
                </Group>
              ) : null}
              {searching && shownCases.length > 0 ? (
                <Text size="xs" c="dimmed">
                  Showing {formatCount(shownCases.length)} of {formatCount(cases.length)} cases
                </Text>
              ) : null}
              {shownCases.length === 0 ? (
                <Group gap="sm" py="md" justify="center" wrap="wrap">
                  <Text size="sm" c="dimmed">No case matches “{query.trim()}”.</Text>
                  <Button
                    size="xs"
                    variant="subtle"
                    color="gray"
                    leftSection={<IconX size={13} />}
                    onClick={() => setQuery('')}
                  >
                    Clear search
                  </Button>
                </Group>
              ) : (
                // The page scrolls; the list has no scroll box of its own.
                <Stack gap="xs" role="list" aria-label="Available cases" style={{ minWidth: 0 }}>
                  {shownCases.map((existingCase) => (
                    <CaseListItem key={existingCase.name} existingCase={existingCase} {...actions} />
                  ))}
                </Stack>
              )}
            </Stack>
          )}
        </Stack>
    </Paper>
  );
}
