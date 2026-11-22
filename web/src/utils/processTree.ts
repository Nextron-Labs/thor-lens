import type { ProcessTreeNode } from '../api/types';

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

function matchesProcess(node: ProcessTreeNode, needle: string): boolean {
  return [node.name, node.image, node.command, node.owner, node.pid?.toString()]
    .some((value) => value?.toLowerCase().includes(needle));
}

// The nodes that match query by name, image, command line, owner or PID,
// with their ancestors, so that a match keeps its place in the tree, and the
// number of nodes that match themselves. An empty query keeps every node.
export function filterProcessTree(
  nodes: ProcessTreeNode[],
  query: string,
): { nodes: ProcessTreeNode[]; matches: number } {
  const needle = query.trim().toLowerCase();
  if (!needle) return { nodes, matches: nodes.length };
  const byId = new Map(nodes.map((node) => [node.id, node]));
  const kept = new Set<number>();
  let matches = 0;
  for (const node of nodes) {
    if (!matchesProcess(node, needle)) continue;
    matches += 1;
    for (let current: ProcessTreeNode | undefined = node; current && !kept.has(current.id);) {
      kept.add(current.id);
      current = current.parent_id ? byId.get(current.parent_id) : undefined;
    }
  }
  return { nodes: nodes.filter((node) => kept.has(node.id)), matches };
}
