import { describe, expect, it } from 'vitest';
import type { ProcessTreeNode } from '../api/types';
import { filterProcessTree, processLabel, processLineage, unloggedProcessNote } from './processTree';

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
