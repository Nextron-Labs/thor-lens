import { describe, expect, it } from 'vitest';
import { hostnameTailStarts } from './hostnameLabel';

// Each host name split where the table truncates it: the words it shares with
// another host of the case, which give way first, and the tail that tells it
// apart.
function splits(hostnames: string[]): string[] {
  const starts = hostnameTailStarts(hostnames);
  return hostnames.map((hostname) => {
    const start = starts.get(hostname) ?? 0;
    return start > 0 ? `${hostname.slice(0, start)}|${hostname.slice(start)}` : hostname;
  });
}

describe('hostnameTailStarts', () => {
  it('keeps the words after a shared prefix', () => {
    // live-thor-network-2026-08-24-2: two servers share "winsrv-".
    expect(splits(['colossus', 'rune', 'winsrv-19-col-1', 'winsrv-25-col-1', 'winwks-11-col-1'])).toEqual([
      'colossus',
      'rune',
      'winsrv-|19-col-1',
      'winsrv-|25-col-1',
      // "win" is part of its first word, which already differs.
      'winwks-11-col-1',
    ]);
  });

  it('starts the tail at the word in which the names differ', () => {
    expect(splits(['EC2AMAZ-DDK4Q1B', 'EC2AMAZ-DDX9P2C'])).toEqual(['EC2AMAZ-|DDK4Q1B', 'EC2AMAZ-|DDX9P2C']);
    expect(splits(['web01.corp.example.com', 'web02.corp.example.com'])).toEqual([
      'web01.corp.example.com',
      'web02.corp.example.com',
    ]);
    expect(splits(['db_eu_1', 'db_eu_2', 'db_us_1'])).toEqual(['db_eu_|1', 'db_eu_|2', 'db_|us_1']);
  });

  it('compares the names without case and splits a name that another one extends', () => {
    expect(splits(['SRV-APP-1', 'srv-app-10', 'srv-db'])).toEqual(['SRV-APP-|1', 'srv-app-|10', 'srv-|db']);
  });

  it('leaves a single host, duplicates and unrelated names whole', () => {
    expect(splits(['EC2AMAZ-DDK4Q1B'])).toEqual(['EC2AMAZ-DDK4Q1B']);
    expect(splits(['host-a', 'HOST-A', 'host-a'])).toEqual(['host-a', 'HOST-A', 'host-a']);
    expect(splits(['alpha', 'beta'])).toEqual(['alpha', 'beta']);
    expect(splits([])).toEqual([]);
  });

  it('never leaves an empty tail', () => {
    expect(splits(['edge-', 'edge-1'])).toEqual(['edge-', 'edge-|1']);
  });
});
