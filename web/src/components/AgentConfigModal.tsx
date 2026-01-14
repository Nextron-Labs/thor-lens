import { useState, useEffect } from 'react';
import {
  Modal,
  Tabs,
  Stack,
  TextInput,
  Switch,
  NumberInput,
  Group,
  Button,
  Text,
  Box,
  Alert,
} from '@mantine/core';
import { IconAlertCircle } from '@tabler/icons-react';
import { getAgentConfig, saveAgentConfig } from '../api/agents';
import type { AgentConfig } from '../api/types';

interface AgentConfigModalProps {
  opened: boolean;
  onClose: () => void;
  onSave?: () => void;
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
      setConfig(data);
    } catch (err) {
      console.error('Failed to load config:', err);
      setError(err instanceof Error ? err.message : 'Failed to load configuration');
      // If config fails to load, create a default config
      setConfig({
        providers: {
          openai: { enabled: false, model: 'gpt-4o-mini', api_key: '', base_url: '' },
          anthropic: { enabled: false, model: 'claude-3-5-sonnet-20241022', api_key: '', base_url: '' },
          ollama: { enabled: true, model: 'llama3.2', api_key: '', base_url: 'http://localhost:11434' },
          gemini: { enabled: false, model: 'gemini-1.5-pro', api_key: '', base_url: '' },
        },
        default_limits: {
          max_events_per_step: 100,
          max_events_per_expansion: 10,
          max_total_actions: 500,
          max_context_tokens: 8000,
          rate_limit_rpm: 60,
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
    setSaving(true);
    try {
      await saveAgentConfig(config);
      onSave?.();
      onClose();
    } catch (err) {
      console.error('Failed to save config:', err);
    } finally {
      setSaving(false);
    }
  };

  if (loading || !config) {
    return (
      <Modal opened={opened} onClose={onClose} title="Agent Configuration" size="xl">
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

  return (
    <Modal
      opened={opened}
      onClose={onClose}
      title="Agent Configuration"
      size="xl"
    >
      <Tabs defaultValue="providers">
        <Tabs.List px="md" pt="sm">
          <Tabs.Tab value="providers">LLM Providers</Tabs.Tab>
          <Tabs.Tab value="limits">Limits</Tabs.Tab>
          <Tabs.Tab value="safety">Safety</Tabs.Tab>
        </Tabs.List>

        <Tabs.Panel value="providers" px="md" pb="md">
          <Stack gap="sm" mt="sm">
            {/* OpenAI */}
            <Box p="sm" style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}>
              <Text fw={600} mb="xs" size="sm">OpenAI</Text>
              <Stack gap="xs">
                <Switch
                  label="Enable OpenAI"
                  checked={config.providers.openai.enabled}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        openai: { ...config.providers.openai, enabled: e.currentTarget.checked },
                      },
                    })
                  }
                />
                <TextInput
                  label="API Key"
                  type="password"
                  placeholder="sk-..."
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
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        anthropic: { ...config.providers.anthropic, enabled: e.currentTarget.checked },
                      },
                    })
                  }
                />
                <TextInput
                  label="API Key"
                  type="password"
                  placeholder="sk-ant-..."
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

            {/* Ollama */}
            <Box p="sm" style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}>
              <Text fw={600} mb="xs" size="sm">Ollama (Local)</Text>
              <Stack gap="xs">
                <Switch
                  label="Enable Ollama"
                  checked={config.providers.ollama.enabled}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        ollama: { ...config.providers.ollama, enabled: e.currentTarget.checked },
                      },
                    })
                  }
                />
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

            {/* Gemini */}
            <Box p="sm" style={{ background: 'var(--mantine-color-dark-7)', borderRadius: 'var(--mantine-radius-sm)' }}>
              <Text fw={600} mb="xs" size="sm">Gemini</Text>
              <Stack gap="xs">
                <Switch
                  label="Enable Gemini"
                  checked={config.providers.gemini.enabled}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        gemini: { ...config.providers.gemini, enabled: e.currentTarget.checked },
                      },
                    })
                  }
                />
                <TextInput
                  label="API Key"
                  type="password"
                  placeholder="AIza..."
                  value={config.providers.gemini.api_key || ''}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        gemini: { ...config.providers.gemini, api_key: e.target.value },
                      },
                    })
                  }
                />
                <TextInput
                  label="Model"
                  value={config.providers.gemini.model}
                  onChange={(e) =>
                    setConfig({
                      ...config,
                      providers: {
                        ...config.providers,
                        gemini: { ...config.providers.gemini, model: e.target.value },
                      },
                    })
                  }
                />
              </Stack>
            </Box>
          </Stack>
        </Tabs.Panel>

        <Tabs.Panel value="limits" px="md" pb="md">
          <Stack gap="sm" mt="sm">
            <NumberInput
              label="Max Events Per Step"
              value={config.default_limits.max_events_per_step}
              onChange={(val) =>
                setConfig({
                  ...config,
                  default_limits: {
                    ...config.default_limits,
                    max_events_per_step: typeof val === 'number' ? val : 100,
                  },
                })
              }
            />
            <NumberInput
              label="Max Total Actions"
              value={config.default_limits.max_total_actions}
              onChange={(val) =>
                setConfig({
                  ...config,
                  default_limits: {
                    ...config.default_limits,
                    max_total_actions: typeof val === 'number' ? val : 500,
                  },
                })
              }
            />
            <NumberInput
              label="Rate Limit (RPM)"
              value={config.default_limits.rate_limit_rpm}
              onChange={(val) =>
                setConfig({
                  ...config,
                  default_limits: {
                    ...config.default_limits,
                    rate_limit_rpm: typeof val === 'number' ? val : 60,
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
