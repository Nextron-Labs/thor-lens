import { useEffect, useMemo, useState } from 'react';
import {
  Alert,
  Badge,
  Box,
  Button,
  Group,
  Loader,
  Modal,
  Stack,
  Text,
  TextInput,
  Tooltip,
} from '@mantine/core';
import { IconArrowsExchange, IconNetwork, IconRefresh, IconSearch } from '@tabler/icons-react';
import * as api from '../api/client';
import type { CaseSummary, MCPInfo } from '../api/types';
import {
  caseCreated,
  caseLastOpened,
  caseMatches,
  caseRecords,
  sortCases,
} from '../utils/caseListing';
import { formatCount } from '../utils/format';
import { readableError } from '../utils/setupImport';
import { CaseCloseImpact } from './CaseCloseImpact';
import { CaseFactLine } from './CaseList';

// The switch list is short: the most recently opened cases. With more, a
// search finds the others.
const SHORT_LIST_LENGTH = 8;

interface SwitchCaseModalProps {
  opened: boolean;
  caseName: string;
  mcpInfo?: MCPInfo;
  refreshingServiceState: boolean;
  serviceStateRefreshError: string | null;
  onClose: () => void;
  // Closes the current case and opens the named one. It rejects only while
  // the current case is still open, with the reason.
  onSwitch: (caseName: string) => Promise<void>;
}

/**
 * Switch case… in the header's case menu: the other stored cases, the most
 * recently opened first, each opened in one step after the current case is
 * closed. It says what closing stops, as the Close case dialog does.
 */
export function SwitchCaseModal({
  opened,
  caseName,
  mcpInfo,
  refreshingServiceState,
  serviceStateRefreshError,
  onClose,
  onSwitch,
}: SwitchCaseModalProps) {
  const [cases, setCases] = useState<CaseSummary[] | null>(null);
  const [receiverCaseName, setReceiverCaseName] = useState('');
  const [loadError, setLoadError] = useState<string | null>(null);
  const [loadVersion, setLoadVersion] = useState(0);
  const [query, setQuery] = useState('');
  const [switchingTo, setSwitchingTo] = useState<string | null>(null);
  const [switchError, setSwitchError] = useState<string | null>(null);

  useEffect(() => {
    if (!opened) return undefined;
    const controller = new AbortController();
    setCases(null);
    setLoadError(null);
    setSwitchError(null);
    setQuery('');
    void api.getCases(controller.signal)
      .then(setCases)
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        setLoadError(readableError(error));
      });
    // The receiver's case is marked, as on the setup page. Without the
    // service state the list still works, unmarked.
    void api.getAppState(controller.signal)
      .then((appState) => setReceiverCaseName(
        (appState.ingestion?.session?.case_name ?? appState.ingestion?.case_name ?? '').trim().toLowerCase(),
      ))
      .catch(() => {
        if (!controller.signal.aborted) setReceiverCaseName('');
      });
    return () => controller.abort();
  }, [opened, loadVersion]);

  const otherCases = useMemo(
    () => sortCases((cases ?? []).filter((stored) => stored.name !== caseName), 'opened'),
    [cases, caseName],
  );
  const searchable = otherCases.length > SHORT_LIST_LENGTH;
  const shownCases = otherCases
    .filter((stored) => caseMatches(stored, searchable ? query : ''))
    .slice(0, SHORT_LIST_LENGTH);
  const switching = switchingTo !== null;

  const switchTo = async (target: string) => {
    if (switching) return;
    setSwitchingTo(target);
    setSwitchError(null);
    try {
      // On success the case shell is replaced, and this dialog with it.
      await onSwitch(target);
    } catch (error: unknown) {
      setSwitchError(readableError(error));
      setSwitchingTo(null);
    }
  };

  return (
    <Modal
      opened={opened}
      onClose={() => {
        if (!switching) onClose();
      }}
      title="Switch case"
      centered
      size="lg"
      closeOnClickOutside={!switching}
      closeOnEscape={!switching}
      withCloseButton={!switching}
    >
      <Stack gap="md">
        <CaseCloseImpact
          caseName={caseName}
          mcpInfo={mcpInfo}
          refreshing={refreshingServiceState}
          refreshError={serviceStateRefreshError}
          lead="Switching closes the current case first."
        />
        {mcpInfo?.binding_mode === 'receiver' ? (
          <Text size="sm" c="dimmed">
            The network receiver keeps collecting into this case, but it is not reopened
            automatically until the service restarts. Switch back to it here.
          </Text>
        ) : null}

        <Stack gap="xs">
          <Text fw={600} size="sm">Open instead</Text>
          {cases === null && !loadError ? (
            <Group gap="xs" role="status">
              <Loader size={14} />
              <Text size="sm" c="dimmed">Loading cases…</Text>
            </Group>
          ) : loadError ? (
            <Alert color="red" role="alert">
              <Stack gap="xs">
                <Text size="sm">The other cases could not be loaded: {loadError}</Text>
                <Button
                  size="xs"
                  variant="light"
                  color="red"
                  leftSection={<IconRefresh size={14} />}
                  onClick={() => setLoadVersion((version) => version + 1)}
                  style={{ alignSelf: 'flex-start' }}
                >
                  Try again
                </Button>
              </Stack>
            </Alert>
          ) : otherCases.length === 0 ? (
            <Text size="sm" c="dimmed">No other case is stored in the cases folder.</Text>
          ) : (
            <>
              {searchable ? (
                <TextInput
                  type="search"
                  aria-label="Search cases"
                  placeholder="Search by case, host or file"
                  leftSection={<IconSearch size={14} />}
                  value={query}
                  onChange={(event) => setQuery(event.currentTarget.value)}
                  disabled={switching}
                />
              ) : null}
              {shownCases.length === 0 ? (
                <Text size="sm" c="dimmed">No case matches “{query.trim()}”.</Text>
              ) : (
                // An explicit role: Safari drops the list role of a list
                // without bullets.
                <Stack
                  component="ul"
                  role="list"
                  gap={6}
                  aria-label="Other cases"
                  style={{ listStyle: 'none', margin: 0, padding: 0 }}
                >
                  {shownCases.map((stored) => {
                    const receiverBound = receiverCaseName !== ''
                      && stored.name.trim().toLowerCase() === receiverCaseName;
                    const recency = caseLastOpened(stored) ?? caseCreated(stored);
                    return (
                      <Box
                        component="li"
                        key={stored.name}
                        px="sm"
                        py={8}
                        style={{
                          border: '1px solid var(--mantine-color-dark-4)',
                          borderRadius: 'var(--mantine-radius-sm)',
                        }}
                      >
                        <Group justify="space-between" wrap="nowrap" gap="sm">
                          <Box style={{ minWidth: 0, flex: 1 }}>
                            {/* On a narrow screen a long name wraps rather than being
                                cut, so similar names stay apart, and the badge moves
                                below it. */}
                            <Group gap={6} wrap="wrap" style={{ minWidth: 0 }}>
                              <Text fw={600} size="sm" style={{ overflowWrap: 'anywhere' }}>
                                {stored.name}
                              </Text>
                              {receiverBound ? (
                                <Tooltip label="The configured network receiver collects into this case." withArrow>
                                  <Badge
                                    size="xs"
                                    variant="light"
                                    color="cyan"
                                    leftSection={<IconNetwork size={10} />}
                                    style={{ flexShrink: 0 }}
                                  >
                                    Network receiver
                                  </Badge>
                                </Tooltip>
                              ) : null}
                            </Group>
                            <CaseFactLine
                              facts={recency ? [caseRecords(stored), recency] : [caseRecords(stored)]}
                            />
                          </Box>
                          <Button
                            size="xs"
                            variant="light"
                            color="forensicPurple"
                            leftSection={<IconArrowsExchange size={14} />}
                            loading={switchingTo === stored.name}
                            disabled={switching}
                            onClick={() => void switchTo(stored.name)}
                            aria-label={`Switch to case ${stored.name}`}
                            style={{ flexShrink: 0 }}
                          >
                            Switch
                          </Button>
                        </Group>
                      </Box>
                    );
                  })}
                </Stack>
              )}
              {searchable && query.trim() === '' ? (
                <Text size="xs" c="dimmed">
                  The {SHORT_LIST_LENGTH} most recently opened of {formatCount(otherCases.length)} other
                  cases. Search to find the others.
                </Text>
              ) : null}
            </>
          )}
        </Stack>

        {switchError ? (
          <Alert color="red" role="alert">
            The case could not be switched: {switchError}
          </Alert>
        ) : null}

        <Group justify="flex-end">
          <Button variant="default" onClick={onClose} disabled={switching}>
            Keep case open
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
