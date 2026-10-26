import { ActionIcon, Box, Button, Group, Paper, Text, Tooltip } from '@mantine/core';
import type { MantineSpacing } from '@mantine/core';
import { IconCheck, IconCopy } from '@tabler/icons-react';
import { useEffect, useRef, useState } from 'react';

export interface CopyFieldProps {
  // The text shown and copied.
  value: string;
  // What the value is, in lower case after the first word ("MCP endpoint",
  // "SSH command"): it names the copy control and the failure message.
  label: string;
  // A preformatted block with a labeled Copy button; otherwise one line of
  // code with an icon button.
  block?: boolean;
  // Why the value cannot be copied yet. Disables the control and is shown
  // below the field.
  disabledReason?: string;
  p?: MantineSpacing;
}

type CopyStatus = { value: string; copied: boolean };

/**
 * Shows a value with a copy control that reports the result: Mantine's
 * CopyButton shows nothing when the write fails. navigator.clipboard is
 * undefined outside a secure context (plain HTTP on a non-loopback host);
 * reading writeText from it then throws inside the try block.
 */
export function CopyField({ value, label, block = false, disabledReason, p = 'sm' }: CopyFieldProps) {
  const [status, setStatus] = useState<CopyStatus | null>(null);
  const timerRef = useRef<number | null>(null);

  useEffect(() => () => {
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
  }, []);

  const copy = async () => {
    let copied = true;
    try {
      await navigator.clipboard.writeText(value);
    } catch {
      copied = false;
    }
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    setStatus({ value, copied });
    timerRef.current = window.setTimeout(() => setStatus(null), copied ? 1_800 : 5_000);
  };

  // A result belongs to the value that was copied, not to a value edited since.
  const result = status?.value === value ? status : null;
  const copied = result?.copied === true;
  const failed = result?.copied === false;
  const disabled = Boolean(disabledReason);
  const sentenceLabel = label.charAt(0).toUpperCase() + label.slice(1);
  const color = copied ? 'green' : failed ? 'red' : 'forensicBlue';
  const tooltip = disabledReason ?? (copied ? 'Copied' : failed ? 'Copy failed' : `Copy ${label}`);

  return (
    <Box>
      <Paper p={p} bg="dark.9" withBorder>
        <Group justify="space-between" wrap="nowrap" gap="sm" align={block ? 'flex-start' : undefined}>
          <Text
            component={block ? 'pre' : 'code'}
            size="sm"
            ff="monospace"
            style={block
              ? { whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', flex: 1 }
              : { overflowWrap: 'anywhere' }}
          >
            {value}
          </Text>
          <Tooltip label={tooltip} withArrow>
            {/* A disabled button gets no pointer events; the span keeps the tooltip. */}
            <span style={{ display: 'flex' }}>
              {block ? (
                <Button
                  type="button"
                  size="compact-xs"
                  variant="light"
                  color={color}
                  leftSection={copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
                  onClick={() => void copy()}
                  disabled={disabled}
                  aria-label={copied ? `${sentenceLabel} copied` : `Copy ${label}`}
                >
                  {copied ? 'Copied' : failed ? 'Copy failed' : 'Copy'}
                </Button>
              ) : (
                <ActionIcon
                  type="button"
                  variant="light"
                  color={color}
                  onClick={() => void copy()}
                  disabled={disabled}
                  aria-label={copied ? `${sentenceLabel} copied` : `Copy ${label}`}
                >
                  {copied ? <IconCheck size={16} /> : <IconCopy size={16} />}
                </ActionIcon>
              )}
            </span>
          </Tooltip>
        </Group>
      </Paper>
      {disabledReason ? (
        <Text size="xs" c="dimmed" mt={4}>{disabledReason}</Text>
      ) : null}
      {failed ? (
        <Text size="xs" c="red.4" role="alert" mt={4}>
          The {label} could not be copied automatically. Select and copy it manually.
        </Text>
      ) : null}
    </Box>
  );
}
