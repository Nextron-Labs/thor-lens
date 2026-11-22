import type { SystemTreeKind, SystemTreeNode, SystemTreeTab } from '../api/types';

// The entries below one path of a file or registry tree, as far as they
// were asked for.
export type SystemTreeLevelState =
  | { status: 'loading' }
  | { status: 'ready'; nodes: SystemTreeNode[]; total: number }
  | { status: 'error'; message: string };

// A row of a tree as it is shown: an entry, or what stands for the entries
// of a level that are loading, failed to load or were left out.
export type SystemTreeRow =
  | { kind: 'node'; node: SystemTreeNode; depth: number; expanded: boolean }
  | { kind: 'loading'; parent: string; depth: number }
  | { kind: 'error'; parent: string; depth: number; message: string }
  | { kind: 'more'; parent: string; depth: number; shown: number; total: number };

// The path of the roots of a tree.
export const SYSTEM_TREE_ROOT = '';

// The rows of a tree in tree order: the roots, and below each expanded entry
// its level.
export function systemTreeRows(
  levels: ReadonlyMap<string, SystemTreeLevelState>,
  expanded: ReadonlySet<string>,
): SystemTreeRow[] {
  const rows: SystemTreeRow[] = [];
  const add = (parent: string, depth: number) => {
    const level = levels.get(parent);
    if (!level || level.status === 'loading') {
      rows.push({ kind: 'loading', parent, depth });
      return;
    }
    if (level.status === 'error') {
      rows.push({ kind: 'error', parent, depth, message: level.message });
      return;
    }
    for (const node of level.nodes) {
      const open = node.descendants > 0 && expanded.has(node.path);
      rows.push({ kind: 'node', node, depth, expanded: open });
      if (open) add(node.path, depth + 1);
    }
    if (level.total > level.nodes.length) {
      rows.push({ kind: 'more', parent, depth, shown: level.nodes.length, total: level.total });
    }
  };
  add(SYSTEM_TREE_ROOT, 0);
  return rows;
}

// The entries above a path, the root first: what a tree expands to show the
// path. A path is a SystemTreeNode.path: a file path with forward slashes, a
// registry key with backslashes.
export function systemTreeAncestors(kind: SystemTreeKind, path: string): string[] {
  if (kind === 'registry') {
    const parts = path.split('\\');
    return parts.slice(0, -1).map((_, index) => parts.slice(0, index + 1).join('\\'));
  }
  if (path === '/' || path === '') return [];
  const parts = path.split('/');
  const ancestors: string[] = [];
  for (let index = 0; index < parts.length - 1; index += 1) {
    // The root of a Unix file system is the entry before the first slash.
    ancestors.push(index === 0 && parts[0] === '' ? '/' : parts.slice(0, index + 1).join('/'));
  }
  return ancestors;
}

// The object types whose entity is a file path, and those that carry a
// registry key (internal/storage/system_tree.go).
const FILE_TYPES = new Set([
  'file', 'mft entry', 'amcache entry', 'shim cache entry', 'process start', 'windows service', 'scheduled task',
  'jump list entry', 'web download', 'antivirus exclusion',
]);
const REGISTRY_TYPES = new Set(['registry key', 'registry value']);

// The tree of the System view that can hold an event, judged by its type and
// entity; null for an event that has no place in one. The server decides the
// place itself.
export function systemTreeTabOf(event: { object_type: string; entity?: string }): SystemTreeTab | null {
  const type = event.object_type.trim().toLowerCase();
  if (type === 'process') return 'processes';
  if (REGISTRY_TYPES.has(type)) return 'registry';
  const entity = event.entity ?? '';
  if (FILE_TYPES.has(type) && (entity.startsWith('/') || /^[A-Za-z]:(\\|$)/.test(entity))) return 'files';
  return null;
}
