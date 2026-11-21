import type { ScanInitMessage, ScanInitResponse } from '../api/types';
import { formatBytes, formatCount } from './format';

// What a scan said before its first module started, as facts to show. THOR
// sends its "system information" and "THOR invocation information" objects
// as they are in its version and on its platform, so every field that this
// file does not know is shown too, under its own name.

export type Fact = [label: string, value: string];

type JSONObject = Record<string, unknown>;

export function asObject(value: unknown): JSONObject | undefined {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? (value as JSONObject) : undefined;
}

function asText(value: unknown): string | undefined {
  if (typeof value === 'string') return value.trim() || undefined;
  if (typeof value === 'number' && Number.isFinite(value)) return String(value);
  if (typeof value === 'boolean') return value ? 'Yes' : 'No';
  return undefined;
}

function asNumber(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) ? value : undefined;
}

export function asTextList(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  return value.map(asText).filter((entry): entry is string => entry !== undefined);
}

function joined(...parts: Array<string | undefined>): string | undefined {
  return parts.filter(Boolean).join(' ') || undefined;
}

/** "3d 4h", "4h 12m", "12m", "45s" for a duration in nanoseconds, as THOR sends them. */
export function formatNanoseconds(nanoseconds: number | undefined): string | undefined {
  if (nanoseconds === undefined || nanoseconds < 0) return undefined;
  const seconds = Math.floor(nanoseconds / 1e9);
  const minutes = Math.floor(seconds / 60);
  const hours = Math.floor(minutes / 60);
  const days = Math.floor(hours / 24);
  if (days > 0) return `${days}d ${hours % 24}h`;
  if (hours > 0) return `${hours}h ${minutes % 60}m`;
  if (minutes > 0) return `${minutes}m`;
  return `${seconds}s`;
}

function bytes(value: unknown): string | undefined {
  const number = asNumber(value);
  return number !== undefined && number > 0 ? formatBytes(number) : undefined;
}

/** "free_memory_limit" as "Free memory limit". */
export function fieldLabel(key: string): string {
  const words = key.replace(/[_-]+/g, ' ').trim();
  return words ? words[0].toUpperCase() + words.slice(1) : key;
}

const MAX_EXTRA_VALUE = 240;

// A value of a field this file does not know, as text: a list of plain
// values joined, anything else as JSON.
function extraValue(value: unknown): string | undefined {
  if (value === null || value === undefined) return undefined;
  const plain = asText(value);
  if (plain !== undefined) return plain;
  if (typeof value === 'string') return undefined;
  if (Array.isArray(value)) {
    if (value.length === 0) return undefined;
    if (value.every((entry) => asText(entry) !== undefined)) return asTextList(value).join(', ');
  }
  const encoded = JSON.stringify(value);
  if (!encoded || encoded === '{}' || encoded === '[]') return undefined;
  return encoded.length > MAX_EXTRA_VALUE ? `${encoded.slice(0, MAX_EXTRA_VALUE)}…` : encoded;
}

/** The fields of `object` that are not in `known`, each under its own name. */
export function extraFacts(object: JSONObject | undefined, known: readonly string[]): Fact[] {
  if (!object) return [];
  const facts: Fact[] = [];
  for (const [key, value] of Object.entries(object)) {
    if (known.includes(key)) continue;
    const text = extraValue(value);
    if (text !== undefined) facts.push([fieldLabel(key), text]);
  }
  return facts;
}

function present(facts: Array<[string, string | undefined]>): Fact[] {
  return facts.filter((fact): fact is Fact => Boolean(fact[1]));
}

const SYSTEM_KEYS = [
  'type', 'hostname', 'domain', 'platform', 'uptime', 'cpu_count', 'memory', 'timezone', 'language',
  'interfaces', 'system_type', 'mount_points',
];
const PLATFORM_KEYS = ['type', 'name', 'version', 'kernel_name', 'kernel_version', 'proc', 'arch'];

/** The system a scan ran on. */
export function systemFacts(system: JSONObject | undefined): Fact[] {
  if (!system) return [];
  const platform = asObject(system.platform);
  const cpus = asNumber(system.cpu_count);
  const language = asText(system.language);
  return [
    ...present([
      ['Hostname', asText(system.hostname)],
      ['Domain', asText(system.domain)],
      ['System type', asText(system.system_type)],
      ['Operating system', joined(asText(platform?.name), asText(platform?.version))],
      ['Architecture', asText(platform?.arch)],
      ['Kernel', joined(asText(platform?.kernel_name), asText(platform?.kernel_version))],
      ['Processor', [asText(platform?.proc), cpus !== undefined ? `${formatCount(cpus)} logical CPUs` : undefined]
        .filter(Boolean).join(' · ') || undefined],
      ['Memory', bytes(system.memory)],
      ['Uptime at start', formatNanoseconds(asNumber(system.uptime))],
      ['Time zone', asText(system.timezone)],
      ['Language', language === '?' ? undefined : language],
    ]),
    ...extraFacts(platform, PLATFORM_KEYS),
    ...extraFacts(system, SYSTEM_KEYS),
  ];
}

export interface NetworkInterface {
  name: string;
  addresses: string[];
  mac?: string;
}

/** The interfaces that have an address, and how many have none. */
export function networkInterfaces(system: JSONObject | undefined): { addressed: NetworkInterface[]; without: number } {
  const addressed: NetworkInterface[] = [];
  let without = 0;
  const entries = Array.isArray(system?.interfaces) ? system.interfaces : [];
  for (const entry of entries) {
    const item = asObject(entry);
    if (!item) continue;
    // A link-local IPv6 address is one every interface has by itself.
    const addresses = [asText(item.ip_address), asText(item.ipv6_address)]
      .filter((address): address is string => address !== undefined);
    const routable = addresses.filter((address) => !address.toLowerCase().startsWith('fe80:'));
    if (routable.length === 0) {
      without += 1;
      continue;
    }
    addressed.push({ name: asText(item.name) ?? 'Interface', addresses: routable, mac: asText(item.mac_address) });
  }
  return { addressed, without };
}

export interface MountPoint {
  target: string;
  detail: string;
}

const MOUNT_KEYS = ['target', 'fs_type', 'source', 'class'];

/**
 * The local and network volumes of the system, each with what THOR says
 * about it, and how many other mount points (pseudo file systems) there are.
 * THOR 11.0 names the file system and the device; a size is shown when a
 * version sends one.
 */
export function mountPoints(system: JSONObject | undefined): { volumes: MountPoint[]; others: number } {
  const volumes: MountPoint[] = [];
  let others = 0;
  const entries = Array.isArray(system?.mount_points) ? system.mount_points : [];
  for (const entry of entries) {
    const item = asObject(entry);
    const target = asText(item?.target);
    if (!item || !target) continue;
    const kind = asText(item.class)?.toLowerCase();
    if (kind === 'pseudo') {
      others += 1;
      continue;
    }
    const extras = Object.entries(item)
      .filter(([key]) => !MOUNT_KEYS.includes(key))
      .map(([key, value]) => {
        const number = asNumber(value);
        const text = number !== undefined && /size|total|free|used|avail|capacity/i.test(key)
          ? formatBytes(number)
          : extraValue(value);
        return text ? `${fieldLabel(key).toLowerCase()} ${text}` : undefined;
      });
    volumes.push({
      target,
      detail: [asText(item.fs_type), asText(item.source), kind && kind !== 'local' ? kind : undefined, ...extras]
        .filter(Boolean).join(' · '),
    });
  }
  return { volumes, others };
}

const SCAN_KEYS = [
  'type', 'versions', 'arguments', 'scan_id', 'thor_dir', 'user', 'elevated', 'outputs', 'active_modules',
  'active_features', 'threads', 'timeout', 'cpu_limit', 'free_memory_limit', 'file_size_limit', 'license',
  'fp_filters',
];
const VERSION_KEYS = ['thor', 'build', 'signatures', 'sigma_rules'];
const LICENSE_KEYS = ['owner', 'license_type', 'starts', 'expires', 'scanner'];

/** How THOR was started: its versions, the account, its limits and license. */
export function scanFacts(scan: JSONObject | undefined): Fact[] {
  if (!scan) return [];
  const versions = asObject(scan.versions);
  const license = asObject(scan.license);
  const cpuLimit = asNumber(scan.cpu_limit);
  const validity = [asText(license?.starts), asText(license?.expires)].filter(Boolean).join(' to ');
  return [
    ...present([
      ['THOR version', asText(versions?.thor)],
      ['Build', asText(versions?.build)],
      ['Signatures', asText(versions?.signatures)],
      ['Sigma rules', asText(versions?.sigma_rules)],
      ['Run as', asText(scan.user)],
      // THOR reads less of a system without elevated rights.
      ['Elevated', typeof scan.elevated === 'boolean' ? (scan.elevated ? 'Yes' : 'No') : undefined],
      ['THOR directory', asText(scan.thor_dir)],
      ['Threads', asText(scan.threads)],
      ['CPU limit', cpuLimit !== undefined ? `${cpuLimit}%` : undefined],
      ['Free memory limit', bytes(scan.free_memory_limit)],
      ['File size limit', bytes(scan.file_size_limit)],
      ['Timeout', formatNanoseconds(asNumber(scan.timeout))],
      ['License', [asText(license?.license_type), asText(license?.owner), asText(license?.scanner)]
        .filter(Boolean).join(' · ') || undefined],
      ['License valid', validity || undefined],
    ]),
    ...extraFacts(versions, VERSION_KEYS),
    ...extraFacts(license, LICENSE_KEYS),
    ...extraFacts(scan, SCAN_KEYS),
  ];
}

// What the server puts in place of the value of a secret argument.
const NOT_SHOWN = '(not shown)';

/**
 * The command line of the scan, each argument quoted where a shell needs it.
 * The server has replaced the values of secret arguments.
 */
export function commandLine(scan: JSONObject | undefined): string | undefined {
  const parts = asTextList(scan?.arguments);
  if (parts.length === 0) return undefined;
  return parts
    .map((part) => (
      part.endsWith(NOT_SHOWN) || /^[\w@%+=:,./-]+$/.test(part) ? part : `'${part.replace(/'/g, "'\\''")}'`
    ))
    .join(' ');
}

/** What the scan writes, as "JSON: host_thor.jsonl". */
export function scanOutputs(scan: JSONObject | undefined): string[] {
  const outputs = Array.isArray(scan?.outputs) ? scan.outputs : [];
  return outputs
    .map((entry) => {
      const item = asObject(entry);
      return [asText(item?.kind), asText(item?.output)].filter(Boolean).join(': ');
    })
    .filter(Boolean);
}

/** A startup message of a level that needs attention. */
export function isNotableMessage(message: ScanInitMessage): boolean {
  const level = message.level?.toLowerCase() ?? '';
  return level === 'warning' || level === 'error' || level === 'alert';
}

/** A message's fields as "file /opt/x.txt · type domain". */
export function messageFields(message: ScanInitMessage): string {
  return extraFacts(asObject(message.fields), []).map(([label, value]) => `${label.toLowerCase()} ${value}`).join(' · ');
}

/** Whether the answer holds anything to show. */
export function hasScanInit(init: ScanInitResponse): boolean {
  return Boolean(init.system || init.scan || init.disabled_components || init.messages.length > 0);
}
