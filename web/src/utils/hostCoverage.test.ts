import { describe, expect, it } from 'vitest';
import type { IngestScanSummary } from '../api/types';
import { deriveHostCoverage } from './hostCoverage';

const complete = (hostname?: string): IngestScanSummary => ({ hostname, finish_observed: true });
const incomplete = (hostname?: string): IngestScanSummary => ({ hostname, finish_observed: false });

describe('deriveHostCoverage', () => {
  it('is unknown without scans, even when the case names hosts', () => {
    const coverage = deriveHostCoverage([], ['ws01']);
    expect(coverage.state).toBe('unknown');
    expect(coverage.observedHostCount).toBe(0);
    expect(coverage.hosts).toEqual([]);
  });

  it('is complete when every observed host has a completed scan', () => {
    const coverage = deriveHostCoverage([complete('ws01'), complete('ws02')]);
    expect(coverage.state).toBe('complete');
    expect(coverage.coveredHostnames).toEqual(['ws01', 'ws02']);
    expect(coverage.uncoveredHostCount).toBe(0);
  });

  it('is partial when a host has only incomplete attempts, and sorts the host lists', () => {
    const coverage = deriveHostCoverage([incomplete('ws02'), complete('ws01'), incomplete('srv')]);
    expect(coverage.state).toBe('partial');
    expect(coverage.coveredHostnames).toEqual(['ws01']);
    expect(coverage.uncoveredHostnames).toEqual(['srv', 'ws02']);
    expect(coverage.hosts.map((host) => host.hostname)).toEqual(['srv', 'ws01', 'ws02']);
  });

  it('matches hostnames case-insensitively and keeps the first spelling', () => {
    const coverage = deriveHostCoverage([incomplete(' WS01 '), complete('ws01')]);
    expect(coverage.state).toBe('complete');
    expect(coverage.observedHostCount).toBe(1);
    expect(coverage.hosts).toEqual([
      { hostname: 'WS01', scans: 2, completeScans: 1, incompleteScans: 1, covered: true },
    ]);
    expect(coverage.completeAttemptCount).toBe(1);
    expect(coverage.retainedIncompleteAttemptCount).toBe(1);
  });

  it('is unknown when an attempt has no hostname, even if every named host is covered', () => {
    const coverage = deriveHostCoverage([complete('ws01'), complete(undefined), incomplete('  ')]);
    expect(coverage.state).toBe('unknown');
    expect(coverage.observedHostCount).toBe(1);
    expect(coverage.completeAttemptCount).toBe(2);
    expect(coverage.retainedIncompleteAttemptCount).toBe(1);
  });

  it('prefers population_eligible over the completion marker', () => {
    const ineligible = { ...complete('ws01'), population_eligible: false };
    const eligible = { ...incomplete('ws02'), population_eligible: true };
    const coverage = deriveHostCoverage([ineligible, eligible]);
    expect(coverage.state).toBe('partial');
    expect(coverage.coveredHostnames).toEqual(['ws02']);
    expect(coverage.uncoveredHostnames).toEqual(['ws01']);
  });

  it('adds case hostnames that no scan covers once scans were observed', () => {
    const coverage = deriveHostCoverage([complete('ws01')], ['WS01', ' srv ', '']);
    expect(coverage.state).toBe('partial');
    expect(coverage.uncoveredHostnames).toEqual(['srv']);
    expect(coverage.hosts).toContainEqual(
      { hostname: 'srv', scans: 0, completeScans: 0, incompleteScans: 0, covered: false },
    );
  });

  it('is unknown while the scan inventory is incomplete', () => {
    const scans = [complete('ws01')];
    expect(deriveHostCoverage(scans, [], { unidentifiedRecords: 1 }).state).toBe('unknown');
    expect(deriveHostCoverage(scans, [], { identifiedScans: 2 }).state).toBe('unknown');
    expect(deriveHostCoverage(scans, [], { identifiedScans: 1, unidentifiedRecords: 0 }).state)
      .toBe('complete');
  });

  it('counts attempts that reported an error', () => {
    const coverage = deriveHostCoverage([
      { ...complete('ws01'), last_error_message: 'disk full' },
      { ...incomplete('ws01'), last_error_message: '  ' },
      { ...incomplete('ws02'), last_error_message: 'connection reset' },
    ]);
    expect(coverage.failedAttemptCount).toBe(2);
  });

  it('leaves out a host that shows nothing but a Thunderstorm service', () => {
    const service: IngestScanSummary = { hostname: 'storm', kind: 'thunderstorm_service', population_eligible: false };
    const collection: IngestScanSummary = { hostname: 'web-01', kind: 'thunderstorm_collection', population_eligible: false };
    const coverage = deriveHostCoverage([service, collection, complete('ws01')], ['STORM', 'web-01']);
    expect(coverage.hosts.map((host) => host.hostname)).toEqual(['web-01', 'ws01']);
    expect(coverage.uncoveredHostnames).toEqual(['web-01']);
    expect(coverage.state).toBe('partial');
  });

  it('keeps a host that a THOR scan covered and that also runs a Thunderstorm service', () => {
    const service: IngestScanSummary = { hostname: 'storm', kind: 'thunderstorm_service', population_eligible: false };
    const coverage = deriveHostCoverage([service, complete('storm')]);
    expect(coverage.coveredHostnames).toEqual(['storm']);
    expect(coverage.state).toBe('complete');
  });
});
