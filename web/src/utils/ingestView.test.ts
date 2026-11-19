import { describe, expect, it } from 'vitest';
import type { NetworkIngestResponse, NetworkIngestSnapshot } from '../api/types';
import { isLoopbackEndpoint, receiverAccess, thorSenderInstructions, withoutTransportScheme } from './ingestView';

function response(fields: Omit<NetworkIngestResponse, 'enabled'>): NetworkIngestResponse {
  return { enabled: true, ...fields };
}

describe('thorSenderInstructions', () => {
  it('builds the command for each platform from the sender address', () => {
    expect(thorSenderInstructions(response({
      transport: 'tcp',
      sender_address: 'lens.example:9514',
      display_address: 'tcp://lens.example:9514',
      listen_address: '0.0.0.0:9514',
    }), undefined)).toEqual({
      endpoint: 'lens.example:9514',
      protocol: 'TCP',
      usesPlaceholder: false,
      commands: {
        linux: 'sudo ./thor-linux-64 --remote-log lens.example:9514:JSON:TCP',
        windows: '.\\thor64.exe --remote-log lens.example:9514:JSON:TCP',
        macos: 'sudo ./thor-macosx --remote-log lens.example:9514:JSON:TCP',
      },
    });
  });

  it.each<[string, Omit<NetworkIngestResponse, 'enabled'>, NetworkIngestSnapshot | undefined, string]>([
    // The sender address wins over the bind address.
    ['the sender address', { sender_address: '10.0.0.5:9514', listen_address: '0.0.0.0:9514' }, undefined, '10.0.0.5:9514'],
    ['the display address without its scheme', { display_address: 'tcp://10.0.0.5:9514', listen_address: '0.0.0.0:9514' }, undefined, '10.0.0.5:9514'],
    ['the listen address', { listen_address: '10.0.0.5:9514' }, { listen_address: '10.0.0.6:9514' }, '10.0.0.5:9514'],
    ['the session listen address last', {}, { listen_address: '10.0.0.6:9514' }, '10.0.0.6:9514'],
    ['a trimmed address', { sender_address: '  lens.example:9514 ' }, undefined, 'lens.example:9514'],
  ])('uses %s', (_name, fields, snapshot, endpoint) => {
    expect(thorSenderInstructions(response(fields), snapshot)?.endpoint).toBe(endpoint);
  });

  it('returns null without any address', () => {
    expect(thorSenderInstructions(response({}), undefined)).toBeNull();
    expect(thorSenderInstructions(response({ sender_address: '', listen_address: '' }), {})).toBeNull();
    // A scheme alone leaves no endpoint.
    expect(thorSenderInstructions(response({ display_address: 'tls://' }), undefined)).toBeNull();
  });

  it.each<[string, Omit<NetworkIngestResponse, 'enabled'>, 'TCP' | 'TCPTLS']>([
    ['the tls transport', { transport: 'tls', sender_address: 'lens.example:9443' }, 'TCPTLS'],
    ['an upper-case transport', { transport: 'TLS', sender_address: 'lens.example:9443' }, 'TCPTLS'],
    ['a tls:// display address', { display_address: 'tls://lens.example:9443' }, 'TCPTLS'],
    ['an upper-case display scheme', { display_address: 'TLS://lens.example:9443' }, 'TCPTLS'],
    ['the tcp transport', { transport: 'tcp', display_address: 'tcp://lens.example:9514' }, 'TCP'],
    ['no transport', { sender_address: 'lens.example:9514' }, 'TCP'],
  ])('sends %s as %s', (_name, fields, protocol) => {
    const instructions = thorSenderInstructions(response(fields), undefined);
    expect(instructions?.protocol).toBe(protocol);
    expect(instructions?.commands.linux).toMatch(new RegExp(`:JSON:${protocol}$`));
  });

  it.each<[string, Omit<NetworkIngestResponse, 'enabled'>, string]>([
    ['0.0.0.0', { listen_address: '0.0.0.0:9514' }, '.\\thor64.exe --remote-log <THOR_LENS_HOST>:9514:JSON:TCP'],
    ['[::]', { listen_address: '[::]:9514' }, '.\\thor64.exe --remote-log <THOR_LENS_HOST>:9514:JSON:TCP'],
    ['tcp://0.0.0.0', { display_address: 'tcp://0.0.0.0:9514' }, '.\\thor64.exe --remote-log <THOR_LENS_HOST>:9514:JSON:TCP'],
    ['tls://[::]', { display_address: 'tls://[::]:9443' }, '.\\thor64.exe --remote-log <THOR_LENS_HOST>:9443:JSON:TCPTLS'],
    // Go's shorthand for every interface. A server restarted on a sealed
    // receiver case has no bound socket and reports the configured
    // --ingest-listen value (":9514") as the listen and sender address.
    ['an empty host', {
      transport: 'tcp',
      listen_address: ':9514',
      sender_address: ':9514',
      display_address: 'tcp://:9514',
    }, '.\\thor64.exe --remote-log <THOR_LENS_HOST>:9514:JSON:TCP'],
  ])('replaces the wildcard bind host %s with a placeholder', (_name, fields, command) => {
    const instructions = thorSenderInstructions(response(fields), undefined);
    expect(instructions?.endpoint).toMatch(/^<THOR_LENS_HOST>:\d+$/);
    expect(instructions?.usesPlaceholder).toBe(true);
    expect(instructions?.commands.windows).toBe(command);
  });

  it.each([
    '[2001:db8::10]:9443',
    '[::1]:9514',
    '127.0.0.1:9514',
    'localhost:9514',
    // Only the exact wildcard hosts are placeholders.
    '0.0.0.1:9514',
    '[::2]:9514',
  ])('keeps the concrete address %s', (address) => {
    const instructions = thorSenderInstructions(response({ listen_address: address }), undefined);
    expect(instructions?.endpoint).toBe(address);
    expect(instructions?.usesPlaceholder).toBe(false);
    expect(instructions?.commands.macos).toBe(`sudo ./thor-macosx --remote-log ${address}:JSON:TCP`);
  });
});

describe('withoutTransportScheme', () => {
  it.each([
    ['tcp://lens.example:9514', 'lens.example:9514'],
    ['TLS://[2001:db8::10]:9443', '[2001:db8::10]:9443'],
    [' tls://lens.example:9443 ', 'lens.example:9443'],
    ['lens.example:9514', 'lens.example:9514'],
    // Other schemes are not transport schemes.
    ['udp://lens.example:514', 'udp://lens.example:514'],
  ])('%s -> %s', (value, expected) => {
    expect(withoutTransportScheme(value)).toBe(expected);
  });
});

describe('isLoopbackEndpoint', () => {
  it.each<[string | undefined, boolean]>([
    ['localhost:9514', true],
    ['LOCALHOST:9514', true],
    ['127.0.0.1:9514', true],
    ['127.10.20.30:9514', true],
    ['[::1]:9514', true],
    ['tcp://127.0.0.1:9514', true],
    ['tls://localhost:9443', true],
    [' localhost:9514', true],
    ['localhost.example:9514', false],
    ['127.0.0:9514', false],
    ['10.0.0.5:9514', false],
    ['[2001:db8::1]:9514', false],
    ['0.0.0.0:9514', false],
    ['[::]:9514', false],
    ['', false],
    [undefined, false],
  ])('%s -> %s', (value, expected) => {
    expect(isLoopbackEndpoint(value)).toBe(expected);
  });
});

describe('receiverAccess', () => {
  it('sums up where and how a sender connects', () => {
    expect(receiverAccess(response({
      transport: 'tls',
      listen_address: '0.0.0.0:9443',
      sender_address: 'lens.example:9443',
      allowed_sender_cidrs: ['10.0.0.0/8', '192.168.0.0/16', '172.16.0.0/12'],
    }))).toMatchObject({
      address: 'tls://lens.example:9443',
      port: '9443',
      listenAddress: '0.0.0.0:9443',
      transmission: 'TCP with TLS encryption',
      sourceAccess: '10.0.0.0/8 +2',
      sourceAccessFull: '10.0.0.0/8, 192.168.0.0/16, 172.16.0.0/12',
      unrestricted: false,
    });
  });

  it('names the port of a receiver whose host it cannot name', () => {
    expect(receiverAccess(response({ listen_address: '0.0.0.0:9443', allowed_sender_cidrs: ['0.0.0.0/0'] })))
      .toMatchObject({
        address: 'tcp://<THOR_LENS_HOST>:9443',
        port: '9443',
        transmission: 'TCP without TLS encryption',
        sourceAccess: 'Any reachable source',
        unrestricted: true,
      });
  });

  it('has no address for a receiver that reports none', () => {
    expect(receiverAccess(response({}))).toMatchObject({
      instructions: null,
      address: undefined,
      port: undefined,
      sourceAccess: 'Not reported',
    });
    expect(receiverAccess(response({ listen_address: '127.0.0.1:9514' })).sourceAccess).toBe('Local machine only');
  });
});
