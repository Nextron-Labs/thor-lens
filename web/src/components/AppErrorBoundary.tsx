import { Component, type ErrorInfo, type ReactNode } from 'react';
import { Alert, Box, Button, Center, Code, Stack, Text } from '@mantine/core';
import { IconAlertCircle, IconRefresh } from '@tabler/icons-react';

interface AppErrorBoundaryProps {
  children: ReactNode;
}

interface AppErrorBoundaryState {
  error: Error | null;
}

// Last resort for exceptions thrown while rendering. React unmounts the whole tree when nothing
// catches one, which leaves a blank page. Error boundaries have to be class components.
export class AppErrorBoundary extends Component<AppErrorBoundaryProps, AppErrorBoundaryState> {
  state: AppErrorBoundaryState = { error: null };

  static getDerivedStateFromError(error: unknown): AppErrorBoundaryState {
    return { error: error instanceof Error ? error : new Error(String(error)) };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    console.error('THOR Lens stopped rendering:', error, info.componentStack);
  }

  render() {
    const { error } = this.state;
    if (!error) return this.props.children;

    return (
      <Box className="setup-page">
        <Center mih="100vh" p="xl">
          <Alert
            maw={560}
            color="red"
            title="Something went wrong"
            icon={<IconAlertCircle size={18} />}
            role="alert"
          >
            <Stack gap="md">
              <Text size="sm">
                THOR Lens hit an unexpected error and could not draw this page. Reloading
                usually recovers it.
              </Text>
              <Code
                block
                style={{ maxHeight: 160, overflow: 'auto', overflowWrap: 'anywhere' }}
              >
                {error.message || error.name}
              </Code>
              <Button
                variant="light"
                color="red"
                leftSection={<IconRefresh size={15} />}
                onClick={() => window.location.reload()}
              >
                Reload
              </Button>
            </Stack>
          </Alert>
        </Center>
      </Box>
    );
  }
}
