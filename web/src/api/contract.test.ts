import { describe, expect, it } from 'vitest';
import serverKeys from './contractKeys.json';
import typesSource from './types.ts?raw';

// contractKeys.json lists every JSON key the server can send for an interface
// in types.ts; internal/server/api_contract_keys_test.go keeps it equal to the
// Go encoding. A key declared beyond it is one the browser never receives.

// The keys each exported interface declares at its top level, including the
// keys of the interface it extends. Nested object types are skipped.
function declaredKeys(source: string): Map<string, string[]> {
  const declarations = new Map<string, { parent?: string; keys: string[] }>();
  let current: { parent?: string; keys: string[] } | undefined;
  let depth = 0;
  for (const line of source.split('\n')) {
    const start = /^export interface (\w+)(?: extends (\w+))? \{$/.exec(line);
    if (start) {
      current = { parent: start[2], keys: [] };
      declarations.set(start[1], current);
      depth = 1;
      continue;
    }
    if (!current) continue;
    const key = depth === 1 ? /^ {2}(\w+)\??:/.exec(line) : null;
    if (key) current.keys.push(key[1]);
    depth += (line.match(/\{/g)?.length ?? 0) - (line.match(/\}/g)?.length ?? 0);
    if (depth === 0) current = undefined;
  }
  const resolve = (name: string): string[] => {
    const declaration = declarations.get(name);
    if (!declaration) return [];
    return [...(declaration.parent ? resolve(declaration.parent) : []), ...declaration.keys];
  };
  return new Map([...declarations.keys()].map((name) => [name, resolve(name)]));
}

describe('api types', () => {
  const declared = declaredKeys(typesSource);

  it('reads the interfaces of types.ts', () => {
    expect(declared.get('EventDetail')).toEqual(expect.arrayContaining(['event_id', 'raw_record']));
    expect(declared.get('CaseIngestionMeta')).toContain('finalization');
    // finalization.status is nested.
    expect(declared.get('CaseIngestionMeta')).not.toContain('status');
  });

  it.each(Object.entries(serverKeys))('%s declares only keys the server sends', (name, sent) => {
    expect(declared.has(name), `${name} is not an interface in types.ts`).toBe(true);
    expect(declared.get(name)?.filter((key) => !sent.includes(key))).toEqual([]);
  });
});
