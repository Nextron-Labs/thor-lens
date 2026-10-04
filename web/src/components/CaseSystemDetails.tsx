import { Alert, Box, Button, Collapse, Divider, Group, Loader, SimpleGrid, Stack, Text, UnstyledButton } from '@mantine/core';
import { IconChevronRight, IconDeviceDesktop } from '@tabler/icons-react';
import { useEffect, useId, useState } from 'react';
import { getCaseSystemInfo } from '../api/client';
import type { CaseSystemInfo } from '../api/types';

interface CaseSystemDetailsProps {
  caseName: string;
  hostnames?: string[];
}

function formatBytes(bytes?: number): string | undefined {
  if (bytes === undefined || !Number.isFinite(bytes) || bytes <= 0) return undefined;
  const unit = bytes >= 1024 ** 3 ? 3 : bytes >= 1024 ** 2 ? 2 : bytes >= 1024 ? 1 : 0;
  return `${new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 }).format(bytes / 1024 ** unit)} ${['B', 'KiB', 'MiB', 'GiB'][unit]}`;
}

function formatUptime(nanoseconds?: number): string | undefined {
  if (nanoseconds === undefined || !Number.isFinite(nanoseconds) || nanoseconds < 0) return undefined;
  const minutes = Math.floor(nanoseconds / 60e9);
  const days = Math.floor(minutes / 1440);
  const hours = Math.floor(minutes % 1440 / 60);
  return days > 0 ? `${days}d ${hours}h` : hours > 0 ? `${hours}h ${minutes % 60}m` : `${minutes}m`;
}

function formatRecordedAt(value?: string): string | undefined {
  if (!value) return undefined;
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return undefined;
  return `${new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone: 'UTC' }).format(date)} UTC`;
}

function DetailFields({ items }: { items: [string, string | undefined][] }) {
  return (
    <Box component="dl" m={0} style={{ display: 'grid', gridTemplateColumns: 'minmax(88px, auto) minmax(0, 1fr)', gap: '6px 16px' }}>
      {items.filter(([, value]) => value).map(([label, value]) => (
        <Box key={label} style={{ display: 'contents' }}>
          <Text component="dt" size="xs" c="dimmed">{label}</Text>
          <Text component="dd" m={0} size="xs" style={{ overflowWrap: 'anywhere' }}>{value}</Text>
        </Box>
      ))}
    </Box>
  );
}

function SystemInfoContent({ info }: { info: CaseSystemInfo }) {
  const { system, scan } = info;
  if (!system && !scan) {
    return <Text size="sm" c="dimmed">This case has no recorded startup system or scan details.</Text>;
  }
  const platform = system?.platform;
  const recordedAt = formatRecordedAt(info.observed_at);
  const network = system?.interfaces?.filter((entry) => entry.ip_address || entry.ipv6_address);
  const cpu = [platform?.proc, system?.cpu_count ? `${system.cpu_count} logical CPUs` : undefined].filter(Boolean).join(' · ');
  const scanUser = [scan?.user, scan?.elevated === true ? 'elevated' : undefined].filter(Boolean).join(' · ');

  return (
    <Stack gap="md">
      <Text size="xs" c="dimmed">
        Latest recorded startup{recordedAt ? ` · ${recordedAt}` : ''}
      </Text>
      <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="xl" verticalSpacing="md">
        {system ? (
          <Stack gap="xs">
            <Text size="sm" fw={600}>System</Text>
            <DetailFields items={[
              ['Hostname', system.hostname || info.hostname],
              ['Domain', system.domain],
              ['System type', system.system_type],
              ['Operating system', [platform?.name, platform?.version].filter(Boolean).join(' ')],
              ['Architecture', platform?.arch],
              ['Kernel', [platform?.kernel_name, platform?.kernel_version].filter(Boolean).join(' ')],
              ['Processor', cpu],
              ['Memory', formatBytes(system.memory)],
              ['Uptime at scan', formatUptime(system.uptime)],
              ['Time zone', system.timezone],
              ['Language', system.language === '?' ? undefined : system.language],
            ]} />
          </Stack>
        ) : null}
        {scan ? (
          <Stack gap="xs">
            <Text size="sm" fw={600}>Scan</Text>
            <DetailFields items={[
              ['THOR version', scan.versions?.thor],
              ['Build', scan.versions?.build],
              ['Signatures', scan.versions?.signatures],
              ['Sigma rules', scan.versions?.sigma_rules],
              ['Scan ID', scan.scan_id],
              ['Run as', scanUser],
              ['Threads', scan.threads !== undefined ? String(scan.threads) : undefined],
              ['CPU limit', scan.cpu_limit !== undefined ? `${scan.cpu_limit}%` : undefined],
              ['File size limit', formatBytes(scan.file_size_limit)],
            ]} />
          </Stack>
        ) : null}
      </SimpleGrid>
      {network?.length ? (
        <Stack gap={6}>
          <Text size="sm" fw={600}>Network addresses</Text>
          {network.map((entry, index) => (
            <Group key={`${entry.name}-${index}`} gap="sm" align="start">
              <Text size="xs" c="dimmed" miw={72}>{entry.name || 'Interface'}</Text>
              <Text size="xs" style={{ overflowWrap: 'anywhere', minWidth: 0 }}>
                {[entry.ip_address, entry.ipv6_address].filter(Boolean).join(' · ')}
              </Text>
            </Group>
          ))}
        </Stack>
      ) : null}
      {scan?.active_modules?.length ? (
        <Stack gap={6}>
          <Text size="sm" fw={600}>Active modules</Text>
          <Text size="xs" c="dimmed" style={{ overflowWrap: 'anywhere' }}>{scan.active_modules.join(', ')}</Text>
        </Stack>
      ) : null}
    </Stack>
  );
}

export function CaseSystemDetails({ caseName, hostnames }: CaseSystemDetailsProps) {
  const [expanded, setExpanded] = useState(false);
  const [info, setInfo] = useState<CaseSystemInfo | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  const panelID = useId();
  const hosts = [...new Map((hostnames ?? []).map((host) => host.trim()).filter(Boolean)
    .map((host) => [host.toLowerCase(), host])).values()];
  const singleHost = hosts.length === 1;

  useEffect(() => {
    if (!expanded || !singleHost || info) return;
    const controller = new AbortController();
    setLoading(true);
    setError(null);
    getCaseSystemInfo(caseName, controller.signal)
      .then((result) => {
        if (!controller.signal.aborted) {
          setInfo(result);
          setLoading(false);
        }
      })
      .catch((reason: unknown) => {
        if (!controller.signal.aborted) {
          setError(reason instanceof Error ? reason.message : 'Unable to load system details.');
          setLoading(false);
        }
      });
    return () => controller.abort();
  }, [caseName, expanded, singleHost, info, attempt]);

  if (!singleHost) return null;

  return (
    <Box mt="sm">
      <UnstyledButton
        onClick={() => {
          if (expanded) setInfo(null);
          setExpanded((value) => !value);
        }}
        aria-expanded={expanded}
        aria-controls={panelID}
        aria-label={`System and scan details for ${caseName}`}
        w="100%"
        py={3}
        style={{ color: 'var(--mantine-color-forensicBlue-3)' }}
      >
        <Group gap={6} wrap="nowrap">
          <IconChevronRight size={14} style={{ flexShrink: 0, transform: expanded ? 'rotate(90deg)' : undefined }} />
          <IconDeviceDesktop size={14} style={{ flexShrink: 0 }} />
          <Text component="span" size="xs" fw={600}>System &amp; scan details</Text>
          <Text component="span" size="xs" c="dimmed" truncate>· {hosts[0]}</Text>
        </Group>
      </UnstyledButton>
      <Collapse in={expanded}>
        <Box id={panelID} pt="sm" pb={4} role="region" aria-label={`Startup details for ${caseName}`}>
          <Divider mb="md" />
          {loading ? (
            <Group gap="xs" role="status"><Loader size="xs" /><Text size="sm" c="dimmed">Loading startup details…</Text></Group>
          ) : error ? (
            <Alert color="red" role="alert">
              <Stack gap="xs">
                <Text size="sm">{error}</Text>
                <Button size="xs" variant="light" color="red" onClick={() => setAttempt((value) => value + 1)}>Try again</Button>
              </Stack>
            </Alert>
          ) : info ? <SystemInfoContent info={info} /> : null}
        </Box>
      </Collapse>
    </Box>
  );
}
