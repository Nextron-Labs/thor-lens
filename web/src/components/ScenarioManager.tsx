import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Alert,
  Badge,
  Box,
  Button,
  Group,
  Loader,
  Modal,
  ScrollArea,
  SegmentedControl,
  Stack,
  Text,
  Textarea,
} from '@mantine/core';
import { useMediaQuery } from '@mantine/hooks';
import {
  IconAlertCircle,
  IconCheck,
  IconEdit,
  IconRefresh,
  IconX,
  IconDeviceFloppy,
} from '@tabler/icons-react';
import { getScenario, listScenarios, saveScenario } from '../api/agents';
import type { ScenarioInfo } from '../api/types';
import { useAgentsViewMemory } from '../hooks/useAgentsViewMemory';
import { ScenarioOverview } from './ScenarioOverview';

function scenarioFileName(path: string): string {
  return path.split(/[\\/]/).pop() || path;
}

// The built-in scenarios live in built-in/ of the scenario directory. The
// server keeps a backup of one before a save replaces it, the newest
// SCENARIO_BACKUPS_KEPT per scenario (scenarioBackupsKept on the server).
const SCENARIO_BACKUPS_KEPT = 5;

function isBuiltInScenario(path: string): boolean {
  return path.split('/')[0] === 'built-in';
}

// The server's answer to a save of a file that changed since it was loaded.
function isStaleSave(err: unknown): boolean {
  return err instanceof Error && /^API error: 409\b/.test(err.message);
}

// What discarding unsaved edits would do, while the analyst is asked.
type DiscardRequest = { kind: 'cancel' } | { kind: 'open'; path: string };

export function ScenarioManager() {
  // An unsaved edit survives a visit to another view in the view's memory:
  // the editor opens on it again, as it was left.
  const memory = useAgentsViewMemory();
  const [restored] = useState(() => memory.scenarioDraft);
  const [scenarios, setScenarios] = useState<ScenarioInfo[]>([]);
  const [selectedPath, setSelectedPath] = useState(restored?.path ?? '');
  const [content, setContent] = useState(restored?.content ?? '');
  const [savedContent, setSavedContent] = useState(restored?.loadedContent ?? '');
  // The hash of savedContent, which a save sends back.
  const [loadedHash, setLoadedHash] = useState(restored?.loadedHash ?? '');
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [loadingList, setLoadingList] = useState(true);
  const [loadingDocument, setLoadingDocument] = useState(false);
  const [saving, setSaving] = useState(false);
  const [editing, setEditing] = useState(restored !== null);
  const [error, setError] = useState<string | null>(null);
  // The last save was refused because the file changed on disk.
  const [staleSave, setStaleSave] = useState(false);
  const [discardRequest, setDiscardRequest] = useState<DiscardRequest | null>(null);
  const [documentError, setDocumentError] = useState<string | null>(null);
  const [loadedPath, setLoadedPath] = useState(restored?.path ?? '');
  const [savedMessage, setSavedMessage] = useState<string | null>(null);
  const [documentView, setDocumentView] = useState<'overview' | 'yaml'>(restored ? 'yaml' : 'overview');
  const stackedLayout = useMediaQuery('(max-width: 56em)') ?? false;
  const documentRequestId = useRef(0);
  // The restored draft is the document of its path: loading the file again
  // would replace the edits.
  const draftPath = useRef(restored?.path ?? null);

  const dirty = content !== savedContent;
  const selectedScenario = scenarios.find((scenario) => scenario.path === selectedPath);
  const documentReady = selectedPath !== '' && loadedPath === selectedPath;

  useEffect(() => {
    memory.scenarioDraft = editing && dirty && documentReady
      ? { path: selectedPath, content, loadedContent: savedContent, loadedHash }
      : null;
  }, [memory, editing, dirty, documentReady, selectedPath, content, savedContent, loadedHash]);

  const loadScenarioDocument = useCallback(async (path: string) => {
    const requestId = documentRequestId.current + 1;
    documentRequestId.current = requestId;
    draftPath.current = null;
    setStaleSave(false);

    if (!path) {
      setContent('');
      setSavedContent('');
      setLoadedHash('');
      setLoadedPath('');
      setDocumentError(null);
      setLoadingDocument(false);
      return;
    }

    setLoadingDocument(true);
    setError(null);
    setDocumentError(null);
    setSavedMessage(null);
    setLoadedPath('');
    try {
      const document = await getScenario(path);
      if (requestId !== documentRequestId.current) return;
      setContent(document.content);
      setSavedContent(document.content);
      setLoadedHash(document.hash ?? '');
      setLoadedPath(path);
      setEditing(false);
      setDocumentView('overview');
    } catch (err) {
      if (requestId !== documentRequestId.current) return;
      setContent('');
      setSavedContent('');
      setLoadedHash('');
      setLoadedPath('');
      setDocumentError(err instanceof Error ? err.message : 'Failed to load scenario');
    } finally {
      if (requestId === documentRequestId.current) {
        setLoadingDocument(false);
      }
    }
  }, []);

  const loadScenarioList = useCallback(async () => {
    setLoadingList(true);
    setError(null);
    try {
      const response = await listScenarios();
      const nextScenarios = response.scenarios || [];
      setScenarios(nextScenarios);
      setValidationErrors(response.errors || []);
      setSelectedPath((current) => {
        if (nextScenarios.some((scenario) => scenario.path === current)) {
          return current;
        }
        return nextScenarios[0]?.path || '';
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load scenarios');
    } finally {
      setLoadingList(false);
    }
  }, []);

  useEffect(() => {
    void loadScenarioList();
  }, [loadScenarioList]);

  useEffect(() => {
    if (draftPath.current === selectedPath) return undefined;
    void loadScenarioDocument(selectedPath);

    return () => {
      documentRequestId.current += 1;
    };
  }, [loadScenarioDocument, selectedPath]);

  const handleRefresh = async () => {
    if (editing && dirty) {
      setError('Save or cancel the current changes before refreshing scenarios.');
      return;
    }
    await loadScenarioList();
    if (selectedPath) {
      await loadScenarioDocument(selectedPath);
    }
  };

  const discardEdits = () => {
    setContent(savedContent);
    setEditing(false);
    setStaleSave(false);
    setError(null);
  };

  // Unsaved edits are discarded only after the analyst confirms it.
  const selectScenario = (path: string) => {
    if (path === selectedPath) return;
    if (editing && dirty) {
      setDiscardRequest({ kind: 'open', path });
      return;
    }
    setSelectedPath(path);
  };

  const cancelEditing = () => {
    if (dirty) {
      setDiscardRequest({ kind: 'cancel' });
      return;
    }
    discardEdits();
  };

  const confirmDiscard = () => {
    const request = discardRequest;
    setDiscardRequest(null);
    discardEdits();
    if (request?.kind === 'open') setSelectedPath(request.path);
  };

  const handleSave = async () => {
    if (!selectedPath) return;
    setSaving(true);
    setError(null);
    setStaleSave(false);
    setSavedMessage(null);
    try {
      const saved = await saveScenario(selectedPath, content, loadedHash);
      setSavedContent(content);
      setLoadedHash(saved.hash ?? '');
      setEditing(false);
      setSavedMessage(saved.backup
        ? `Scenario saved and validated. The previous version is kept as ${saved.backup.path}.`
        : 'Scenario saved and validated.');
      await loadScenarioList();
    } catch (err) {
      if (isStaleSave(err)) {
        setStaleSave(true);
      } else {
        setError(err instanceof Error ? err.message : 'Failed to save scenario');
      }
    } finally {
      setSaving(false);
    }
  };

  return (
    <Box
      style={{
        height: '100%',
        display: 'flex',
        flexDirection: stackedLayout ? 'column' : 'row',
        minHeight: 0,
      }}
    >
      <Box
        style={{
          width: stackedLayout ? '100%' : 320,
          maxHeight: stackedLayout ? 250 : undefined,
          flexShrink: 0,
          display: 'flex',
          flexDirection: 'column',
          borderRight: stackedLayout ? undefined : '1px solid var(--mantine-color-dark-5)',
          borderBottom: stackedLayout ? '1px solid var(--mantine-color-dark-5)' : undefined,
          background: 'var(--mantine-color-dark-7)',
        }}
      >
        <Group justify="space-between" p="sm">
          <Box>
            <Text size="sm" fw={600}>Available scenarios</Text>
            <Text size="xs" c="dimmed">{scenarios.length} valid</Text>
          </Box>
          <Button
            variant="subtle"
            color="gray"
            size="compact-xs"
            leftSection={<IconRefresh size={14} />}
            onClick={() => void handleRefresh()}
            loading={loadingList}
          >
            Refresh
          </Button>
        </Group>

        <ScrollArea style={{ flex: 1 }} p="sm" pt={0}>
          {validationErrors.length > 0 ? (
            <Alert
              color="orange"
              variant="light"
              mb="sm"
              icon={<IconAlertCircle size={16} />}
              title={`${validationErrors.length} scenario file(s) failed validation.`}
            >
              <Stack gap={6}>
                {validationErrors.map((message, index) => (
                  <Text
                    key={index}
                    size="xs"
                    ff="monospace"
                    style={{ whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}
                  >
                    {message}
                  </Text>
                ))}
              </Stack>
              <Text size="xs" c="dimmed" mt="xs">
                Invalid files cannot be opened here. Fix them on disk, then select Refresh.
              </Text>
            </Alert>
          ) : null}
          {loadingList && scenarios.length === 0 ? (
            <Group justify="center" py="xl"><Loader size="sm" /></Group>
          ) : (
            <Stack gap="xs">
              {scenarios.map((scenario) => {
                const selected = scenario.path === selectedPath;
                return (
                  <Box
                    component="button"
                    type="button"
                    key={scenario.path}
                    onClick={() => selectScenario(scenario.path)}
                    aria-current={selected ? 'true' : undefined}
                    p="sm"
                    style={{
                      width: '100%',
                      border: selected
                        ? '1px solid var(--mantine-color-forensicBlue-5)'
                        : '1px solid var(--mantine-color-dark-5)',
                      borderRadius: 'var(--mantine-radius-sm)',
                      background: selected
                        ? 'var(--mantine-color-dark-5)'
                        : 'var(--mantine-color-dark-6)',
                      color: 'inherit',
                      cursor: 'pointer',
                      textAlign: 'left',
                    }}
                  >
                    <Group justify="space-between" gap="xs" wrap="nowrap">
                      <Text size="sm" fw={600} lineClamp={1}>{scenario.name}</Text>
                      <Badge size="xs" color="green" variant="light">Valid</Badge>
                    </Group>
                    <Text size="xs" c="dimmed" lineClamp={2} mt={4}>
                      {scenario.description || 'No description'}
                    </Text>
                    <Group justify="space-between" mt="xs">
                      <Text size="xs" ff="monospace" c="dimmed" lineClamp={1}>
                        {scenarioFileName(scenario.path)}
                      </Text>
                      <Text size="xs" c="dimmed">v{scenario.version}</Text>
                    </Group>
                  </Box>
                );
              })}
              {!loadingList && scenarios.length === 0 ? (
                <Text size="sm" c="dimmed" ta="center" py="xl">No valid scenarios found.</Text>
              ) : null}
            </Stack>
          )}
        </ScrollArea>
      </Box>

      <Box style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column' }}>
        <Group
          justify="space-between"
          p="sm"
          style={{ borderBottom: '1px solid var(--mantine-color-dark-5)' }}
        >
          <Box>
            <Group gap="xs">
              <Text size="sm" fw={600}>{selectedScenario?.name || 'Select a scenario'}</Text>
              {dirty ? <Badge size="xs" color="orange">Unsaved</Badge> : null}
            </Group>
            {selectedScenario ? (
              <Text size="xs" c="dimmed" ff="monospace">{selectedScenario.path}</Text>
            ) : null}
          </Box>
          {selectedScenario && documentReady ? (
            <Group gap="xs">
              <SegmentedControl
                size="xs"
                value={editing ? 'yaml' : documentView}
                onChange={(value) => setDocumentView(value as 'overview' | 'yaml')}
                data={[
                  { label: 'Overview', value: 'overview' },
                  { label: 'YAML', value: 'yaml' },
                ]}
                disabled={editing}
              />
              {editing ? (
                <>
                  <Button
                    size="xs"
                    variant="subtle"
                    color="gray"
                    leftSection={<IconX size={14} />}
                    onClick={cancelEditing}
                    disabled={saving}
                  >
                    Cancel
                  </Button>
                  <Button
                    size="xs"
                    color="forensicBlue"
                    leftSection={<IconDeviceFloppy size={14} />}
                    onClick={() => void handleSave()}
                    loading={saving}
                    disabled={!dirty}
                  >
                    Save
                  </Button>
                </>
              ) : (
                <Button
                  size="xs"
                  variant="light"
                  leftSection={<IconEdit size={14} />}
                  onClick={() => {
                    setDocumentView('yaml');
                    setEditing(true);
                  }}
                >
                  Edit
                </Button>
              )}
            </Group>
          ) : null}
        </Group>

        {error ? (
          <Alert color="red" variant="light" m="sm" icon={<IconAlertCircle size={16} />}>
            {error}
          </Alert>
        ) : null}
        {staleSave ? (
          <Alert
            color="orange"
            variant="light"
            m="sm"
            icon={<IconAlertCircle size={16} />}
            title="The scenario changed on disk"
          >
            <Stack gap="xs" align="flex-start">
              <Text size="sm">
                The file changed after you opened it, for example in another tab or an editor, and saving would
                overwrite that change. Your edits were not saved and are still here: copy what you need, then
                reload the file and apply them again.
              </Text>
              <Button
                size="compact-xs"
                variant="light"
                color="orange"
                leftSection={<IconRefresh size={14} />}
                onClick={() => void loadScenarioDocument(selectedPath)}
              >
                Discard edits and reload
              </Button>
            </Stack>
          </Alert>
        ) : null}
        {editing && isBuiltInScenario(selectedPath) ? (
          <Text size="xs" c="dimmed" mx="sm" mt="xs">
            {`This is a built-in scenario. Saving keeps the current file as a backup in .backups/ in the scenario directory; the newest ${SCENARIO_BACKUPS_KEPT} backups of each scenario are kept.`}
          </Text>
        ) : null}
        {documentError ? (
          <Alert
            color="red"
            variant="light"
            m="sm"
            icon={<IconAlertCircle size={16} />}
            title="Failed to load scenario"
          >
            <Stack gap="xs" align="flex-start">
              <Text size="sm">{documentError}</Text>
              <Button
                size="compact-xs"
                variant="light"
                color="red"
                leftSection={<IconRefresh size={14} />}
                onClick={() => void loadScenarioDocument(selectedPath)}
              >
                Retry
              </Button>
            </Stack>
          </Alert>
        ) : null}
        {savedMessage ? (
          <Alert color="green" variant="light" m="sm" icon={<IconCheck size={16} />}>
            {savedMessage}
          </Alert>
        ) : null}

        {loadingDocument ? (
          <Group justify="center" style={{ flex: 1 }}><Loader size="sm" /></Group>
        ) : selectedScenario && documentReady && (editing || documentView === 'yaml') ? (
          <Textarea
            aria-label="Scenario YAML"
            value={content}
            onChange={(event) => setContent(event.currentTarget.value)}
            readOnly={!editing}
            spellCheck={false}
            styles={{
              root: { flex: 1, minHeight: 0, padding: 'var(--mantine-spacing-sm)' },
              wrapper: { height: '100%' },
              input: {
                height: '100%',
                resize: 'none',
                fontFamily: 'monospace',
                fontSize: 12,
                lineHeight: 1.5,
                background: editing
                  ? 'var(--mantine-color-dark-8)'
                  : 'var(--mantine-color-dark-7)',
              },
            }}
          />
        ) : selectedScenario && documentReady ? (
          <ScenarioOverview scenario={selectedScenario} />
        ) : !documentError ? (
          <Group justify="center" style={{ flex: 1 }}>
            <Text size="sm" c="dimmed">Select a scenario to view or edit its YAML.</Text>
          </Group>
        ) : null}
      </Box>

      <Modal
        opened={discardRequest !== null}
        onClose={() => setDiscardRequest(null)}
        title="Discard unsaved changes?"
        centered
      >
        <Stack gap="md">
          <Text size="sm">
            {`Your changes to ${selectedScenario?.name || scenarioFileName(selectedPath)} are not saved.`}
            {discardRequest?.kind === 'open'
              ? ` Opening ${scenarios.find((scenario) => scenario.path === discardRequest.path)?.name || scenarioFileName(discardRequest.path)} discards them.`
              : ' Cancelling discards them.'}
          </Text>
          <Group justify="flex-end">
            <Button variant="default" onClick={() => setDiscardRequest(null)} data-autofocus>
              Keep editing
            </Button>
            <Button color="red" onClick={confirmDiscard}>
              Discard changes
            </Button>
          </Group>
        </Stack>
      </Modal>
    </Box>
  );
}
