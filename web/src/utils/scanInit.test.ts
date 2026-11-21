import { describe, expect, it } from 'vitest';
import {
  commandLine,
  extraFacts,
  fieldLabel,
  formatNanoseconds,
  hasScanInit,
  isNotableMessage,
  messageFields,
  mountPoints,
  networkInterfaces,
  scanFacts,
  scanOutputs,
  systemFacts,
} from './scanInit';

// The objects of a THOR 11.0 scan on macOS, shortened.
const system = {
  type: 'system information',
  hostname: 'ion.local',
  domain: '',
  platform: {
    type: 'MacOS platform information', name: 'macOS', version: '27.2', kernel_name: 'Darwin',
    kernel_version: '27.2.0', proc: 'arm', arch: 'arm64', installed_on: '2026-04-27T14:53:30Z',
  },
  uptime: 661853000000000,
  cpu_count: 15,
  memory: 25769803776,
  timezone: 'CET',
  language: '?',
  system_type: 'Workstation',
  secure_boot: true,
  interfaces: [
    { name: 'en0', ip_address: '192.168.178.32', ipv6_address: 'fd26:8dea::f495', mac_address: '4a:3e:b6:c2:4d:3a' },
    { name: 'awdl0', ip_address: '', ipv6_address: 'fe80::d06e:bcff:fe56:75b1', mac_address: 'd2:6e:bc:56:75:b1' },
    { name: 'utun0', ip_address: '', ipv6_address: 'FE80::d6a8' },
    'not an interface',
  ],
  mount_points: [
    { fs_type: 'apfs', source: '/dev/disk3s1s1', target: '/', class: 'local' },
    { fs_type: 'devfs', source: 'devfs', target: '/dev', class: 'pseudo' },
    { fs_type: 'smbfs', source: '//nas/share', target: '/Volumes/share', class: 'network', total_size: 2 * 1024 ** 4 },
    { fs_type: 'apfs' },
  ],
};

const scan = {
  type: 'THOR invocation information',
  versions: { thor: '11.0.0-rc.3', build: 'b962c3a4e20b', signatures: '1.261109.152817', sigma_rules: 'r2026-07-01', yara: '4.5' },
  arguments: ['--path', '/Users/neo/mounted image/', '--portal-api-key', '(not shown)', '--token=(not shown)'],
  scan_id: 'S-mfny1XtFN4Y',
  thor_dir: '/opt/thor',
  user: 'root',
  elevated: true,
  outputs: [{ kind: 'JSON', output: 'ion.local_thor.jsonl' }, { kind: 'Syslog', output: 'tcp://127.0.0.1:19440 (format: JSON)' }, {}],
  active_modules: ['Autoruns', 'Filescan'],
  active_features: ['Amcache'],
  threads: 11,
  timeout: 604800000000000,
  cpu_limit: 70,
  free_memory_limit: 52428800,
  file_size_limit: 67108864,
  license: { owner: 'Lab', license_type: 'lab', starts: '2026/08/07', expires: '2027/02/09', scanner: 'Thor' },
  fp_filters: null,
  lab_mode: false,
};

describe('systemFacts', () => {
  it('names the system as THOR described it, and every field it does not know', () => {
    expect(systemFacts(system)).toEqual([
      ['Hostname', 'ion.local'],
      ['System type', 'Workstation'],
      ['Operating system', 'macOS 27.2'],
      ['Architecture', 'arm64'],
      ['Kernel', 'Darwin 27.2.0'],
      ['Processor', 'arm · 15 logical CPUs'],
      ['Memory', '24 GiB'],
      ['Uptime at start', '7d 15h'],
      ['Time zone', 'CET'],
      // What THOR sends beside the fields this view knows.
      ['Installed on', '2026-04-27T14:53:30Z'],
      ['Secure boot', 'Yes'],
    ]);
    expect(systemFacts(undefined)).toEqual([]);
  });

  it('lists the interfaces that have a routable address', () => {
    expect(networkInterfaces(system)).toEqual({
      addressed: [{ name: 'en0', addresses: ['192.168.178.32', 'fd26:8dea::f495'], mac: '4a:3e:b6:c2:4d:3a' }],
      // A link-local address is one every interface has by itself.
      without: 2,
    });
    expect(networkInterfaces({})).toEqual({ addressed: [], without: 0 });
  });

  it('lists the volumes, with a size where THOR sends one', () => {
    expect(mountPoints(system)).toEqual({
      volumes: [
        { target: '/', detail: 'apfs · /dev/disk3s1s1' },
        { target: '/Volumes/share', detail: 'smbfs · //nas/share · network · total size 2.0 TiB' },
      ],
      others: 1,
    });
  });
});

describe('scanFacts', () => {
  it('names how THOR was started, with the elevation spelled out', () => {
    expect(scanFacts(scan)).toEqual([
      ['THOR version', '11.0.0-rc.3'],
      ['Build', 'b962c3a4e20b'],
      ['Signatures', '1.261109.152817'],
      ['Sigma rules', 'r2026-07-01'],
      ['Run as', 'root'],
      ['Elevated', 'Yes'],
      ['THOR directory', '/opt/thor'],
      ['Threads', '11'],
      ['CPU limit', '70%'],
      ['Free memory limit', '50 MiB'],
      ['File size limit', '64 MiB'],
      ['Timeout', '7d 0h'],
      ['License', 'lab · Lab · Thor'],
      ['License valid', '2026/08/07 to 2027/02/09'],
      ['Yara', '4.5'],
      ['Lab mode', 'No'],
    ]);
    expect(scanFacts({ elevated: false })).toEqual([['Elevated', 'No']]);
    // A scan that does not say whether it is elevated is not called either.
    expect(scanFacts({ user: 'jdoe' })).toEqual([['Run as', 'jdoe']]);
  });

  it('writes the command line as a shell reads it', () => {
    expect(commandLine(scan)).toBe("--path '/Users/neo/mounted image/' --portal-api-key (not shown) --token=(not shown)");
    expect(commandLine({ arguments: ["it's"] })).toBe("'it'\\''s'");
    expect(commandLine({})).toBeUndefined();
  });

  it('lists what the scan writes', () => {
    expect(scanOutputs(scan)).toEqual(['JSON: ion.local_thor.jsonl', 'Syslog: tcp://127.0.0.1:19440 (format: JSON)']);
  });
});

describe('fields this view does not know', () => {
  it('are shown under their own names', () => {
    expect(extraFacts({
      known: 1, plain_text: ' x ', count: 3, on: false, list: ['a', 2], empty_list: [], nothing: null, blank: ' ',
      nested: { a: 1 }, objects: [{ a: 1 }], empty: {},
    }, ['known'])).toEqual([
      ['Plain text', 'x'],
      ['Count', '3'],
      ['On', 'No'],
      ['List', 'a, 2'],
      ['Nested', '{"a":1}'],
      ['Objects', '[{"a":1}]'],
    ]);
    expect(extraFacts({ long: { text: 'x'.repeat(400) } }, [])[0][1]).toHaveLength(241);
    expect(fieldLabel('free_memory-limit')).toBe('Free memory limit');
  });

  it('formats a duration in nanoseconds', () => {
    expect([0, 45e9, 720e9, 15_120e9, 661_853e9, -1, undefined].map(formatNanoseconds))
      .toEqual(['0s', '45s', '12m', '4h 12m', '7d 15h', undefined, undefined]);
  });
});

describe('startup messages', () => {
  it('tells the ones that need attention from the others', () => {
    expect(['Warning', 'error', 'Alert', 'Info', 'Notice', undefined].map((level) => isNotableMessage({ level, message: 'm' })))
      .toEqual([true, true, true, false, false, false]);
  });

  it('shows the fields of a message beside it', () => {
    expect(messageFields({ message: 'Loaded IOCs', fields: { file: '/opt/c2.txt', type: 'domain' } })).toBe('file /opt/c2.txt · type domain');
    expect(messageFields({ message: 'm' })).toBe('');
  });

  it('knows an answer with nothing to show', () => {
    expect(hasScanInit({ file_name: 'f', messages: [] })).toBe(false);
    expect(hasScanInit({ file_name: 'f', messages: [{ message: 'm' }] })).toBe(true);
    expect(hasScanInit({ file_name: 'f', messages: [], system: {} })).toBe(true);
  });
});
