import { useState, useEffect } from 'react';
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
} from '@mantine/core';
import { IconAlertCircle } from '@tabler/icons-react';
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

export function AgentConfigModal({ opened, onClose, onSave }: AgentConfigModalProps) {
  const [config, setConfig] = useState<AgentConfig | null>(null);
  const [saving, setSaving] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (opened) {
      loadConfig();
    }
  }, [opened]);

  const loadConfig = async () => {
    setLoading(true);
    setError(null);
    try {
      const data = await getAgentConfig();
      setConfig(normalizeAgentConfig(data));
    } catch (err) {
      console.error('Failed to load config:', err);
      setError(err instanceof Error ? err.message : 'Failed to load configuration');
      // If config fails to load, create a default config
      setConfig({
        default_provider: '',
        providers: defaultProviders,
        llm: defaultLLMConfig,
        default_limits: {
          max_events_per_expansion: 10,
          max_context_tokens: 8000,
        },
        safety: {
          require_cloud_explicit: true,
          redaction: {
            strip_hostnames: false,
            strip_usernames: false,
            strip_paths: false,
            strip_ips: false,
          },
        },
      });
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
        <Stack gap="md">
          <Text>Loading configuration...</Text>
          {error && (
            <Alert icon={<IconAlertCircle size={16} />} title="Error" color="red" variant="light">
              {error}
              <Text size="xs" mt="xs" c="dimmed">
                Using default configuration. You can still modify and save it.
              </Text>
            </Alert>
          )}
        </Stack>
      </Modal>
    );
  }

  const enabledProviderOptions = supportedProviders
    .filter((provider) => config.providers[provider].enabled)
    .map((provider) => ({ value: provider, label: providerLabels[provider] }));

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
      onClose={onClose}
      title="Agent Configuration"
      size="xl"
      closeButtonProps={{ 'aria-label': 'Close agent configuration' }}
    >
      {error && (
        <Alert icon={<IconAlertCircle size={16} />} title="Error" color="red" variant="light" mb="md">
          {error}
        </Alert>
      )}
      <Tabs defaultValue="providers">
        <Tabs.List px="md" pt="sm">
          <Tabs.Tab value="providers">LLM Providers</Tabs.Tab>
          <Tabs.Tab value="llm">Reliability</Tabs.Tab>
          <Tabs.Tab value="context">Context</Tabs.Tab>
          <Tabs.Tab value="safety">Safety</Tabs.Tab>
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
                  placeholder="Leave blank to keep the stored key"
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
                  placeholder="Leave blank to keep the stored key"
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
                  placeholder="Leave blank to keep the stored key"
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
                    placeholder="Leave blank to keep the stored key"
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
            <NumberInput
              label="Request Timeout (seconds)"
              description="Maximum time to wait for one LLM request."
              min={1}
              max={3600}
              value={config.llm.timeout_seconds}
              onChange={(val) =>
                setConfig({
                  ...config,
                  llm: {
                    ...config.llm,
                    timeout_seconds: typeof val === 'number' ? val : defaultLLMConfig.timeout_seconds,
                  },
                })
              }
            />
            <NumberInput
              label="Total Request Attempts"
              description="Total attempts for transient request and response-read failures. A value of 2 allows the initial request plus one retry."
              min={1}
              max={10}
              value={config.llm.retry_attempts}
              onChange={(val) =>
                setConfig({
                  ...config,
                  llm: {
                    ...config.llm,
                    retry_attempts: typeof val === 'number' ? val : defaultLLMConfig.retry_attempts,
                  },
                })
              }
            />
            <NumberInput
              label="Structured Output Retries"
              description="Corrective retries after malformed or empty JSON. A value of 1 allows two structured-output attempts in total."
              min={1}
              max={3}
              value={config.llm.structured_output_retries}
              onChange={(val) =>
                setConfig({
                  ...config,
                  llm: {
                    ...config.llm,
                    structured_output_retries:
                      typeof val === 'number' ? val : defaultLLMConfig.structured_output_retries,
                  },
                })
              }
            />
            <NumberInput
              label="Maximum Output Tokens"
              description="Maximum number of tokens requested for each LLM response."
              min={1}
              max={1000000}
              value={config.llm.max_output_tokens}
              onChange={(val) =>
                setConfig({
                  ...config,
                  llm: {
                    ...config.llm,
                    max_output_tokens: typeof val === 'number' ? val : defaultLLMConfig.max_output_tokens,
                  },
                })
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
            <NumberInput
              label="Events Per Expansion"
              description="Maximum related events included when the agent expands the context around a finding."
              min={1}
              value={config.default_limits.max_events_per_expansion}
              onChange={(val) =>
                setConfig({
                  ...config,
                  default_limits: {
                    ...config.default_limits,
                    max_events_per_expansion: typeof val === 'number' ? val : 10,
                  },
                })
              }
            />
            <NumberInput
              label="Evidence Context Tokens"
              description="Approximate token budget for event evidence included in each model call."
              min={1}
              value={config.default_limits.max_context_tokens}
              onChange={(val) =>
                setConfig({
                  ...config,
                  default_limits: {
                    ...config.default_limits,
                    max_context_tokens: typeof val === 'number' ? val : 8000,
                  },
                })
              }
            />
          </Stack>
        </Tabs.Panel>

        <Tabs.Panel value="safety" px="md" pb="md">
          <Stack gap="sm" mt="sm">
            <Switch
              label="Require --allow-cloud flag for cloud providers"
              checked={config.safety.require_cloud_explicit}
              onChange={(e) =>
                setConfig({
                  ...config,
                  safety: {
                    ...config.safety,
                    require_cloud_explicit: e.currentTarget.checked,
                  },
                })
              }
            />
            <Text size="sm" fw={600} mt="sm">Redaction Settings</Text>
            <Switch
              label="Strip hostnames"
              checked={config.safety.redaction.strip_hostnames}
              onChange={(e) =>
                setConfig({
                  ...config,
                  safety: {
                    ...config.safety,
                    redaction: {
                      ...config.safety.redaction,
                      strip_hostnames: e.currentTarget.checked,
                    },
                  },
                })
              }
            />
            <Switch
              label="Strip usernames"
              checked={config.safety.redaction.strip_usernames}
              onChange={(e) =>
                setConfig({
                  ...config,
                  safety: {
                    ...config.safety,
                    redaction: {
                      ...config.safety.redaction,
                      strip_usernames: e.currentTarget.checked,
                    },
                  },
                })
              }
            />
            <Switch
              label="Strip paths"
              checked={config.safety.redaction.strip_paths}
              onChange={(e) =>
                setConfig({
                  ...config,
                  safety: {
                    ...config.safety,
                    redaction: {
                      ...config.safety.redaction,
                      strip_paths: e.currentTarget.checked,
                    },
                  },
                })
              }
            />
            <Switch
              label="Strip IPs"
              checked={config.safety.redaction.strip_ips}
              onChange={(e) =>
                setConfig({
                  ...config,
                  safety: {
                    ...config.safety,
                    redaction: {
                      ...config.safety.redaction,
                      strip_ips: e.currentTarget.checked,
                    },
                  },
                })
              }
            />
          </Stack>
        </Tabs.Panel>
      </Tabs>

      <Group justify="flex-end" p="sm" style={{ borderTop: '1px solid var(--mantine-color-dark-5)' }}>
        <Button variant="subtle" color="gray" onClick={onClose}>
          Cancel
        </Button>
        <Button color="forensicBlue" onClick={handleSave} loading={saving}>
          Save
        </Button>
      </Group>
    </Modal>
  );
}
