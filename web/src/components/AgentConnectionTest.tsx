import { useEffect, useRef, useState } from 'react';
import { Button, Group, Text } from '@mantine/core';
import { testAgentConnection } from '../api/agents';
import type { LLMProviderName, ProviderConfig } from '../api/types';

interface AgentConnectionTestProps {
  provider: LLMProviderName;
  label: string;
  // The settings as shown, saved or not.
  settings: ProviderConfig;
}

type TestState =
  | { status: 'idle' }
  | { status: 'running' }
  | { status: 'ok'; seconds: number }
  | { status: 'failed'; reason: string };

// Asks the model for one short answer with the settings in the dialog, so that
// a wrong address, key or model shows before a run. No case data is sent.
export function AgentConnectionTest({ provider, label, settings }: AgentConnectionTestProps) {
  const [state, setState] = useState<TestState>({ status: 'idle' });
  const request = useRef<AbortController | null>(null);
  const tested = [settings.base_url, settings.model, settings.api_key, settings.has_key, settings.cloud].join('\n');

  // A result belongs to the settings it was made with.
  useEffect(() => {
    setState({ status: 'idle' });
    return () => request.current?.abort();
  }, [tested]);

  const run = async () => {
    const controller = new AbortController();
    request.current = controller;
    setState({ status: 'running' });
    try {
      const result = await testAgentConnection(
        provider,
        {
          ...settings,
          api_key: (settings.api_key ?? '').trim(),
          base_url: (settings.base_url ?? '').trim(),
        },
        controller.signal,
      );
      if (controller.signal.aborted) return;
      setState(result.ok
        ? { status: 'ok', seconds: result.duration_ms / 1000 }
        : { status: 'failed', reason: result.error || 'The server gave no reason.' });
    } catch (err) {
      if (controller.signal.aborted) return;
      setState({ status: 'failed', reason: err instanceof Error ? err.message : 'The test failed.' });
    }
  };

  return (
    <Group gap="sm" align="center" wrap="nowrap">
      <Button
        variant="default"
        size="xs"
        style={{ flexShrink: 0 }}
        aria-label={`Test the connection to ${label}`}
        loading={state.status === 'running'}
        onClick={() => void run()}
      >
        Test connection
      </Button>
      <Text
        size="xs"
        role="status"
        c={state.status === 'ok' ? 'teal' : state.status === 'failed' ? 'red' : 'dimmed'}
        style={{ overflowWrap: 'anywhere', minWidth: 0 }}
      >
        {state.status === 'running' && 'Waiting for the model. A local server may need a minute to load it.'}
        {state.status === 'ok' && `The model answered in ${state.seconds.toFixed(1)} s.`}
        {state.status === 'failed' && state.reason}
      </Text>
    </Group>
  );
}
