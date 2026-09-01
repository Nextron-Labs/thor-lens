import { useCallback, useEffect, useState } from 'react';
import { Alert, Box, Button, Center, Loader, Stack, Text } from '@mantine/core';
import { IconAlertCircle, IconRefresh } from '@tabler/icons-react';
import App from './App';
import { SetupPage, type SetupTab } from './components/SetupPage';
import { closeCase, getAppState } from './api/client';
import type { ServerAppState } from './api/types';

type BootstrapState =
  | { status: 'loading' }
  | { status: 'error'; title: string; message: string }
  | { status: 'setup'; appState: ServerAppState }
  | { status: 'ready'; caseKey: string };

interface BootstrapError {
  title: string;
  message: string;
}

function bootstrapError(error: unknown): BootstrapError {
  const message = error instanceof Error
    ? error.message
    : 'TorLens could not determine the server state.';

  if (message.includes('404') && message.includes('API endpoint not found')) {
    return {
      title: 'TorLens needs to be restarted',
      message: 'An older TorLens server is still running. Stop that process, start the newly built TorLens binary again, and then try again.',
    };
  }

  return { title: 'TorLens is not available', message };
}

export default function RootApp() {
  const [bootstrap, setBootstrap] = useState<BootstrapState>({ status: 'loading' });
  const [reloadVersion, setReloadVersion] = useState(0);
  const [setupInitialTab, setSetupInitialTab] = useState<SetupTab>('import');

  const handleCloseCase = useCallback(async (targetTab: SetupTab = 'cases') => {
    const appState = await closeCase();
    if (appState.mode !== 'setup') {
      throw new Error('TorLens did not return to the start page.');
    }
    setSetupInitialTab(targetTab);
    setBootstrap({ status: 'setup', appState });
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    setBootstrap({ status: 'loading' });

    void getAppState(controller.signal)
      .then((appState) => {
        if (appState.mode === 'ready') {
          setBootstrap({
            status: 'ready',
            caseKey: appState.active_case?.name || 'active-case',
          });
          return;
        }
        setBootstrap({ status: 'setup', appState });
      })
      .catch((error: unknown) => {
        if (error instanceof DOMException && error.name === 'AbortError') return;
        setBootstrap({ status: 'error', ...bootstrapError(error) });
      });

    return () => controller.abort();
  }, [reloadVersion]);

  if (bootstrap.status === 'ready') {
    return (
      <App
        key={bootstrap.caseKey}
        onCloseCase={() => handleCloseCase('cases')}
        onReviewReceiver={() => handleCloseCase('receiver')}
      />
    );
  }

  if (bootstrap.status === 'setup') {
    return (
      <SetupPage
        initialImport={bootstrap.appState.active_import}
        initialIngestion={bootstrap.appState.ingestion}
        initialMCP={bootstrap.appState.mcp}
        initialTab={setupInitialTab}
        onReady={(caseName) => setBootstrap({ status: 'ready', caseKey: caseName })}
      />
    );
  }

  return (
    <Box className="setup-page">
      <Center mih="100vh" p="xl">
        {bootstrap.status === 'loading' ? (
          <Stack align="center" gap="sm" role="status" aria-live="polite">
            <Loader color="forensicBlue" />
            <Text c="dimmed">Connecting to TorLens…</Text>
          </Stack>
        ) : (
          <Alert
            maw={560}
            color="red"
            title={bootstrap.title}
            icon={<IconAlertCircle size={18} />}
            role="alert"
          >
            <Stack gap="md">
              <Text size="sm">{bootstrap.message}</Text>
              <Button
                variant="light"
                color="red"
                leftSection={<IconRefresh size={15} />}
                onClick={() => setReloadVersion((version) => version + 1)}
              >
                Try again
              </Button>
            </Stack>
          </Alert>
        )}
      </Center>
    </Box>
  );
}
