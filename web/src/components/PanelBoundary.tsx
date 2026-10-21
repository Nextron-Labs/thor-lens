import { Component, type ErrorInfo, type ReactNode } from 'react';
import { Alert, Box, ScrollArea, Tabs, Text } from '@mantine/core';
import { IconAlertTriangle } from '@tabler/icons-react';

interface PanelBoundaryProps {
  // Names the view in the console message.
  label: string;
  // A failure is cleared when this changes, for example when another event is selected.
  resetKey: string;
  // Plain-text version of the content, shown under the message. Only called after a failure.
  plainText?: () => string;
  children: ReactNode;
}

interface PanelBoundaryState {
  error: Error | null;
}

// Keeps a render failure in one view from unmounting the whole page: the view shows what went
// wrong (and its plain text, when there is some) while the rest of the UI keeps working.
export class PanelBoundary extends Component<PanelBoundaryProps, PanelBoundaryState> {
  state: PanelBoundaryState = { error: null };

  static getDerivedStateFromError(error: unknown): PanelBoundaryState {
    return { error: error instanceof Error ? error : new Error(String(error)) };
  }

  componentDidCatch(error: unknown, info: ErrorInfo) {
    console.error(`Could not render the ${this.props.label} view:`, error, info.componentStack);
  }

  componentDidUpdate(prevProps: PanelBoundaryProps) {
    if (this.state.error && prevProps.resetKey !== this.props.resetKey) {
      this.setState({ error: null });
    }
  }

  // The fallback must not throw, or the error moves on to the next boundary.
  private fallbackText(): string {
    try {
      return this.props.plainText?.() ?? '';
    } catch {
      return '';
    }
  }

  render() {
    const { error } = this.state;
    if (!error) return this.props.children;

    const text = this.fallbackText();
    return (
      <ScrollArea h="100%" p="xs" scrollbarSize={6}>
        <Alert
          color="red"
          variant="light"
          icon={<IconAlertTriangle size={16} />}
          title="Could not render this view"
          role="alert"
        >
          <Text size="xs" style={{ overflowWrap: 'anywhere' }}>
            {error.message || error.name}
          </Text>
        </Alert>
        {text ? (
          <Box
            component="pre"
            mt="xs"
            ff="monospace"
            style={{ fontSize: 12, lineHeight: 1.5, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}
          >
            {text}
          </Box>
        ) : null}
      </ScrollArea>
    );
  }
}

interface GuardedTabPanelProps {
  value: string;
  resetKey: string;
  plainText?: () => string;
  children: ReactNode;
}

// A Tabs.Panel whose body sits inside a PanelBoundary, so one failing tab leaves the others usable.
export function GuardedTabPanel({ value, resetKey, plainText, children }: GuardedTabPanelProps) {
  return (
    <Tabs.Panel value={value}>
      <PanelBoundary label={value} resetKey={resetKey} plainText={plainText}>
        {children}
      </PanelBoundary>
    </Tabs.Panel>
  );
}
