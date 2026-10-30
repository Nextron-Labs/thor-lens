import { useState, useEffect, useRef } from 'react';
import {
  Modal,
  Tabs,
  Stack,
  TextInput,
  Switch,
  NumberInput,
  Select,
  Group,
  Button,
  Text,
  Box,
  Alert,
  Badge,
  Checkbox,
  Paper,
  SimpleGrid,
} from '@mantine/core';
import type { NumberInputProps } from '@mantine/core';
import { IconAlertCircle, IconShieldHalf } from '@tabler/icons-react';
import { getAgentConfig, saveAgentConfig } from '../api/agents';
import type { AgentConfig, LLMProviderName, ProviderConfig } from '../api/types';

interface AgentConfigModalProps {
  opened: boolean;
  onClose: () => void;
  onSave?: () => void;
}

const defaultProviders: AgentConfig['providers'] = {
  openai: { enabled: false, model: 'gpt-5.6-terra', api_key: '', base_url: '' },
  anthropic: { enabled: false, model: 'claude-sonnet-4-6', api_key: '', base_url: '' },
  openrouter: {
    enabled: false,
    model: 'google/gemini-3.5-flash',
    api_key: '',
    base_url: 'https://openrouter.ai/api/v1',
  },
  ollama: { enabled: false, model: 'gemma4:31b', api_key: '', base_url: 'http://localhost:11434' },
  gemini: { enabled: false, model: '', api_key: '', base_url: '' },
};

const defaultLLMConfig: AgentConfig['llm'] = {
  timeout_seconds: 120,
  retry_attempts: 2,
  structured_output_retries: 1,
  max_output_tokens: 4096,
};

const ollamaLocalBaseUrl = 'http://localhost:11434';
const ollamaCloudBaseUrl = 'https://ollama.com/api';
const ollamaLocalModel = 'gemma4:31b';
const ollamaCloudModel = 'gemma4:cloud';
const providerLabels: Record<LLMProviderName, string> = {
  openai: 'OpenAI',
  anthropic: 'Anthropic',
  openrouter: 'OpenRouter',
  ollama: 'Ollama',
};
const supportedProviders = Object.keys(providerLabels) as LLMProviderName[];

const redactionOptions: {
  key: keyof AgentConfig['safety']['redaction'];
  label: string;
  description: string;
  example: string;
}[] = [
  {
    key: 'strip_hostnames',
    label: 'Hostnames',
    description: 'Mask host and computer names in event evidence.',
    example: 'workstation-01 → [REDACTED_HOSTNAME]',
  },
  {
    key: 'strip_usernames',
    label: 'Usernames',
    description: 'Mask user fields and recognized usernames in home-folder paths.',
    example: 'alice → [REDACTED_USER]',
  },
  {
    key: 'strip_paths',
    label: 'File paths',
    description: 'Mask path fields and recognized Windows or Unix paths in text.',
    example: 'C:\\Temp\\report.txt → [REDACTED_PATH]',
  },
  {
    key: 'strip_ips',
    label: 'IP addresses',
    description: 'Mask IPv4 addresses found in evidence text.',
    example: '192.0.2.10 → [REDACTED_IP]',
  },
];

function mergeProviderDefaults(provider: ProviderConfig | undefined, defaults: ProviderConfig): ProviderConfig {
  return {
    ...defaults,
    ...provider,
    model: provider?.model || defaults.model,
    base_url: provider?.base_url || defaults.base_url,
    api_key: provider?.api_key || '',
    cloud: provider?.cloud || false,
  };
}

function setOllamaCloud(provider: ProviderConfig, enabled: boolean): ProviderConfig {
  return {
    ...provider,
    cloud: enabled,
    base_url: enabled ? ollamaCloudBaseUrl : ollamaLocalBaseUrl,
    model: enabled && (!provider.model || provider.model === ollamaLocalModel)
      ? ollamaCloudModel
      : !enabled && (!provider.model || provider.model === ollamaCloudModel)
        ? ollamaLocalModel
        : provider.model,
  };
}

function normalizeAgentConfig(data: AgentConfig): AgentConfig {
  const ollama = mergeProviderDefaults(data.providers?.ollama, defaultProviders.ollama);
  const normalizedOllama = ollama.cloud || ollama.base_url === ollamaCloudBaseUrl
    ? setOllamaCloud(ollama, true)
    : setOllamaCloud(ollama, false);

  const providers = {
    openai: mergeProviderDefaults(data.providers?.openai, defaultProviders.openai),
    anthropic: mergeProviderDefaults(data.providers?.anthropic, defaultProviders.anthropic),
    openrouter: mergeProviderDefaults(data.providers?.openrouter, defaultProviders.openrouter),
    ollama: normalizedOllama,
    gemini: { ...mergeProviderDefaults(data.providers?.gemini, defaultProviders.gemini), enabled: false },
  };
  const enabledProviders = supportedProviders.filter((provider) => providers[provider].enabled);
  const configuredDefault = data.default_provider;
  const defaultProvider: AgentConfig['default_provider'] =
    configuredDefault !== '' && enabledProviders.includes(configuredDefault)
    ? configuredDefault
    : enabledProviders[0] || '';

  return {
    ...data,
    default_provider: defaultProvider,
    llm: {
      timeout_seconds: data.llm?.timeout_seconds || defaultLLMConfig.timeout_seconds,
      retry_attempts: data.llm?.retry_attempts || defaultLLMConfig.retry_attempts,
      structured_output_retries:
        data.llm?.structured_output_retries || defaultLLMConfig.structured_output_retries,
      max_output_tokens: data.llm?.max_output_tokens || defaultLLMConfig.max_output_tokens,
    },
    providers,
  };
}

type ConfigNumberInputProps = Omit<NumberInputProps, 'value' | 'onChange'> & {
  value: number;
  onNumberChange: (value: number) => void;
};

// Keeps what the analyst types: a cleared or partial entry stays in the field
// instead of snapping back to a default, and the last number returns when the
// field loses focus without a new one.
function ConfigNumberInput({ value, onNumberChange, onBlur, ...props }: ConfigNumberInputProps) {
  const [draft, setDraft] = useState<string | null>(null);
  return (
    <NumberInput
      {...props}
      value={draft ?? value}
      onChange={(next) => {
        if (typeof next === 'number') {
          setDraft(null);
          onNumberChange(next);
        } else {
          setDraft(next);
        }
      }}
      onBlur={(event) => {
        setDraft(null);
        onBlur?.(event);
      }}
    />
  );
}

export function AgentConfigModal({ opened, onClose, onSave }: AgentConfigModalProps) {
  const [config, setConfig] = useState<AgentConfig | null>(null);
  // The configuration as loaded, to tell whether closing loses changes.
  const [loadedConfig, setLoadedConfig] = useState<AgentConfig | null>(null);
  const [discardOpen, setDiscardOpen] = useState(false);
  const [activeTab, setActiveTab] = useState<string | null>('providers');
  const privacyTabRef = useRef<HTMLButtonElement>(null);
  const [saving, setSaving] = useState(false);
  const [loading, setLoading] = useState(false);
  // Why the configuration could not be loaded. The dialog then offers no form:
  // saving one built from defaults would replace the stored settings.
  const [loadError, setLoadError] = useState<string | null>(null);
  // Why the stored file did not load, when the server shows its fallback
  // settings instead. Saving replaces that file, so it waits for a confirmation.
  const [storedFileError, setStoredFileError] = useState<string | null>(null);
  const [replaceConfirmed, setReplaceConfirmed] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (opened) {
      setActiveTab('providers');
      setDiscardOpen(false);
      loadConfig();
    }
  }, [opened]);

  const loadConfig = async () => {
    setLoading(true);
    setLoadError(null);
    setError(null);
    setReplaceConfirmed(false);
    try {
      // load_error is not a setting, and the server rejects it in a save.
      const { load_error: fileError, ...data } = await getAgentConfig();
      const normalized = normalizeAgentConfig(data);
      setStoredFileError(fileError || null);
      setConfig(normalized);
      setLoadedConfig(normalized);
    } catch (err) {
      console.error('Failed to load config:', err);
      setLoadError(err instanceof Error ? err.message : 'Failed to load configuration');
      setConfig(null);
      setLoadedConfig(null);
    } finally {
      setLoading(false);
    }
  };

  const handleSave = async () => {
    if (!config) return;
    const enabledProviders = supportedProviders.filter(
      (provider) => config.providers[provider].enabled
    );
    if (
      enabledProviders.length > 0 &&
      (!config.default_provider || !enabledProviders.includes(config.default_provider))
    ) {
      setError('Select an enabled default LLM provider before saving.');
      return;
    }
    setSaving(true);
    setError(null);
    try {
      await saveAgentConfig(config);
      onSave?.();
      onClose();
    } catch (err) {
      console.error('Failed to save config:', err);
      setError(err instanceof Error ? err.message : 'Failed to save configuration');
    } finally {
      setSaving(false);
    }
  };

  if (loading || !config) {
    return (
      <Modal
        opened={opened}
        onClose={onClose}
        title="Agent Configuration"
        size="xl"
        closeButtonProps={{ 'aria-label': 'Close agent configuration' }}
      >
        {loadError && !loading ? (
          <Stack gap="md">
            <Alert
              icon={<IconAlertCircle size={16} />}
              title="Could not load the agent configuration"
              color="red"
              variant="light"
            >
              {loadError}
            </Alert>
            <Group justify="flex-end">
              <Button variant="subtle" color="gray" onClick={onClose}>
                Cancel
              </Button>
              <Button color="forensicBlue" onClick={() => void loadConfig()}>
                Retry
              </Button>
            </Group>
          </Stack>
        ) : (
          <Text>Loading configuration...</Text>
        )}
      </Modal>
    );
  }

  const enabledProviderOptions = supportedProviders
    .filter((provider) => config.providers[provider].enabled)
    .map((provider) => ({ value: provider, label: providerLabels[provider] }));
  const enabledRedactionCount = redactionOptions.filter(
    (option) => config.safety.redaction[option.key],
  ).length;

  const dirty = JSON.stringify(config) !== JSON.stringify(loadedConfig);
  const requestClose = () => {
    if (dirty) {
      setDiscardOpen(true);
      return;
    }
    onClose();
  };

  const setProviderEnabled = (provider: LLMProviderName, enabled: boolean) => {
    setConfig((current) => {
      if (!current) return current;
      return {
        ...current,
        default_provider:
          !enabled && current.default_provider === provider ? '' : current.default_provider,
        providers: {
          ...current.providers,
          [provider]: { ...current.providers[provider], enabled },
        },
      };
    });
  };

  return (
    <Modal
      opened={opened}
      onClose={requestClose}
      // Mantine sends Escape to every open modal: only the discard dialog answers it.
      closeOnEscape={!discardOpen}
      title="Agent Configuration"
      size="xl"
      closeButtonProps={{ 'aria-label': 'Close agent configuration' }}
    >
      {error && (
        <Alert icon={<IconAlertCircle size={16} />} title="Error" color="red" variant="light" mb="md">
          {error}
        </Alert>
      )}
      {storedFileError && (
        <Alert
          icon={<IconAlertCircle size={16} />}
          title="The stored configuration file could not be loaded"
          color="orange"
          variant="light"
          mb="md"
        >
          <Text size="sm" ff="monospace" style={{ overflowWrap: 'anywhere' }}>
            {storedFileError}
          </Text>
          <Text size="sm" mt="xs">
            These are fallback settings: ~/.thorlens-agents/config.yaml if it loads, otherwise
            the built-in defaults. Saving replaces config/agent_config.yaml; the unreadable file
            is first copied to config/agent_config.yaml.bak unless that backup already exists.
            To keep its settings, fix the file and open this dialog again.
          </Text>
          <Checkbox
            mt="sm"
            label="Replace the unreadable configuration file"
            checked={replaceConfirmed}
            onChange={(event) => setReplaceConfirmed(event.currentTarget.checked)}
          />
        </Alert>
      )}
      <Tabs value={activeTab} onChange={setActiveTab}>
        <Tabs.List px="md" pt="sm">
          <Tabs.Tab value="providers">LLM Providers</Tabs.Tab>
          <Tabs.Tab value="privacy" ref={privacyTabRef}>Privacy</Tabs.Tab>
          <Tabs.Tab value="llm">Reliability</Tabs.Tab>
          <Tabs.Tab value="context">Context</Tabs.Tab>
        </Tabs.List>

        <Tabs.Panel value="providers" px="md" pb="md">
          <Stack gap="sm" mt="sm">
            <Box p="sm" style={{ background: 'var(--mantine-color-dark-6)', borderRadius: 'var(--mantine-radius-sm)' }}>
              <Select
                label="Default LLM provider"
                description="New agent jobs use this provider."
                placeholder={
                  enabledProviderOptions.length === 0
                    ? 'Enable a provider first'
                    : 'Select the default provider'
                }
                data={enabledProviderOptions}
                value={config.default_provider || null}
                onChange={(value) =>
                  setConfig({
                    ...config,
                    default_provider: (value || '') as AgentConfig['default_provider'],
                  })
                }
                disabled={enabledProviderOptions.length === 0}
                allowDeselect={false}
              />
            </Box>

            <Paper withBorder p="sm" radius="sm">
              <Group justify="space-between" gap="sm" align="center">
                <Box>
                  <Text size="sm" fw={600}>Data privacy</Text>
                  <Text size="xs" c="dimmed">
                    {enabledRedactionCount === 0
                      ? 'Redaction is off. New runs send evidence without masking.'
                      : `${enabledRedactionCount} of 4 redaction options enabled for new runs.`}
                  </Text>
                </Box>
                <Button
                  variant="light"
                  size="xs"
                  leftSection={<IconShieldHalf size={14} aria-hidden="true" />}
                  onClick={() => {
                    setActiveTab('privacy');
                    privacyTabRef.current?.focus();
                  }}
                >
                  Review privacy
                </Button>
              </Group>
            </Paper>

            {/* OpenAI */}
            <Box p="sm" style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}>
              <Text fw={600} mb="xs" size="sm">OpenAI</Text>
              <Stack gap="xs">
                <Switch
                  label="Enable OpenAI"
                  checked={config.providers.openai.enabled}
                  onChange={(e) => setProviderEnabled('openai', e.currentTarget.checked)}
                />
                <TextInput
                  label="API Key"
                  type="password"
                  placeholder="Leave blank to keep any saved key"
                  value={config.providers.openai.api_key || ''}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        openai: { ...config.providers.openai, api_key: e.target.value },
                      },
                    })
                  }
                />
                <TextInput
                  label="Model"
                  value={config.providers.openai.model}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        openai: { ...config.providers.openai, model: e.target.value },
                      },
                    })
                  }
                />
              </Stack>
            </Box>

            {/* Anthropic */}
            <Box p="sm" style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}>
              <Text fw={600} mb="xs" size="sm">Anthropic</Text>
              <Stack gap="xs">
                <Switch
                  label="Enable Anthropic"
                  checked={config.providers.anthropic.enabled}
                  onChange={(e) => setProviderEnabled('anthropic', e.currentTarget.checked)}
                />
                <TextInput
                  label="API Key"
                  type="password"
                  placeholder="Leave blank to keep any saved key"
                  value={config.providers.anthropic.api_key || ''}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        anthropic: { ...config.providers.anthropic, api_key: e.target.value },
                      },
                    })
                  }
                />
                <TextInput
                  label="Base URL"
                  placeholder="https://api.anthropic.com"
                  value={config.providers.anthropic.base_url || ''}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        anthropic: { ...config.providers.anthropic, base_url: e.target.value },
                      },
                    })
                  }
                />
                <TextInput
                  label="Model"
                  value={config.providers.anthropic.model}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        anthropic: { ...config.providers.anthropic, model: e.target.value },
                      },
                    })
                  }
                />
              </Stack>
            </Box>

            {/* OpenRouter */}
            <Box p="sm" style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}>
              <Text fw={600} mb="xs" size="sm">OpenRouter</Text>
              <Stack gap="xs">
                <Switch
                  label="Enable OpenRouter"
                  checked={config.providers.openrouter.enabled}
                  onChange={(e) => setProviderEnabled('openrouter', e.currentTarget.checked)}
                />
                <TextInput
                  label="API Key"
                  type="password"
                  placeholder="Leave blank to keep any saved key"
                  value={config.providers.openrouter.api_key || ''}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        openrouter: { ...config.providers.openrouter, api_key: e.target.value },
                      },
                    })
                  }
                />
                <TextInput
                  label="Base URL"
                  value={config.providers.openrouter.base_url}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        openrouter: { ...config.providers.openrouter, base_url: e.target.value },
                      },
                    })
                  }
                />
                <TextInput
                  label="Model"
                  value={config.providers.openrouter.model}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        openrouter: { ...config.providers.openrouter, model: e.target.value },
                      },
                    })
                  }
                />
              </Stack>
            </Box>

            {/* Ollama */}
            <Box p="sm" style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}>
              <Text fw={600} mb="xs" size="sm">Ollama</Text>
              <Stack gap="xs">
                <Switch
                  label="Enable Ollama"
                  checked={config.providers.ollama.enabled}
                  onChange={(e) => setProviderEnabled('ollama', e.currentTarget.checked)}
                />
                <Switch
                  label="Use Ollama Cloud"
                  checked={config.providers.ollama.cloud || false}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        ollama: setOllamaCloud(config.providers.ollama, e.currentTarget.checked),
                      },
                    })
                  }
                />
                {config.providers.ollama.cloud && (
                  <TextInput
                    label="API Key"
                    type="password"
                    placeholder="Leave blank to keep any saved key"
                    value={config.providers.ollama.api_key || ''}
                    onChange={(e) =>
                      setConfig({
                        ...config,
                        providers: {
                          ...config.providers,
                          ollama: { ...config.providers.ollama, api_key: e.target.value },
                        },
                      })
                    }
                  />
                )}
                <TextInput
                  label="Base URL"
                  value={config.providers.ollama.base_url}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        ollama: { ...config.providers.ollama, base_url: e.target.value },
                      },
                    })
                  }
                />
                <TextInput
                  label="Model"
                  value={config.providers.ollama.model}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        ollama: { ...config.providers.ollama, model: e.target.value },
                      },
                    })
                  }
                />
              </Stack>
            </Box>

          </Stack>
        </Tabs.Panel>

        <Tabs.Panel value="llm" px="md" pb="md">
          <Stack gap="sm" mt="sm">
            <ConfigNumberInput
              label="Request Timeout (seconds)"
              description="Maximum time to wait for one LLM request."
              min={1}
              max={3600}
              value={config.llm.timeout_seconds}
              onNumberChange={(timeoutSeconds) =>
                setConfig({ ...config, llm: { ...config.llm, timeout_seconds: timeoutSeconds } })
              }
            />
            <ConfigNumberInput
              label="Total Request Attempts"
              description="Total attempts for transient request and response-read failures. A value of 2 allows the initial request plus one retry."
              min={1}
              max={10}
              value={config.llm.retry_attempts}
              onNumberChange={(retryAttempts) =>
                setConfig({ ...config, llm: { ...config.llm, retry_attempts: retryAttempts } })
              }
            />
            <ConfigNumberInput
              label="Structured Output Retries"
              description="Corrective retries after malformed or empty JSON. A value of 1 allows two structured-output attempts in total."
              min={1}
              max={3}
              value={config.llm.structured_output_retries}
              onNumberChange={(retries) =>
                setConfig({ ...config, llm: { ...config.llm, structured_output_retries: retries } })
              }
            />
            <ConfigNumberInput
              label="Maximum Output Tokens"
              description="Maximum number of tokens requested for each LLM response."
              min={1}
              max={1000000}
              value={config.llm.max_output_tokens}
              onNumberChange={(maxOutputTokens) =>
                setConfig({ ...config, llm: { ...config.llm, max_output_tokens: maxOutputTokens } })
              }
            />
          </Stack>
        </Tabs.Panel>

        <Tabs.Panel value="context" px="md" pb="md">
          <Stack gap="sm" mt="sm">
            <Text size="sm" c="dimmed">
              These limits shape the evidence included in individual model calls. They do not
              limit the duration or total work of a run; those safety limits belong to each
              scenario.
            </Text>
            <ConfigNumberInput
              label="Events Per Expansion"
              description="Maximum related events included when the agent expands the context around a finding."
              min={1}
              value={config.default_limits.max_events_per_expansion}
              onNumberChange={(maxEvents) =>
                setConfig({
                  ...config,
                  default_limits: { ...config.default_limits, max_events_per_expansion: maxEvents },
                })
              }
            />
            <ConfigNumberInput
              label="Evidence Context Tokens"
              description="Approximate token budget for event evidence included in each model call."
              min={1}
              value={config.default_limits.max_context_tokens}
              onNumberChange={(maxTokens) =>
                setConfig({
                  ...config,
                  default_limits: { ...config.default_limits, max_context_tokens: maxTokens },
                })
              }
            />
          </Stack>
        </Tabs.Panel>

        <Tabs.Panel value="privacy" px="md" pb="md">
          <Stack gap="sm" mt="sm">
            <Box>
              <Text component="h3" size="sm" fw={600} m={0}>Where your data goes</Text>
              <Text size="sm" c="dimmed" mt={4}>
                Starting an agent run sends the evidence it uses to your selected model provider.
                Cloud providers process it outside this computer. Ollama uses the server address
                you configure.
              </Text>
              <Text size="xs" c="dimmed" mt={4}>
                Saving these settings does not start a run or send case evidence.
              </Text>
            </Box>
            <Paper
              component="section"
              aria-labelledby="agent-redaction-title"
              withBorder
              p="md"
              radius="sm"
              style={{ borderColor: 'var(--mantine-color-forensicBlue-8)' }}
            >
              <Stack gap="sm">
                <Group justify="space-between" gap="xs">
                  <Group gap="xs">
                    <IconShieldHalf size={18} aria-hidden="true" />
                    <Text id="agent-redaction-title" component="h3" size="sm" fw={600} m={0}>
                      Data redaction
                    </Text>
                  </Group>
                  <Badge color={enabledRedactionCount > 0 ? 'forensicBlue' : 'gray'} variant="light" tt="none">
                    {enabledRedactionCount === 0 ? 'Off · no masking selected' : `${enabledRedactionCount} of 4 enabled`}
                  </Badge>
                </Group>
                <Text size="sm" c="dimmed">
                  Choose what built-in agents mask in evidence sent to a model, local or cloud.
                  Original case evidence stays unchanged.
                </Text>
                <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="xs">
                  {redactionOptions.map((option) => (
                    <Paper key={option.key} withBorder p="sm" radius="sm" bg="dark.7">
                      <Switch
                        label={option.label}
                        description={option.description}
                        labelPosition="left"
                        onLabel="On"
                        offLabel="Off"
                        size="md"
                        color="forensicBlue"
                        checked={config.safety.redaction[option.key]}
                        styles={{
                          body: { justifyContent: 'space-between', alignItems: 'flex-start' },
                          track: { flexShrink: 0 },
                          label: { fontWeight: 600 },
                        }}
                        onChange={(event) => {
                          const enabled = event.currentTarget.checked;
                          setConfig((current) => current ? {
                            ...current,
                            safety: {
                              ...current.safety,
                              redaction: { ...current.safety.redaction, [option.key]: enabled },
                            },
                          } : current);
                        }}
                      />
                      <Text size="xs" c="dimmed" ff="monospace" mt="xs" style={{ overflowWrap: 'anywhere' }}>
                        {option.example}
                      </Text>
                    </Paper>
                  ))}
                </SimpleGrid>
                <Text size="xs" c="dimmed">
                  Masking uses recognized fields and patterns and may miss sensitive text.
                  It can also remove context useful for analysis. Save to apply your choices to new runs.
                </Text>
              </Stack>
            </Paper>
          </Stack>
        </Tabs.Panel>
      </Tabs>

      <Group justify="flex-end" p="sm" style={{ borderTop: '1px solid var(--mantine-color-dark-5)' }}>
        <Button variant="subtle" color="gray" onClick={requestClose}>
          Cancel
        </Button>
        <Button
          color="forensicBlue"
          onClick={handleSave}
          loading={saving}
          disabled={Boolean(storedFileError) && !replaceConfirmed}
        >
          Save
        </Button>
      </Group>

      <Modal
        opened={opened && discardOpen}
        onClose={() => setDiscardOpen(false)}
        title="Discard unsaved changes?"
        size="sm"
        centered
      >
        <Stack gap="md">
          <Text size="sm">Your changes to the agent configuration have not been saved.</Text>
          <Group justify="flex-end">
            <Button variant="default" onClick={() => setDiscardOpen(false)} data-autofocus>
              Keep editing
            </Button>
            <Button
              color="red"
              onClick={() => {
                setDiscardOpen(false);
                onClose();
              }}
            >
              Discard changes
            </Button>
          </Group>
        </Stack>
      </Modal>
    </Modal>
  );
}
