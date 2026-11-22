import type { ProcessConnection, ProcessMemoryFinding, ProcessTreeNode, SystemScan } from '../api/types';
import { sameAccount } from './systemTree';

// The processes around the pivot of a process tree: what started it, what it
// started, and what its parent started beside it.
export interface ProcessLineage {
  // The root first, the pivot's parent last.
  ancestors: ProcessTreeNode[];
  pivot: ProcessTreeNode;
  children: ProcessTreeNode[];
  siblings: ProcessTreeNode[];
}

export function processLineage(nodes: ProcessTreeNode[], pivotNodeId: number): ProcessLineage | null {
  const pivot = nodes.find((node) => node.id === pivotNodeId);
  if (!pivot) return null;
  return {
    ancestors: nodes.filter((node) => node.relation === 'ancestor'),
    pivot,
    children: nodes.filter((node) => node.relation === 'child'),
    siblings: nodes.filter((node) => node.relation === 'sibling'),
  };
}

// What a process is called in a tree: its name, the file name of its image,
// or its PID when THOR could read neither.
export function processLabel(node: ProcessTreeNode): string {
  const name = node.name?.trim();
  if (name) return name;
  const image = node.image?.trim();
  if (image) return image.slice(Math.max(image.lastIndexOf('\\'), image.lastIndexOf('/')) + 1) || image;
  return node.pid !== undefined ? `PID ${node.pid}` : 'Unknown process';
}

// Why a node has no event, as a sentence for its tooltip; undefined for a
// logged process.
export function unloggedProcessNote(node: ProcessTreeNode): string | undefined {
  if (node.source === 'parent_info') {
    return 'THOR did not log this process as an object of its own. Its PID, image and command line come from what a child recorded about its parent.';
  }
  if (node.source === 'tree') {
    return 'THOR names this ancestor only by its image in a descendant\'s process chain. It no longer ran when THOR scanned, so it has no PID here.';
  }
  return undefined;
}

// The flags that narrow a process list besides its text filter.
export interface ProcessFlags {
  // Listens on a port or holds a connection to a remote address.
  network?: boolean;
  // The process has this score or a higher one.
  minScore?: number;
  // PE-Sieve reported something for its memory.
  memory?: boolean;
  // The process runs as this account.
  owner?: string | null;
}

function matchesProcess(node: ProcessTreeNode, needle: string): boolean {
  if ([node.name, node.image, node.command, node.owner, node.session, node.pid?.toString()]
    .some((value) => value?.toLowerCase().includes(needle))) {
    return true;
  }
  // A port matches as a number or as ":80".
  const port = needle.startsWith(':') ? needle.slice(1) : needle;
  return /^\d+$/.test(port) && Boolean(node.listen_ports?.some((listened) => String(listened) === port));
}

function hasProcessFlags(node: ProcessTreeNode, flags: ProcessFlags): boolean {
  if (flags.network && !(node.listen_ports?.length || node.remote_connections)) return false;
  if (flags.minScore && !(node.score >= flags.minScore)) return false;
  if (flags.memory && !node.memory_findings) return false;
  if (flags.owner && !sameAccount(node.owner, flags.owner)) return false;
  return true;
}

// The nodes that match query by name, image, command line, owner, session,
// PID or listening port and have every flag asked for, with their ancestors,
// so that a match keeps its place in the tree, and the number of nodes that
// match themselves. Without a query and flags every node is kept.
export function filterProcessTree(
  nodes: ProcessTreeNode[],
  query: string,
  flags: ProcessFlags = {},
): { nodes: ProcessTreeNode[]; matches: number } {
  const needle = query.trim().toLowerCase();
  if (!needle && !flags.network && !flags.minScore && !flags.memory && !flags.owner) return { nodes, matches: nodes.length };
  const byId = new Map(nodes.map((node) => [node.id, node]));
  const kept = new Set<number>();
  let matches = 0;
  for (const node of nodes) {
    if (!hasProcessFlags(node, flags) || (needle && !matchesProcess(node, needle))) continue;
    matches += 1;
    for (let current: ProcessTreeNode | undefined = node; current && !kept.has(current.id);) {
      kept.add(current.id);
      current = current.parent_id ? byId.get(current.parent_id) : undefined;
    }
  }
  return { nodes: nodes.filter((node) => kept.has(node.id)), matches };
}

// The nodes of a tree in tree order without those below a collapsed node.
export function expandedProcesses(nodes: ProcessTreeNode[], collapsed: ReadonlySet<number>): ProcessTreeNode[] {
  const shown: ProcessTreeNode[] = [];
  // The depth of the collapsed node whose descendants are being skipped.
  let hiddenBelow: number | null = null;
  for (const node of nodes) {
    if (hiddenBelow !== null) {
      if (node.depth > hiddenBelow) continue;
      hiddenBelow = null;
    }
    shown.push(node);
    if (collapsed.has(node.id)) hiddenBelow = node.depth;
  }
  return shown;
}

// The listening ports of a process as ":80 :443", with the number of further
// ports after the first `shown`; empty for a process that listens on none.
export function listenPortsLabel(ports: number[] | undefined, shown = 3): string {
  if (!ports?.length) return '';
  const listed = ports.slice(0, shown).map((port) => `:${port}`).join(' ');
  return ports.length > shown ? `${listed} +${ports.length - shown}` : listed;
}

// What a system is called in a list of systems: its host, or its file when
// THOR named no host, and its scan ID when another listed scan has the same
// name.
export function systemLabel(scan: SystemScan, scans: SystemScan[]): string {
  const name = (candidate: SystemScan) => candidate.hostname || fileName(candidate.source_file) || 'Unnamed scan';
  const label = name(scan);
  const shared = scans.some((other) => other.key !== scan.key && name(other) === label);
  return shared && scan.scan_id ? `${label} · ${scan.scan_id}` : label;
}

function fileName(path: string | undefined): string {
  const text = path?.trim() ?? '';
  return text.slice(Math.max(text.lastIndexOf('\\'), text.lastIndexOf('/')) + 1);
}

// What a row says on hover: the command line or image, why the process has
// no event, and what its parent link rests on.
export function processRowTitle(node: ProcessTreeNode): string {
  return [
    node.command || node.image,
    unloggedProcessNote(node),
    node.parent_inferred
      ? 'Placed under its parent by THOR\'s process chain: the log has no PID that links them.'
      : undefined,
  ].filter(Boolean).join('\n\n');
}

// What the counts of a PE-Sieve report are called.
const MEMORY_FINDING_LABELS: Record<string, string> = {
  implanted: 'implanted',
  replaced: 'replaced',
  patched: 'patched',
  iat_hooked: 'IAT hooked',
  hdr_mod: 'header modified',
  other: 'other',
  suspicious_sections: 'suspicious sections',
  unreachable_file: 'file unreachable',
  skipped: 'skipped',
  errors: 'errors',
};

function endpoint(ip: string | undefined, port: number | undefined): string {
  if (!ip) return port ? `:${port}` : '';
  const host = ip.includes(':') ? `[${ip}]` : ip;
  return port ? `${host}:${port}` : host;
}

// A socket as one line: its local end, and the peer of a connection.
export function connectionLabel(connection: ProcessConnection): string {
  const local = endpoint(connection.ip, connection.port);
  const remote = endpoint(connection.remote_ip, connection.remote_port);
  return remote ? `${local} → ${remote}` : local;
}

export function memoryFindingLabel(finding: ProcessMemoryFinding): string {
  return `${finding.count} ${MEMORY_FINDING_LABELS[finding.kind] ?? finding.kind}`;
}
