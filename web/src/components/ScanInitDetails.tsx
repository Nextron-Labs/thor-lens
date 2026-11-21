import { Box, Button, Group, Loader, Text } from '@mantine/core';
import { useEffect, useState } from 'react';
import { getScanInit } from '../api/client';
import type { ScanInitMessage, ScanInitResponse } from '../api/types';
import { formatCount } from '../utils/format';
import {
  asObject,
  asTextList,
  commandLine,
  hasScanInit,
  isNotableMessage,
  messageFields,
  mountPoints,
  networkInterfaces,
  scanFacts,
  scanOutputs,
  systemFacts,
  type Fact,
} from '../utils/scanInit';
import { Disclosure } from './Disclosure';
import './ScanInitDetails.css';

// What a received scan said before its first module started: the system it
// ran on, how THOR was started, and its startup messages. The scans table
// shows it below a row, the live view in the details of a host. It is read
// from the scan's stored log when it is opened.

function Facts({ facts }: { facts: Fact[] }) {
  return (
    <dl className="lens-init-facts">
      {facts.map(([label, value], index) => (
        // A field THOR names twice, in two objects, has two rows.
        <Box key={`${label}:${index}`} style={{ display: 'contents' }}>
          <dt>{label}</dt>
          <dd data-value={label === 'Elevated' ? value : undefined}>{value}</dd>
        </Box>
      ))}
    </dl>
  );
}

function Section({ title, count, children }: { title: string; count?: number; children: React.ReactNode }) {
  return (
    <section className="lens-init-section">
      <h4>{title}{count !== undefined ? <span> · {formatCount(count)}</span> : null}</h4>
      {children}
    </section>
  );
}

function NameList({ names }: { names: string[] }) {
  return <p className="lens-init-names">{names.join(', ')}</p>;
}

function Messages({ messages }: { messages: ScanInitMessage[] }) {
  return (
    <ul className="lens-init-messages">
      {messages.map((message, index) => {
        const fields = messageFields(message);
        return (
          <li key={index} data-level={message.level?.toLowerCase()}>
            <span className="lens-init-level">{message.level || 'Info'}</span>
            <span className="lens-init-module">{message.module}</span>
            <span>{message.message}{fields ? <span className="lens-init-fields"> · {fields}</span> : null}</span>
          </li>
        );
      })}
    </ul>
  );
}

function Content({ init }: { init: ScanInitResponse }) {
  if (!hasScanInit(init)) {
    return (
      <Text size="xs" c="dimmed">
        The stored log of this scan holds no startup records: THOR sent none, or the scan was cut off before them.
      </Text>
    );
  }
  const system = asObject(init.system);
  const scan = asObject(init.scan);
  const disabled = asObject(init.disabled_components);
  const system_ = systemFacts(system);
  const scan_ = scanFacts(scan);
  const network = networkInterfaces(system);
  const mounts = mountPoints(system);
  const command = commandLine(scan);
  const outputs = scanOutputs(scan);
  const activeModules = asTextList(scan?.active_modules);
  const activeFeatures = asTextList(scan?.active_features);
  const disabledModules = asTextList(disabled?.modules);
  const disabledFeatures = asTextList(disabled?.features);
  const notable = init.messages.filter(isNotableMessage);
  const others = init.messages.filter((message) => !isNotableMessage(message));

  return (
    <div className="lens-init">
      {notable.length > 0 ? (
        <Section title="Startup warnings" count={notable.length}>
          <Messages messages={notable} />
        </Section>
      ) : null}
      <div className="lens-init-columns">
        {system_.length > 0 ? <Section title="System"><Facts facts={system_} /></Section> : null}
        {scan_.length > 0 ? <Section title="Scan"><Facts facts={scan_} /></Section> : null}
        {network.addressed.length > 0 || network.without > 0 ? (
          <Section title="Network addresses">
            {network.addressed.length > 0 ? (
              <Facts facts={network.addressed.map((entry) => [
                entry.name,
                [...entry.addresses, entry.mac ? `MAC ${entry.mac}` : ''].filter(Boolean).join(' · '),
              ])}
              />
            ) : null}
            {network.without > 0 ? (
              <p className="lens-init-note">
                {formatCount(network.without)} {network.without === 1 ? 'interface' : 'interfaces'} without
                a routable address {network.without === 1 ? 'is' : 'are'} not listed.
              </p>
            ) : null}
          </Section>
        ) : null}
        {mounts.volumes.length > 0 || mounts.others > 0 ? (
          <Section title="Volumes">
            {mounts.volumes.length > 0 ? (
              <Facts facts={mounts.volumes.map((volume) => [volume.target, volume.detail || '—'])} />
            ) : null}
            <p className="lens-init-note">
              {mounts.others > 0
                ? `${formatCount(mounts.others)} pseudo file ${mounts.others === 1 ? 'system is' : 'systems are'} not listed. `
                : ''}
              THOR names the file system and the device of a volume, and a size only where its version sends one.
            </p>
          </Section>
        ) : null}
      </div>
      {command ? (
        <Section title="Command line">
          <pre className="lens-init-code">{command}</pre>
        </Section>
      ) : null}
      {outputs.length > 0 ? (
        <Section title="Outputs">
          <NameList names={outputs} />
        </Section>
      ) : null}
      {activeModules.length > 0 ? (
        <Section title="Active modules" count={activeModules.length}>
          <NameList names={activeModules} />
        </Section>
      ) : null}
      {activeFeatures.length > 0 ? (
        <Section title="Active features" count={activeFeatures.length}>
          <NameList names={activeFeatures} />
        </Section>
      ) : null}
      {disabledModules.length > 0 || disabledFeatures.length > 0 ? (
        <Section title="Disabled components" count={disabledModules.length + disabledFeatures.length}>
          {typeof disabled?.reason === 'string' && disabled.reason ? (
            <p className="lens-init-note">{disabled.reason}</p>
          ) : null}
          {disabledModules.length > 0 ? <NameList names={[`Modules: ${disabledModules.join(', ')}`]} /> : null}
          {disabledFeatures.length > 0 ? <NameList names={[`Features: ${disabledFeatures.join(', ')}`]} /> : null}
        </Section>
      ) : null}
      {others.length > 0 ? (
        // A scan that sent no system and scan objects (THOR 10) has only these.
        <Disclosure
          label={`Other startup messages · ${formatCount(others.length)}${init.more_messages ? '+' : ''}`}
          defaultOpen={!system && !scan}
        >
          <Messages messages={others} />
          {init.more_messages ? (
            <p className="lens-init-note">Later startup messages are in the scan&rsquo;s log.</p>
          ) : null}
        </Disclosure>
      ) : null}
    </div>
  );
}

export function ScanInitDetails({ caseName, fileName }: { caseName: string; fileName: string }) {
  const [init, setInit] = useState<ScanInitResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setInit(null);
    setError(null);
    getScanInit(caseName, fileName, controller.signal)
      .then((response) => {
        if (controller.signal.aborted) return;
        if (!Array.isArray(response?.messages)) throw new Error('unexpected answer');
        setInit(response);
      })
      .catch((reason: unknown) => {
        if (!controller.signal.aborted) {
          setError(reason instanceof Error ? reason.message : 'The startup details could not be loaded.');
        }
      });
    return () => controller.abort();
  }, [caseName, fileName, attempt]);

  if (error) {
    return (
      <Group gap="sm" role="alert" wrap="wrap">
        <Text size="xs" c="red.3">The startup details could not be loaded: {error}</Text>
        <Button size="compact-xs" variant="default" onClick={() => setAttempt((value) => value + 1)}>Try again</Button>
      </Group>
    );
  }
  if (!init) {
    return (
      <Group gap="xs" role="status">
        <Loader size="xs" />
        <Text size="xs" c="dimmed">Reading the start of the scan&rsquo;s log…</Text>
      </Group>
    );
  }
  return <Content init={init} />;
}
