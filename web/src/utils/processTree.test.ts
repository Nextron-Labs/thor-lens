import { describe, expect, it } from 'vitest';
import type { ProcessScan, ProcessTreeNode } from '../api/types';
import {
  expandedProcesses,
  filterProcessTree,
  listenPortsLabel,
  processLabel,
  processLineage,
  processScanLabel,
  unloggedProcessNote,
} from './processTree';

function node(id: number, overrides: Partial<ProcessTreeNode> = {}): ProcessTreeNode {
  return { id, depth: 0, relation: 'other', source: 'object', score: 0, child_count: 0, ...overrides };
}

// wininit.exe, and explorer.exe > httpd.exe (not logged) > cmd.exe > test.exe
// beside conhost.exe, with cmd.exe as the pivot's parent.
const NODES: ProcessTreeNode[] = [
  node(1, { pid: 600, name: 'wininit.exe', owner: 'NT AUTHORITY\\SYSTEM' }),
  node(2, { pid: 10, name: 'explorer.exe', relation: 'ancestor', child_count: 1 }),
  node(3, { parent_id: 2, depth: 1, pid: 7284, name: 'httpd.exe', relation: 'ancestor', source: 'parent_info', child_count: 1 }),
  node(4, { parent_id: 3, depth: 2, pid: 30, name: 'cmd.exe', relation: 'ancestor', child_count: 2 }),
  node(5, { parent_id: 4, depth: 3, pid: 40, name: 'conhost.exe', relation: 'sibling' }),
  node(6, { parent_id: 4, depth: 3, pid: 50, name: 'test.exe', relation: 'pivot', command: 'test.exe --beacon', child_count: 1 }),
  node(7, { parent_id: 6, depth: 4, pid: 60, name: 'whoami.exe', relation: 'child' }),
];

describe('processLineage', () => {
  it('splits the tree into what started the pivot, what it started and what ran beside it', () => {
    const lineage = processLineage(NODES, 6);
    expect(lineage?.ancestors.map((entry) => entry.pid)).toEqual([10, 7284, 30]);
    expect(lineage?.pivot.pid).toBe(50);
    expect(lineage?.children.map((entry) => entry.pid)).toEqual([60]);
    expect(lineage?.siblings.map((entry) => entry.pid)).toEqual([40]);
  });

  it('has no lineage for a pivot that is not in the tree', () => {
    expect(processLineage(NODES, 99)).toBeNull();
  });
});

describe('processLabel', () => {
  it('names a process by its name, the file of its image, or its PID', () => {
    expect(processLabel(node(1, { name: 'cmd.exe', image: 'C:\\Windows\\System32\\cmd.exe' }))).toBe('cmd.exe');
    expect(processLabel(node(1, { image: 'C:\\Windows\\System32\\cmd.exe' }))).toBe('cmd.exe');
    expect(processLabel(node(1, { image: '/usr/sbin/sshd' }))).toBe('sshd');
    expect(processLabel(node(1, { pid: 4 }))).toBe('PID 4');
    expect(processLabel(node(1, { pid: 0, name: '  ' }))).toBe('PID 0');
    expect(processLabel(node(1))).toBe('Unknown process');
  });
});

describe('unloggedProcessNote', () => {
  it('explains only the nodes that have no event', () => {
    expect(unloggedProcessNote(node(1))).toBeUndefined();
    expect(unloggedProcessNote(node(1, { source: 'parent_info' }))).toContain('did not log');
    expect(unloggedProcessNote(node(1, { source: 'tree' }))).toContain('no PID');
  });
});

describe('filterProcessTree', () => {
  it('keeps every node for an empty query', () => {
    expect(filterProcessTree(NODES, '  ')).toEqual({ nodes: NODES, matches: NODES.length });
  });

  it('keeps a match with its ancestors, in tree order', () => {
    const filtered = filterProcessTree(NODES, 'CONHOST');
    expect(filtered.matches).toBe(1);
    expect(filtered.nodes.map((entry) => entry.pid)).toEqual([10, 7284, 30, 40]);
  });

  it('matches the command line, the owner and the PID', () => {
    expect(filterProcessTree(NODES, '--beacon').nodes.map((entry) => entry.pid)).toEqual([10, 7284, 30, 50]);
    expect(filterProcessTree(NODES, 'nt authority').nodes.map((entry) => entry.pid)).toEqual([600]);
    expect(filterProcessTree(NODES, '7284')).toMatchObject({ matches: 1 });
    expect(filterProcessTree(NODES, 'no such process')).toEqual({ nodes: [], matches: 0 });
  });
});

describe('filterProcessTree with flags', () => {
  const FLAGGED: ProcessTreeNode[] = [
    node(1, { pid: 10, name: 'services.exe', child_count: 2 }),
    node(2, { parent_id: 1, depth: 1, pid: 20, name: 'httpd.exe', listen_ports: [80, 443], session: 'Console' }),
    node(3, { parent_id: 1, depth: 1, pid: 30, name: 'svchost.exe', remote_connections: 2, memory_findings: 1, score: 70 }),
    node(4, { pid: 40, name: 'notepad.exe' }),
  ];

  it('keeps the processes that have every flag asked for, with their ancestors', () => {
    expect(filterProcessTree(FLAGGED, '', { network: true }).nodes.map((entry) => entry.pid)).toEqual([10, 20, 30]);
    expect(filterProcessTree(FLAGGED, '', { network: true }).matches).toBe(2);
    expect(filterProcessTree(FLAGGED, '', { network: true, memory: true }).nodes.map((entry) => entry.pid)).toEqual([10, 30]);
    expect(filterProcessTree(FLAGGED, '', { scored: true }).nodes.map((entry) => entry.pid)).toEqual([10, 30]);
    expect(filterProcessTree(FLAGGED, 'httpd', { scored: true })).toEqual({ nodes: [], matches: 0 });
  });

  it('finds a process by a port it listens on and by its session', () => {
    expect(filterProcessTree(FLAGGED, ':443').nodes.map((entry) => entry.pid)).toEqual([10, 20]);
    expect(filterProcessTree(FLAGGED, '80').nodes.map((entry) => entry.pid)).toEqual([10, 20]);
    // A part of a port number is no port.
    expect(filterProcessTree(FLAGGED, ':44').matches).toBe(0);
    expect(filterProcessTree(FLAGGED, 'console').nodes.map((entry) => entry.pid)).toEqual([10, 20]);
  });
});

describe('expandedProcesses', () => {
  it('leaves out everything below a collapsed process', () => {
    const pids = (collapsed: number[]) => expandedProcesses(NODES, new Set(collapsed)).map((entry) => entry.pid);
    expect(pids([])).toEqual([600, 10, 7284, 30, 40, 50, 60]);
    expect(pids([4])).toEqual([600, 10, 7284, 30]);
    expect(pids([2])).toEqual([600, 10]);
    // A process below a collapsed one stays hidden whatever its own state.
    expect(pids([3, 6])).toEqual([600, 10, 7284]);
    expect(pids([1, 6])).toEqual([600, 10, 7284, 30, 40, 50]);
  });
});

describe('listenPortsLabel', () => {
  it('lists the first ports and counts the others', () => {
    expect(listenPortsLabel(undefined)).toBe('');
    expect(listenPortsLabel([])).toBe('');
    expect(listenPortsLabel([80, 443])).toBe(':80 :443');
    expect(listenPortsLabel([21, 80, 443, 3306, 14147])).toBe(':21 :80 :443 +2');
  });
});

describe('processScanLabel', () => {
  const scan = (key: string, overrides: Partial<ProcessScan>): ProcessScan => (
    { key, process_count: 1, max_score: 0, event_id: key, ...overrides }
  );

  it('names a scan by its host, or by its file when THOR named no host', () => {
    const scans = [
      scan('a', { hostname: 'HOST-A', scan_id: 'S-1' }),
      scan('b', { source_file: '/cases/in/Win-2025_audit.jsonl.gz' }),
      scan('c', {}),
    ];
    expect(scans.map((entry) => processScanLabel(entry, scans))).toEqual(['HOST-A', 'Win-2025_audit.jsonl.gz', 'Unnamed scan']);
  });

  it('adds the scan ID when two scans share a host', () => {
    const scans = [scan('a', { hostname: 'HOST-A', scan_id: 'S-1' }), scan('b', { hostname: 'HOST-A', scan_id: 'S-2' })];
    expect(scans.map((entry) => processScanLabel(entry, scans))).toEqual(['HOST-A · S-1', 'HOST-A · S-2']);
  });
});
