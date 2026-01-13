import { useState, useEffect } from 'react';
import {
  Modal,
  Stack,
  Radio,
  Select,
  Switch,
  NumberInput,
  Group,
  Button,
  Text,
  Box,
  Alert,
  Divider,
} from '@mantine/core';
import { IconInfoCircle } from '@tabler/icons-react';
import { listScenarios, startAgentRun, startAllScenarios, startMultipleAgentRuns } from '../api/agents';
import type { ScenarioInfo } from '../api/types';

interface AgentTaskModalProps {
  opened: boolean;
  onClose: () => void;
  onStart: () => void;
}

type ExecutionMode = 'single' | 'all' | 'multiple';

export function AgentTaskModal({ opened, onClose, onStart }: AgentTaskModalProps) {
  const [scenarios, setScenarios] = useState<ScenarioInfo[]>([]);
  const [scenarioDir, setScenarioDir] = useState<string>('');
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [starting, setStarting] = useState(false);
  const [mode, setMode] = useState<ExecutionMode>('single');
  const [selectedScenario, setSelectedScenario] = useState<string>('');
  const [selectedScenarios, setSelectedScenarios] = useState<string[]>([]);
  const [agentCount, setAgentCount] = useState<number>(2);
  const [dryRun, setDryRun] = useState(false);
  const [maxActions, setMaxActions] = useState<number | string>('');

  useEffect(() => {
    if (opened) {
      loadScenarios();
    }
  }, [opened]);

  const loadScenarios = async () => {
    console.log('[AgentTaskModal] loadScenarios called');
    setLoading(true);
    setError(null);
    setValidationErrors([]);
    try {
      const data = await listScenarios();
      console.log('[AgentTaskModal] API response:', data);
      
      // Defensive: ensure scenarios is always an array (backend might return null)
      const loadedScenarios = data.scenarios ?? [];
      const loadedErrors = data.errors ?? [];
      const loadedDir = data.directory ?? '';
      
      console.log('[AgentTaskModal] Parsed:', { 
        scenariosCount: loadedScenarios.length, 
        errorsCount: loadedErrors.length, 
        dir: loadedDir,
        scenarios: loadedScenarios 
      });
      
      setScenarios(loadedScenarios);
      setScenarioDir(loadedDir);
      
      // Always show validation errors if present
      if (loadedErrors.length > 0) {
        setValidationErrors(loadedErrors);
      }
      
      if (loadedScenarios.length > 0 && !selectedScenario) {
        setSelectedScenario(loadedScenarios[0].path);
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
      console.log('[AgentTaskModal] Loading complete');
    }
  };

  const handleStart = async () => {
    setStarting(true);
    try {
      if (mode === 'single') {
        if (!selectedScenario) {
          alert('Please select a scenario');
          return;
        }
        await startAgentRun({
          scenario_path: selectedScenario,
          dry_run: dryRun,
          max_actions: typeof maxActions === 'number' ? maxActions : undefined,
        });
      } else if (mode === 'all') {
        await startAllScenarios({
          dry_run: dryRun,
          max_actions: typeof maxActions === 'number' ? maxActions : undefined,
        });
      } else if (mode === 'multiple') {
        if (selectedScenarios.length === 0) {
          alert('Please select at least one scenario');
          return;
        }
        await startMultipleAgentRuns({
          scenario_paths: selectedScenarios,
          dry_run: dryRun,
          max_actions: typeof maxActions === 'number' ? maxActions : undefined,
        });
      }
      onStart();
      onClose();
    } catch (err) {
      console.error('Failed to start agent:', err);
      alert(`Failed to start agent: ${err}`);
    } finally {
      setStarting(false);
    }
  };

  const scenarioOptions = scenarios.map((s) => ({
    value: s.path,
    label: `${s.name} (${s.steps} steps)`,
  }));

  return (
    <Modal
      opened={opened}
      onClose={onClose}
      title="Start Agent"
      size="lg"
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
              value="all"
              label={
                <Box>
                  <Text size="sm" fw={500}>Single Agent, All Scenarios</Text>
                  <Text size="xs" c="dimmed">One agent processes all scenarios sequentially</Text>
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

        {mode === 'all' && (
          <Alert icon={<IconInfoCircle size={16} />} color="forensicYellow" variant="light">
            All scenarios mode will process {scenarios.length} scenario(s) sequentially.
          </Alert>
        )}

        {mode === 'multiple' && (
          <Stack gap="xs">
            <NumberInput
              label="Number of Agents"
              description="Each agent will process one scenario"
              value={agentCount}
              onChange={(val) => setAgentCount(typeof val === 'number' ? val : 2)}
              min={1}
              max={10}
            />
            <Select
              label="Scenarios"
              placeholder="Select scenarios (one per agent)"
              data={scenarioOptions}
              value={selectedScenarios[0] || ''}
              onChange={(val) => {
                if (val) {
                  const newSelection = scenarios.slice(0, agentCount).map((s) => s.path);
                  setSelectedScenarios(newSelection);
                }
              }}
              searchable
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

        <Switch
          label="Dry Run"
          description="Print planned actions without executing"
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
            Start
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
