import { useState, useEffect, useCallback } from 'react';
import {
  Modal,
  Stack,
  Radio,
  Select,
  MultiSelect,
  Switch,
  NumberInput,
  Group,
  Button,
  Text,
  Box,
  Alert,
  Badge,
  Divider,
} from '@mantine/core';
import { IconInfoCircle, IconShield } from '@tabler/icons-react';
import {
  getAgentConfig,
  listScenarios,
  startAgentRun,
  startMultipleAgentRuns,
  type BatchRunFailure,
} from '../api/agents';
import type { AgentConfig, ScenarioInfo } from '../api/types';

interface AgentTaskModalProps {
  opened: boolean;
  onClose: () => void;
  onStart: () => void;
}

type ExecutionMode = 'single' | 'multiple';

const redactionOptions = [
  { key: 'strip_hostnames', label: 'Hostnames' },
  { key: 'strip_usernames', label: 'Usernames' },
  { key: 'strip_paths', label: 'File paths' },
  { key: 'strip_ips', label: 'IP addresses' },
] as const;

export function AgentTaskModal({ opened, onClose, onStart }: AgentTaskModalProps) {
  const [scenarios, setScenarios] = useState<ScenarioInfo[]>([]);
  const [scenarioDir, setScenarioDir] = useState<string>('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [partialStart, setPartialStart] = useState<{ started: number; failed: BatchRunFailure[] } | null>(null);
  const [starting, setStarting] = useState(false);
  const [mode, setMode] = useState<ExecutionMode>('single');
  const [selectedScenario, setSelectedScenario] = useState<string>('');
  const [selectedScenarios, setSelectedScenarios] = useState<string[]>([]);
  const [dryRun, setDryRun] = useState(false);
  const [maxActions, setMaxActions] = useState<number | string>('');
  const [agentConfig, setAgentConfig] = useState<AgentConfig | null>(null);

  const loadScenarios = useCallback(async () => {
    setLoading(true);
    setError(null);
    setValidationErrors([]);
    setPartialStart(null);
    try {
      const [data, config] = await Promise.all([
        listScenarios(),
        getAgentConfig().catch(() => null),
      ]);
      // Defensive: ensure scenarios is always an array (backend might return null)
      const loadedScenarios = data.scenarios ?? [];
      const loadedErrors = data.errors ?? [];
      const loadedDir = data.directory ?? '';
      
      setScenarios(loadedScenarios);
      setScenarioDir(loadedDir);
      setAgentConfig(config);
      
      // Always show validation errors if present
      if (loadedErrors.length > 0) {
        setValidationErrors(loadedErrors);
      }
      
      if (loadedScenarios.length > 0) {
        setSelectedScenario(current => current || loadedScenarios[0].path);
      }
      
      // Show error if no valid scenarios found
      if (loadedScenarios.length === 0) {
        if (loadedErrors.length > 0) {
          // Errors already shown in validationErrors
          setError(`No valid scenarios found in directory: ${loadedDir}`);
        } else {
          setError(`No scenarios found in directory: ${loadedDir}`);
        }
      }
    } catch (err) {
      console.error('[AgentTaskModal] Failed to load scenarios:', err);
      setError(err instanceof Error ? err.message : 'Failed to load scenarios');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (opened) {
      loadScenarios();
    }
  }, [opened, loadScenarios]);

  const handleStart = async () => {
    setStarting(true);
    setError(null);
    setPartialStart(null);
    try {
      if (mode === 'single') {
        if (!selectedScenario) {
          setError('Select a scenario before starting the agent.');
          return;
        }
        await startAgentRun({
          scenario_path: selectedScenario,
          dry_run: dryRun,
          max_actions: typeof maxActions === 'number' ? maxActions : undefined,
        });
      } else if (mode === 'multiple') {
        if (selectedScenarios.length === 0) {
          setError('Select at least one scenario before starting agents.');
          return;
        }
        const result = await startMultipleAgentRuns({
          scenario_paths: selectedScenarios,
          dry_run: dryRun,
          max_actions: typeof maxActions === 'number' ? maxActions : undefined,
        });
        const failed = result.failed ?? [];
        if (failed.length > 0) {
          // Some runs started: refresh the list, but keep the dialog open and
          // narrow the selection so starting again does not repeat them.
          setPartialStart({ started: result.run_ids.length, failed });
          setSelectedScenarios(failed.map((failure) => failure.scenario_path));
          onStart();
          return;
        }
      }
      onStart();
      onClose();
    } catch (err) {
      console.error('Failed to start agent:', err);
      setError(err instanceof Error ? err.message : 'Failed to start agent');
    } finally {
      setStarting(false);
    }
  };

  const scenarioOptions = scenarios.map((s) => ({
    value: s.path,
    label: s.name,
  }));
  const configuredProvider = agentConfig?.default_provider || '';
  const providerModel = configuredProvider
    ? agentConfig?.providers[configuredProvider]?.model
    : '';

  return (
    <Modal
      opened={opened}
      onClose={onClose}
      title="Start Agent"
      size="lg"
      closeButtonProps={{ 'aria-label': 'Close start agent dialog' }}
    >
      <Stack gap="md">
        {loading && (
          <Text size="sm" c="dimmed">Loading scenarios...</Text>
        )}
        {validationErrors.length > 0 && (
          <Alert icon={<IconInfoCircle size={16} />} color="orange" variant="light" title="Scenario Validation Errors">
            <Text size="sm" mb="xs" fw={500}>
              {validationErrors.length} scenario file(s) have validation errors:
            </Text>
            <Stack gap="xs">
              {validationErrors.map((err, idx) => (
                <Text key={idx} size="xs" ff="monospace" c="dimmed">
                  • {err}
                </Text>
              ))}
            </Stack>
            <Text size="xs" mt="xs" c="dimmed">
              These files will be skipped. Please fix the errors to use these scenarios.
            </Text>
          </Alert>
        )}
        {error && (
          <Alert icon={<IconInfoCircle size={16} />} color="red" variant="light">
            {error}
          </Alert>
        )}
        {partialStart && (
          <Alert
            icon={<IconInfoCircle size={16} />}
            color="red"
            variant="light"
            title={`${partialStart.started} agent${partialStart.started === 1 ? '' : 's'} started; ${partialStart.failed.length} scenario${partialStart.failed.length === 1 ? '' : 's'} did not start`}
          >
            <Stack gap="xs">
              {partialStart.failed.map((failure) => (
                <Text key={failure.scenario_path} size="xs" ff="monospace">
                  • {scenarios.find((s) => s.path === failure.scenario_path)?.name || failure.scenario_path}: {failure.error}
                </Text>
              ))}
            </Stack>
            <Text size="xs" mt="xs" c="dimmed">
              The selection now holds only these scenarios. Fix them and start again, or close this dialog.
            </Text>
          </Alert>
        )}
        {!loading && !error && scenarios.length === 0 && (
          <Alert icon={<IconInfoCircle size={16} />} color="yellow" variant="light">
            <Text size="sm" fw={500} mb={4}>No scenarios found</Text>
            <Text size="xs" mb={2}>
              The server is looking for scenario YAML files in:
            </Text>
            <Text size="xs" ff="monospace" c="dimmed" mb={4}>
              {scenarioDir || './scenarios'}
            </Text>
            <Text size="xs">
              Scenarios should be placed in <code>./scenarios/</code> (project root) or subdirectories like <code>./scenarios/built-in/</code> or <code>./scenarios/custom/</code>.
            </Text>
            <Text size="xs" mt={4} c="dimmed">
              You can override the directory using the <code>--scenario-dir</code> flag when starting the server.
            </Text>
          </Alert>
        )}
        <Radio.Group
          label="Execution Mode"
          value={mode}
          onChange={(val) => setMode(val as ExecutionMode)}
        >
          <Stack gap="xs" mt="xs">
            <Radio
              value="single"
              label={
                <Box>
                  <Text size="sm" fw={500}>Single Agent, Single Scenario</Text>
                  <Text size="xs" c="dimmed">One agent processes one scenario</Text>
                </Box>
              }
            />
            <Radio
              value="multiple"
              label={
                <Box>
                  <Text size="sm" fw={500}>Multiple Agents, One Scenario Each</Text>
                  <Text size="xs" c="dimmed">X agents run in parallel, each processing one scenario</Text>
                </Box>
              }
            />
          </Stack>
        </Radio.Group>

        {mode === 'single' && (
          <Select
            label="Scenario"
            placeholder={scenarios.length === 0 ? "No scenarios available" : "Select a scenario"}
            data={scenarioOptions}
            value={selectedScenario}
            onChange={(val) => setSelectedScenario(val || '')}
            required
            disabled={loading || scenarios.length === 0}
          />
        )}

        {mode === 'multiple' && (
          <Stack gap="xs">
            <MultiSelect
              label="Scenarios"
              placeholder="Select up to 10 scenarios"
              data={scenarioOptions}
              value={selectedScenarios}
              onChange={setSelectedScenarios}
              maxValues={10}
              searchable
              clearable
            />
            {selectedScenarios.length > 0 && (
              <Box p="xs" style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}>
                <Text size="xs" c="dimmed" mb={4}>Selected scenarios:</Text>
                {selectedScenarios.map((path, idx) => {
                  const scenario = scenarios.find((s) => s.path === path);
                  return (
                    <Text key={path} size="xs" ff="monospace">
                      Agent {idx + 1}: {scenario?.name || path}
                    </Text>
                  );
                })}
              </Box>
            )}
          </Stack>
        )}

        <Divider />

        {agentConfig ? (
          <Alert
            icon={<IconShield size={16} />}
            color="forensicBlue"
            variant="light"
            title="Run context"
          >
            <Group gap="xs" mb={6}>
              <Badge variant="light" color="forensicBlue" tt="none">
                {configuredProvider
                  ? `${configuredProvider}${providerModel ? ` · ${providerModel}` : ''}`
                  : 'No default provider'}
              </Badge>
            </Group>
            <Text size="sm" fw={500} mb={6}>Data redaction</Text>
            <Group gap="xs" mb={6}>
              {redactionOptions.map(({ key, label }) => (
                <Badge
                  key={key}
                  variant="light"
                  color={agentConfig.safety.redaction[key] ? 'forensicGreen' : 'gray'}
                  tt="none"
                >
                  {label}: {agentConfig.safety.redaction[key] ? 'On' : 'Off'}
                </Badge>
              ))}
            </Group>
            <Text size="xs" c="dimmed">
              These settings apply to input sent to built-in agent models, including local models.
              Adjust them in Configure LLM.
            </Text>
          </Alert>
        ) : null}

        <Switch
          label="Dry run (no annotations)"
          description="Runs the full investigation and uses model tokens, but does not add tags, comments, or bookmarks"
          checked={dryRun}
          onChange={(e) => setDryRun(e.currentTarget.checked)}
        />

        <NumberInput
          label="Max Actions Override"
          description="Override scenario limit (0 = use scenario default)"
          value={maxActions}
          onChange={setMaxActions}
          min={0}
          placeholder="0"
        />

        <Group justify="flex-end" mt="md">
          <Button variant="subtle" color="gray" onClick={onClose}>
            Cancel
          </Button>
          <Button 
            color="forensicBlue" 
            onClick={handleStart} 
            loading={starting}
            disabled={loading || scenarios.length === 0 || (mode === 'single' && !selectedScenario)}
          >
            {dryRun ? 'Start Dry Run' : mode === 'multiple' ? 'Start Agents' : 'Start Agent'}
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
