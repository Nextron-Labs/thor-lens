import { useCallback, useEffect, useRef, useState } from 'react';
import {
  Alert,
  Badge,
  Box,
  Button,
  Group,
  Loader,
  ScrollArea,
  SegmentedControl,
  SimpleGrid,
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

function scenarioFileName(path: string): string {
  return path.split(/[\\/]/).pop() || path;
}

function getYamlScalar(content: string, key: string): string | null {
  const match = content.match(new RegExp(`^\\s*${key}:\\s*([^#\\n]+)`, 'm'));
  return match?.[1]?.trim().replace(/^['"]|['"]$/g, '') || null;
}

function countScenarioGoals(content: string): number {
  const goalsSection = content.match(/^goals:\s*\n([\s\S]*?)^limits:\s*/m)?.[1] || '';
  return goalsSection.match(/^\s+-\s+id:\s*/gm)?.length || 0;
}

export function ScenarioManager() {
  const [scenarios, setScenarios] = useState<ScenarioInfo[]>([]);
  const [selectedPath, setSelectedPath] = useState('');
  const [content, setContent] = useState('');
  const [savedContent, setSavedContent] = useState('');
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [loadingList, setLoadingList] = useState(true);
  const [loadingDocument, setLoadingDocument] = useState(false);
  const [saving, setSaving] = useState(false);
  const [editing, setEditing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [documentError, setDocumentError] = useState<string | null>(null);
  const [loadedPath, setLoadedPath] = useState('');
  const [savedMessage, setSavedMessage] = useState<string | null>(null);
  const [documentView, setDocumentView] = useState<'overview' | 'yaml'>('overview');
  const stackedLayout = useMediaQuery('(max-width: 56em)') ?? false;
  const documentRequestId = useRef(0);

  const dirty = content !== savedContent;
  const selectedScenario = scenarios.find((scenario) => scenario.path === selectedPath);
  const documentReady = selectedPath !== '' && loadedPath === selectedPath;
  const scenarioLimits = [
    ['Runtime', getYamlScalar(content, 'max_runtime')],
    ['Max steps', getYamlScalar(content, 'max_steps')],
    ['LLM calls', getYamlScalar(content, 'max_llm_calls')],
    ['Depth', getYamlScalar(content, 'max_depth')],
  ].filter((entry): entry is [string, string] => Boolean(entry[1]));
  const scenarioOutcomes = [
    /\btag(?:s|ged|ging)?\b/i.test(content) ? 'May add tags' : null,
    /\bcomment(?:s|ed|ing)?\b/i.test(content) ? 'May add comments' : null,
    /\bbookmark(?:s|ed|ing)?\b/i.test(content) ? 'May add bookmarks' : null,
  ].filter((outcome): outcome is string => Boolean(outcome));
  const scenarioGoalCount = countScenarioGoals(content);

  const loadScenarioDocument = useCallback(async (path: string) => {
    const requestId = documentRequestId.current + 1;
    documentRequestId.current = requestId;

    if (!path) {
      setContent('');
      setSavedContent('');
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
      setLoadedPath(path);
      setEditing(false);
      setDocumentView('overview');
    } catch (err) {
      if (requestId !== documentRequestId.current) return;
      setContent('');
      setSavedContent('');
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

  const selectScenario = (path: string) => {
    if (editing && dirty) {
      setError('Save or cancel the current changes before switching scenarios.');
      return;
    }
    setSelectedPath(path);
  };

  const cancelEditing = () => {
    setContent(savedContent);
    setEditing(false);
    setError(null);
  };

  const handleSave = async () => {
    if (!selectedPath) return;
    setSaving(true);
    setError(null);
    setSavedMessage(null);
    try {
      await saveScenario(selectedPath, content);
      setSavedContent(content);
      setEditing(false);
      setSavedMessage('Scenario saved and validated.');
      await loadScenarioList();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save scenario');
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

        {validationErrors.length > 0 ? (
          <Alert color="orange" variant="light" mx="sm" mb="sm" icon={<IconAlertCircle size={16} />}>
            {validationErrors.length} scenario file(s) failed validation.
          </Alert>
        ) : null}

        <ScrollArea style={{ flex: 1 }} p="sm" pt={0}>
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
          <ScrollArea style={{ flex: 1 }} p="lg">
            <Stack gap="lg" maw={900}>
              <Box>
                <Group gap="xs" mb={6}>
                  <Text size="lg" fw={650}>{selectedScenario.name}</Text>
                  <Badge size="sm" variant="light" color="forensicBlue">
                    v{selectedScenario.version}
                  </Badge>
                  {scenarioGoalCount > 0 ? (
                    <Badge size="sm" variant="light" color="gray">
                      {scenarioGoalCount} goal{scenarioGoalCount === 1 ? '' : 's'}
                    </Badge>
                  ) : null}
                </Group>
                <Text size="sm" c="gray.2">
                  {selectedScenario.description || 'This scenario does not include a description.'}
                </Text>
              </Box>

              <Box>
                <Text size="xs" fw={600} c="dimmed" tt="uppercase" mb="xs">
                  Safety limits
                </Text>
                {scenarioLimits.length > 0 ? (
                  <SimpleGrid cols={{ base: 2, sm: 4 }} spacing="xs">
                    {scenarioLimits.map(([label, value]) => (
                      <Box
                        key={label}
                        p="sm"
                        style={{
                          background: 'var(--mantine-color-dark-7)',
                          border: '1px solid var(--mantine-color-dark-5)',
                          borderRadius: 'var(--mantine-radius-sm)',
                        }}
                      >
                        <Text size="xs" c="dimmed">{label}</Text>
                        <Text size="sm" fw={600} ff="monospace">{value}</Text>
                      </Box>
                    ))}
                  </SimpleGrid>
                ) : (
                  <Text size="sm" c="dimmed">No scenario-specific limits declared.</Text>
                )}
              </Box>

              <Box>
                <Text size="xs" fw={600} c="dimmed" tt="uppercase" mb="xs">
                  Possible outputs
                </Text>
                <Group gap="xs">
                  {scenarioOutcomes.length > 0 ? scenarioOutcomes.map((outcome) => (
                    <Badge key={outcome} variant="light" color="forensicGreen" tt="none">
                      {outcome}
                    </Badge>
                  )) : (
                    <Text size="sm" c="dimmed">No annotation actions are described.</Text>
                  )}
                </Group>
                <Text size="xs" c="dimmed" mt="xs">
                  Dry runs are available for scenario testing, but still perform the full investigation and use model tokens.
                </Text>
              </Box>

              <Box>
                <Text size="xs" fw={600} c="dimmed" tt="uppercase" mb={4}>
                  File
                </Text>
                <Text size="xs" ff="monospace" c="dimmed">{selectedScenario.path}</Text>
              </Box>
            </Stack>
          </ScrollArea>
        ) : !documentError ? (
          <Group justify="center" style={{ flex: 1 }}>
            <Text size="sm" c="dimmed">Select a scenario to view or edit its YAML.</Text>
          </Group>
        ) : null}
      </Box>
    </Box>
  );
}
