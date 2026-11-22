import { describe, expect, it } from 'vitest';
import type { SystemTreeNode } from '../api/types';
import {
  accountName,
  fileTreePathOf,
  sameAccount,
  systemTreeAncestors,
  systemTreeRows,
  systemTreeTabOf,
  type SystemTreeLevelState,
} from './systemTree';

function node(path: string, overrides: Partial<SystemTreeNode> = {}): SystemTreeNode {
  return {
    name: path.slice(path.lastIndexOf('/') + 1),
    path,
    display_path: path,
    descendants: 0,
    objects: 1,
    score: 0,
    max_score: 0,
    ...overrides,
  };
}

const ready = (nodes: SystemTreeNode[], total = nodes.length): SystemTreeLevelState => ({ status: 'ready', nodes, total });

describe('systemTreeRows', () => {
  const levels = new Map<string, SystemTreeLevelState>([
    ['', ready([node('c:', { descendants: 5, objects: 0 })])],
    ['c:', ready([node('c:/windows', { descendants: 3 }), node('c:/xampp', { descendants: 2 })], 9)],
    ['c:/xampp', { status: 'error', message: 'no answer' }],
  ]);

  it('lists the roots while nothing is expanded', () => {
    expect(systemTreeRows(levels, new Set())).toEqual([
      { kind: 'node', node: node('c:', { descendants: 5, objects: 0 }), depth: 0, expanded: false },
    ]);
  });

  it('puts each expanded level below its entry, with what stands for the missing entries', () => {
    const rows = systemTreeRows(levels, new Set(['c:', 'c:/windows', 'c:/xampp']));
    expect(rows.map((row) => (row.kind === 'node' ? `${row.depth} ${row.node.path}` : `${row.depth} ${row.kind} ${row.parent}`))).toEqual([
      '0 c:',
      '1 c:/windows',
      '2 loading c:/windows',
      '1 c:/xampp',
      '2 error c:/xampp',
      '1 more c:',
    ]);
    expect(rows[rows.length - 1]).toMatchObject({ shown: 2, total: 9 });
  });

  it('shows the roots as loading before they arrive', () => {
    expect(systemTreeRows(new Map(), new Set())).toEqual([{ kind: 'loading', parent: '', depth: 0 }]);
  });
});

describe('systemTreeAncestors', () => {
  it('names the folders above a Windows and a Unix path', () => {
    expect(systemTreeAncestors('files', 'c:/xampp/htdocs/test.exe')).toEqual(['c:', 'c:/xampp', 'c:/xampp/htdocs']);
    expect(systemTreeAncestors('files', 'c:')).toEqual([]);
    expect(systemTreeAncestors('files', '/etc/ssh/sshd_config')).toEqual(['/', '/etc', '/etc/ssh']);
    expect(systemTreeAncestors('files', '/etc')).toEqual(['/']);
    expect(systemTreeAncestors('files', '/')).toEqual([]);
  });

  it('names the keys above a registry key, whose names may hold a slash', () => {
    expect(systemTreeAncestors('registry', 'software\\classes\\mime\\application/json')).toEqual([
      'software',
      'software\\classes',
      'software\\classes\\mime',
    ]);
    expect(systemTreeAncestors('registry', 'system')).toEqual([]);
  });
});

describe('systemTreeTabOf', () => {
  it('finds the tree that can hold an event', () => {
    expect(systemTreeTabOf({ object_type: 'process', entity: 'cmd.exe /c x' })).toBe('processes');
    expect(systemTreeTabOf({ object_type: 'file', entity: 'C:\\xampp\\test.exe' })).toBe('files');
    expect(systemTreeTabOf({ object_type: 'MFT entry', entity: '/etc/passwd' })).toBe('files');
    expect(systemTreeTabOf({ object_type: 'Windows service', entity: 'C:\\Windows\\svc.exe' })).toBe('files');
    expect(systemTreeTabOf({ object_type: 'registry value', entity: 'SOFTWARE\\Run\\x = y' })).toBe('registry');
  });

  it('finds none for an event without a path or of another type', () => {
    expect(systemTreeTabOf({ object_type: 'file', entity: 'test.exe' })).toBeNull();
    expect(systemTreeTabOf({ object_type: 'autorun entry', entity: 'C:\\a.exe' })).toBeNull();
    expect(systemTreeTabOf({ object_type: 'mutex' })).toBeNull();
  });
});

describe('accountName', () => {
  it('compares accounts without their domain and whatever their case', () => {
    expect(accountName('WIN-2025\\wpadmin')).toBe('wpadmin');
    expect(accountName(' Root ')).toBe('root');
    expect(sameAccount('HOST\\Bob', 'bob')).toBe(true);
    expect(sameAccount('NT AUTHORITY\\SYSTEM', 'LocalSystem')).toBe(false);
    expect(sameAccount('', undefined)).toBe(false);
  });
});

describe('fileTreePathOf', () => {
  it('names the entry of a path as the file tree does', () => {
    expect(fileTreePathOf('C:\\Windows\\System32\\cmd.exe')).toBe('c:/windows/system32/cmd.exe');
    expect(fileTreePathOf('C:\\Share\\')).toBe('c:/share');
    expect(fileTreePathOf('C:\\')).toBe('c:');
    expect(fileTreePathOf('/usr/sbin/sshd')).toBe('/usr/sbin/sshd');
    expect(fileTreePathOf('/')).toBe('/');
  });

  it('names none for what is no absolute path', () => {
    expect(fileTreePathOf('%SystemRoot%\\system32\\svchost.exe')).toBeNull();
    expect(fileTreePathOf('"C:\\Program Files\\a.exe" --x')).toBeNull();
    expect(fileTreePathOf('/usr/sbin/sshd -D')).toBeNull();
    expect(fileTreePathOf('svchost.exe')).toBeNull();
    expect(fileTreePathOf(null)).toBeNull();
  });
});
