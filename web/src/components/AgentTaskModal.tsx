import { useState, useEffect, useCallback, useId } from 'react';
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
import { IconAlertCircle, IconCloud, IconInfoCircle, IconShield } from '@tabler/icons-react';
import {
  getAgentConfig,
  listScenarios,
  startAgentRun,
  startMultipleAgentRuns,
  type BatchRunFailure,
} from '../api/agents';
import type { AgentConfigResponse, AgentRun, ScenarioInfo } from '../api/types';
import { costEstimate, formatCount, formatTokenCount, limitsText } from '../utils/agentBudget';
import { runDestination, type RunDestination } from '../utils/agentDestination';

interface AgentTaskModalProps {
  opened: boolean;
  onClose: () => void;
  onStart: () => void;
  // The case's runs, whose usage gives the cost guide.
  runs?: AgentRun[];
}

// What a scenario does and costs, shown before it starts.
function ScenarioBrief({
  scenario,
  runs,
  showName,
}: {
  scenario: ScenarioInfo;
  runs: AgentRun[];
  showName: boolean;
}) {
  const limits = scenario.effective_limits;
  return (
    <Box
      role="group"
      aria-label={`About ${scenario.name}`}
      p="xs"
      style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}
    >
      {showName ? <Text size="sm" fw={600} mb={2}>{scenario.name}</Text> : null}
      <Text size="xs" c="gray.3">
        {scenario.description || 'This scenario has no description.'}
      </Text>
      {limits ? (
        <Text size="xs" c="dimmed" mt={4}>{`Limits: ${limitsText(limits)}`}</Text>
      ) : null}
      <Text size="xs" c="dimmed" mt={4}>{costEstimate(scenario, runs).text}</Text>
    </Box>
  );
}

// The placeholder of the max actions field: the limit each selected
// scenario uses when the field is empty.
function maxActionsPlaceholder(selected: ScenarioInfo[]): string {
  const defaults = [...new Set(selected
    .map((scenario) => scenario.effective_limits?.max_actions)
    .filter((value): value is number => typeof value === 'number'))];
  if (defaults.length === 0) return 'Scenario default';
  if (defaults.length === 1) return `Scenario default: ${formatCount(defaults[0])}`;
  return `Scenario defaults: ${defaults.map(formatCount).join(' / ')}`;
}

// The cap of active runs when the server does not name it (its default).
const DEFAULT_MAX_ACTIVE_RUNS = 4;

function parallelText(selectedCount: number, maxActiveRuns: number): string {
  if (selectedCount === 0) return `Up to ${maxActiveRuns} agents run in parallel, one scenario each`;
  if (selectedCount === 1) return '1 agent runs one scenario';
  return `${selectedCount} agents run in parallel, one scenario each`;
}

// The sum of the estimates of the selected scenarios that have past runs.
function totalEstimateText(selected: ScenarioInfo[], runs: AgentRun[]): string | null {
  if (selected.length < 2) return null;
  const tokens = selected
    .map((scenario) => costEstimate(scenario, runs).tokens)
    .filter((value): value is number => value !== null);
  if (tokens.length === 0) return null;
  const total = formatTokenCount(tokens.reduce((sum, value) => sum + value, 0));
  const without = selected.length - tokens.length;
  if (without === 0) return `Together: about ${total} tokens.`;
  return `Together: about ${total} tokens for the ${tokens.length} scenario${tokens.length === 1 ? '' : 's'} with past runs; ${without} ${without === 1 ? 'has' : 'have'} none.`;
}

type ExecutionMode = 'single' | 'multiple';

// Where the run sends the case's evidence: the provider and model, the
// endpoint's host, whether it is local or cloud, and what is redacted.
function EvidenceDestination({ destination }: { destination: Extract<RunDestination, { ready: true }> }) {
  const { provider, model, host, local, redacted, sentAsIs } = destination;
  const headingId = useId();
  return (
    <Box
      role="group"
      aria-labelledby={headingId}
      p="sm"
      style={{
        background: local ? 'var(--mantine-color-forensicBlue-light)' : 'var(--mantine-color-orange-light)',
        borderRadius: 'var(--mantine-radius-sm)',
      }}
    >
      <Group gap={6} mb={6} wrap="nowrap">
        {local ? <IconShield size={16} /> : <IconCloud size={16} />}
        <Text id={headingId} size="sm" fw={600}>Where evidence goes</Text>
      </Group>
      <Stack gap={4}>
        <Text size="sm" fw={500}>{`Provider: ${provider}${model ? ` · ${model}` : ''}`}</Text>
        <Group gap="xs">
          <Text size="sm">{`Endpoint: ${host}`}</Text>
          <Badge variant="light" color={local ? 'forensicGreen' : 'orange'} tt="none">
            {local ? 'Local endpoint' : 'Cloud endpoint'}
          </Badge>
        </Group>
        <Text size="sm">
          {local
            ? `Evidence from this case goes to ${host}, on this machine or its private network.`
            : `Evidence from this case leaves this machine for ${host}.`}
        </Text>
        <Text size="sm">
          {`Redacted: ${redacted.length > 0 ? redacted.join(', ') : 'nothing'}.`
            + (sentAsIs.length > 0 ? ` Sent as they are: ${sentAsIs.join(', ')}.` : '')}
        </Text>
        <Text size="xs" c="dimmed">
          Local means localhost or a loopback, private or link-local address (127.0.0.0/8, ::1, 10.0.0.0/8,
          172.16.0.0/12, 192.168.0.0/16, fc00::/7); any other host counts as cloud. Change the provider and
          redaction in Configure LLM.
        </Text>
      </Stack>
    </Box>
  );
}

export function AgentTaskModal({ opened, onClose, onStart, runs = [] }: AgentTaskModalProps) {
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
  const [agentConfig, setAgentConfig] = useState<AgentConfigResponse | null>(null);
  // Why the agent configuration could not be loaded; a start needs it.
  const [configFailure, setConfigFailure] = useState<string | null>(null);
  // A batch names at most as many scenarios as may run at once.
  const [maxActiveRuns, setMaxActiveRuns] = useState(DEFAULT_MAX_ACTIVE_RUNS);

  const loadScenarios = useCallback(async () => {
    setLoading(true);
    setError(null);
    setValidationErrors([]);
    setPartialStart(null);
    setConfigFailure(null);
    try {
      // The configuration is kept also when the scenarios fail to load.
      const [data] = await Promise.all([
        listScenarios(),
        getAgentConfig().then(setAgentConfig, (err: unknown) => {
          setConfigFailure(err instanceof Error ? err.message : String(err));
        }),
      ]);
      // Defensive: ensure scenarios is always an array (backend might return null)
      const loadedScenarios = data.scenarios ?? [];
      const loadedErrors = data.errors ?? [];
      const loadedDir = data.directory ?? '';

      setScenarios(loadedScenarios);
      setScenarioDir(loadedDir);
      setMaxActiveRuns(data.max_active_runs ?? DEFAULT_MAX_ACTIVE_RUNS);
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

  // An empty field leaves each scenario's own limit.
  const maxActionsOverride = typeof maxActions === 'number' && maxActions > 0 ? maxActions : undefined;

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
          max_actions: maxActionsOverride,
        });
      } else if (mode === 'multiple') {
        if (selectedScenarios.length === 0) {
          setError('Select at least one scenario before starting agents.');
          return;
        }
        const result = await startMultipleAgentRuns({
          scenario_paths: selectedScenarios,
          dry_run: dryRun,
          max_actions: maxActionsOverride,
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
  const selected = (mode === 'single' ? [selectedScenario] : selectedScenarios)
    .map((path) => scenarios.find((s) => s.path === path))
    .filter((scenario): scenario is ScenarioInfo => scenario !== undefined);
  const totalEstimate = mode === 'multiple' ? totalEstimateText(selected, runs) : null;
  // While the dialog loads, the configuration is not there yet: Start is
  // disabled for the loading, not for a reason to show.
  const destination = runDestination(agentConfig, configFailure);
  const startBlocked = !loading && !destination.ready ? destination.reason : null;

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
                  <Text size="xs" c="dimmed">{parallelText(selectedScenarios.length, maxActiveRuns)}</Text>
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
        {mode === 'single' && selected.length === 1 && (
          <ScenarioBrief scenario={selected[0]} runs={runs} showName={false} />
        )}

        {mode === 'multiple' && (
          <Stack gap="xs">
            <MultiSelect
              label="Scenarios"
              placeholder={`Select up to ${maxActiveRuns} scenarios`}
              data={scenarioOptions}
              value={selectedScenarios}
              onChange={setSelectedScenarios}
              maxValues={maxActiveRuns}
              searchable
              clearable
            />
            {selected.map((scenario) => (
              <ScenarioBrief key={scenario.path} scenario={scenario} runs={runs} showName />
            ))}
            {totalEstimate ? <Text size="xs" c="dimmed">{totalEstimate}</Text> : null}
          </Stack>
        )}

        <Divider />

        {destination.ready ? <EvidenceDestination destination={destination} /> : null}
        {startBlocked ? (
          <Alert icon={<IconAlertCircle size={16} />} color="red" variant="light" title="Start is unavailable">
            <Text size="sm">{startBlocked}</Text>
          </Alert>
        ) : null}

        <Switch
          label="Dry run (no annotations)"
          description="Runs the full investigation and uses model tokens, but does not add tags, comments, or bookmarks"
          checked={dryRun}
          onChange={(e) => setDryRun(e.currentTarget.checked)}
        />

        <NumberInput
          label="Max actions"
          description="Tags, comments and bookmarks one run may add. Leave empty to use the scenario's limit."
          value={maxActions}
          onChange={setMaxActions}
          min={1}
          allowDecimal={false}
          allowNegative={false}
          placeholder={maxActionsPlaceholder(selected)}
        />

        <Group justify="flex-end" mt="md">
          <Button variant="subtle" color="gray" onClick={onClose}>
            Cancel
          </Button>
          <Button 
            color="forensicBlue" 
            onClick={handleStart} 
            loading={starting}
            disabled={loading || !destination.ready || scenarios.length === 0 || (mode === 'single' && !selectedScenario)}
          >
            {dryRun ? 'Start Dry Run' : mode === 'multiple' ? 'Start Agents' : 'Start Agent'}
          </Button>
        </Group>
      </Stack>
    </Modal>
  );
}
