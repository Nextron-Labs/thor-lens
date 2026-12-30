// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { MutedReason, ReferenceTargetMatch, ReferenceTargetResponse } from '../api/types';
import { MutedReasonsContext, reasonKey, type MutedReasonsControl } from '../utils/mutedReasons';
import { theme } from '../theme';
import { scoreBandColor } from '../utils/thorScore';
import { ReasonsDetails, ReferencesDetails, SubjectDetails } from './StructuredEventData';

// What the Subject, Reasons and Refs tabs show for THOR v11 audit-trail
// records. The records keep the shapes THOR writes: the Sigma and heuristic
// findings, the references and the file subject come from the redacted
// samples in references/reference-library/samples (match data as text), the
// YARA and filename IOC findings from the audit trail in testdata/audit
// (match data and context as {data, encoding} records).

const SIGMA_REASON = {
  type: 'reason',
  summary: 'Sigma rule Windows Defender Threat Detected',
  signature: {
    score: 70,
    reference: ['https:/<REDACTED_PATH>/troubleshoot-microsoft-defender-antivirus'],
    origin: 'internal',
    kind: 'Sigma Rule',
    date: '2020-07-28',
    rule_name: 'Windows Defender Threat Detected',
    description: 'Detects actions taken by Windows Defender malware detection engines',
    author: 'Ján Trenčanský',
    id: '57b649ef-ff42-4fb0-8bf6-62da243a1708',
    false_positives: ['Unlikely'],
  },
  matched: [{ data: '1116', field: '<REDACTED_PATH>/EventID' }],
};

const YARA_REASON = {
  type: 'reason',
  summary: 'YARA rule CHAR_UPX_Packed_Jul24 / Detects PE files packed using UPX',
  signature: {
    score: 30,
    reference: ['https://github.com/upx/upx'],
    origin: 'internal',
    kind: 'YARA Rule',
    date: '2025-08-18',
    tags: ['EXE', 'FILE', 'HIGHVOL', 'T1027_002'],
    rule_name: 'CHAR_UPX_Packed_Jul24',
    description: 'Detects PE files packed using UPX',
    author: 'Arnim Rupp',
  },
  matched: [
    {
      data: { data: '6a0039c475fa83ec80e9', encoding: 'hex' },
      context: { data: '8d4424806a0039c475fa83ec80e9764efeff', encoding: 'hex' },
      offset: 66850,
      field: '/content',
    },
  ],
};

const FILENAME_IOC_REASON = {
  type: 'reason',
  summary: 'Filename IOC \\\\msn\\.exe$',
  signature: {
    score: 60,
    reference: ['Internal Research'],
    origin: 'internal',
    kind: 'Filename IOC',
    date: '2026-03-30',
    tags: ['china', 't1569_002'],
    rule_name: 'Abnormal File Location',
    id: '65939dad-54e6-4c6b-87bd-97c0b2c9d714',
  },
  matched: [{ data: { data: '\\msn.exe', encoding: 'plain' }, offset: 80, field: '/key' }],
};

const HEURISTIC_REASON = {
  type: 'reason',
  summary: 'Uncommon size of registry key',
  signature: { score: 50, reference: null, origin: 'internal', kind: 'Internal Heuristic' },
  matched: [{ data: '1096142', offset: 0, field: '<REDACTED_PATH>/size' }],
};

// Every place a reason card puts the fields it does not show itself: the
// reason's, the signature's, a match's and a match data record's. The aliases
// that lose (name, rulename) are not shown.
const EXTRA_FIELDS_REASON = {
  summary: 'Encoded PowerShell command',
  name: 'PS_Encoded',
  type: 'reason',
  score: 40,
  host: 'WS-0042',
  signature: {
    rule_name: 'SUSP_PS_Encoded',
    rulename: 'legacy-name',
    description: 'Detects an encoded PowerShell command line',
    score: 40,
    origin: 'custom',
    kind: 'Sigma Rule',
    ref: 'https://example.org/rules/ps-encoded',
    revision: 3,
    false_positives: ['Admin scripts'],
  },
  matched: [
    {
      data: { value: 'SQBFAFgA', encoding: 'utf16le', length: 8 },
      field: '/command_line',
      offset: 12,
      encoding: 'plain',
      rule_string: '$enc',
    },
    'plain match',
  ],
};

const THOR_REFERENCES = [
  { target_id: 'File:<REDACTED_PATH>\\<REDACTED_HOST>', relation_name: 'origin', relation_type: 'derived from' },
  { target_id: 'File:<REDACTED_PATH>\\<REDACTED_HOST>', relation_name: 'parent', relation_type: 'derived from' },
  { target_id: 'File:<REDACTED_PATH>\\64bitmailagent.exe', relation_name: 'file', relation_type: 'relates to' },
];

// A reference's other fields, a losing target alias (id) and a target that
// is a web address.
const EXTRA_FIELDS_REFERENCES = [
  {
    target: 'Process:4242',
    id: 'losing-alias',
    relation_name: 'parent',
    relation_names: ['ppid', 'creator'],
    relation_type: 'derived from',
    confidence: 0.9,
    note: 'from the process tree',
  },
  { target_id: 'https://example.org/advisory', relation_name: 'advisory' },
];

const FILE_SUBJECT = {
  type: 'file',
  path: '<REDACTED_PATH>\\<REDACTED_HOST>',
  exists: 'yes',
  extension: '.exe',
  magic_header: 'EXE',
  hashes: {
    md5: 'c740c442fcd81928b072ef4d0634fe53',
    sha1: 'c2f30d61715afea55498207ce25add2eaad8af98',
    sha256: '8a40f76fb3cc15f052a02b558541478692b29b93e96f1ccd719681c22065ef7e',
  },
  file_times: {
    modified: '2024-11-14T02:57:15.6139819Z',
    accessed: '2024-11-14T02:57:15.6139819Z',
    created: '2024-11-14T02:57:15.6139819Z',
  },
  size: 253952,
  permissions: {
    type: 'Windows permissions',
    owner: '<REDACTED_USER>',
    acl: [
      { group: '<REDACTED_USER>', access: 'R' },
      { group: '<REDACTED_USER> APPLICATION PACKAGES', access: 'F' },
    ],
  },
  pe_info: {
    company: 'Microsoft Corporation',
    signed: false,
    signatures: null,
    internal_name: 'SecurityHealthSystray',
  },
};

beforeAll(() => {
  // Mantine needs browser APIs that jsdom does not implement.
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }),
  });
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function renderView(view: React.ReactNode): HTMLElement {
  return render(
    <MantineProvider theme={theme} env="test">
      {view}
    </MantineProvider>,
  ).container;
}

// The text of an element as lines in reading order, collapsed details
// included: an element whose children are all elements is split into them,
// any other element is one line. Mantine's style tags are left out.
function lines(element: Element): string[] {
  if (element.tagName === 'STYLE') return [];
  const children = Array.from(element.childNodes);
  const hasText = children.some(
    (child) => child.nodeType === Node.TEXT_NODE && child.textContent?.trim(),
  );
  if (!hasText && children.some((child) => child.nodeType === Node.ELEMENT_NODE)) {
    return children.flatMap((child) => (child.nodeType === Node.ELEMENT_NODE ? lines(child as Element) : []));
  }
  const text = element.textContent?.replace(/\s+/g, ' ').trim();
  return text ? [text] : [];
}

// The label and value pairs of the field grids in an element.
function fields(element: Element): Array<[string, string]> {
  return Array.from(element.querySelectorAll('dt')).map((term) => [
    term.textContent ?? '',
    term.nextElementSibling?.textContent ?? '',
  ]);
}

function cards(selector: string): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>(selector));
}

function details(card: Element, summary: string): HTMLElement {
  const section = Array.from(card.querySelectorAll<HTMLElement>('details')).find(
    (candidate) => candidate.querySelector('summary')?.textContent === summary,
  );
  if (!section) throw new Error(`the card has no "${summary}" section`);
  return section;
}

describe('ReasonsDetails with THOR findings', () => {
  beforeEach(() => {
    renderView(
      <ReasonsDetails
        raw={JSON.stringify([SIGMA_REASON, YARA_REASON, FILENAME_IOC_REASON, HEURISTIC_REASON, EXTRA_FIELDS_REASON])}
      />,
    );
  });

  it('counts the findings', () => {
    expect(lines(document.querySelector('.structured-view-heading')!)).toEqual(['Detection reasons', '5']);
    expect(cards('.reason-card')).toHaveLength(5);
  });

  it('shows a Sigma finding: rule, description, score, the matched value and the rule details', () => {
    const card = cards('.reason-card')[0];
    expect(lines(card)).toEqual([
      'Finding 1',
      'Windows Defender Threat Detected',
      'Detects actions taken by Windows Defender malware detection engines',
      '70',
      'Matched strings',
      '1',
      'String 1',
      '1116',
      'field <REDACTED_PATH>/EventID',
      'Rule details',
      'Origin',
      'internal',
      'Kind',
      'Sigma Rule',
      'Date',
      '2020-07-28',
      'Author',
      'Ján Trenčanský',
      'Id',
      '57b649ef-ff42-4fb0-8bf6-62da243a1708',
      'References',
      'https:/<REDACTED_PATH>/troubleshoot-microsoft-defender-antivirus',
      'False Positives',
      'Unlikely',
    ]);
    expect(fields(details(card, 'Rule details'))).toEqual([
      ['Origin', 'internal'],
      ['Kind', 'Sigma Rule'],
      ['Date', '2020-07-28'],
      ['Author', 'Ján Trenčanský'],
      ['Id', '57b649ef-ff42-4fb0-8bf6-62da243a1708'],
    ]);
  });

  it('shows a YARA finding: the matched data record, its encoding, tags and a linked reference', () => {
    const card = cards('.reason-card')[1];
    expect(lines(card)).toEqual([
      'Finding 2',
      'CHAR_UPX_Packed_Jul24',
      'Detects PE files packed using UPX',
      '30',
      'Matched strings',
      '1',
      'String 1',
      '6a0039c475fa83ec80e9',
      'field /content',
      'offset 66850',
      'encoding hex',
      'String details',
      'Context',
      '8d4424806a0039c475fa83ec80e9764efeff',
      'Context Encoding',
      'hex',
      'Rule details',
      'Origin',
      'internal',
      'Kind',
      'YARA Rule',
      'Date',
      '2025-08-18',
      'Author',
      'Arnim Rupp',
      'Tags',
      'EXE',
      'FILE',
      'HIGHVOL',
      'T1027_002',
      'References',
      'https://github.com/upx/upx',
    ]);
    expect(fields(details(card, 'Rule details'))).toEqual([
      ['Origin', 'internal'],
      ['Kind', 'YARA Rule'],
      ['Date', '2025-08-18'],
      ['Author', 'Arnim Rupp'],
    ]);
    expect(screen.getByRole('link', { name: 'https://github.com/upx/upx' }).getAttribute('href'))
      .toBe('https://github.com/upx/upx');
  });

  it('shows a filename IOC without a description', () => {
    const card = cards('.reason-card')[2];
    expect(lines(card)).toEqual([
      'Finding 3',
      'Abnormal File Location',
      '60',
      'Matched strings',
      '1',
      'String 1',
      '\\msn.exe',
      'field /key',
      'offset 80',
      'encoding plain',
      'Rule details',
      'Origin',
      'internal',
      'Kind',
      'Filename IOC',
      'Date',
      '2026-03-30',
      'Id',
      '65939dad-54e6-4c6b-87bd-97c0b2c9d714',
      'Tags',
      'china',
      't1569_002',
      'References',
      'Internal Research',
    ]);
  });

  it('titles a heuristic without a rule name by its summary', () => {
    expect(lines(cards('.reason-card')[3])).toEqual([
      'Finding 4',
      'Uncommon size of registry key',
      '50',
      'Matched strings',
      '1',
      'String 1',
      '1096142',
      'field <REDACTED_PATH>/size',
      'offset 0',
      'Rule details',
      'Origin',
      'internal',
      'Kind',
      'Internal Heuristic',
    ]);
  });

  it('puts the fields a card does not show itself into its grids', () => {
    const card = cards('.reason-card')[4];
    expect(lines(card)).toEqual([
      'Finding 5',
      'SUSP_PS_Encoded',
      'Detects an encoded PowerShell command line',
      '40',
      'Matched strings',
      '2',
      'String 1',
      'SQBFAFgA',
      'field /command_line',
      'offset 12',
      'encoding utf16le',
      'String details',
      'Length',
      '8',
      'Rule String',
      '$enc',
      'String 2',
      'plain match',
      'Rule details',
      'Origin',
      'custom',
      'Kind',
      'Sigma Rule',
      'Revision',
      '3',
      'References',
      'https://example.org/rules/ps-encoded',
      'False Positives',
      'Admin scripts',
      'Host',
      'WS-0042',
    ]);
    expect(fields(details(card, 'String details'))).toEqual([
      ['Length', '8'],
      ['Rule String', '$enc'],
    ]);
    expect(fields(details(card, 'Rule details'))).toEqual([
      ['Origin', 'custom'],
      ['Kind', 'Sigma Rule'],
      ['Revision', '3'],
      ['Host', 'WS-0042'],
    ]);
  });

  it('marks each finding with its score', () => {
    const scores = cards('.reason-card').map((card) => ({
      label: card.querySelector('.reason-score')?.getAttribute('aria-label'),
      border: card.style.borderLeftColor,
    }));
    expect(scores).toEqual([
      { label: 'Score 70', border: scoreBandColor('warning', 'css') },
      { label: 'Score 30', border: scoreBandColor('info', 'css') },
      { label: 'Score 60', border: scoreBandColor('warning', 'css') },
      { label: 'Score 50', border: scoreBandColor('notice', 'css') },
      { label: 'Score 40', border: scoreBandColor('notice', 'css') },
    ]);
  });
});

describe('ReasonsDetails without THOR findings', () => {
  it.each([
    { raw: undefined, shown: ['No detection reasons', 'This event has no rules, heuristics, or indicators attached to it.'] },
    { raw: '[]', shown: ['No detection reasons', 'This event has no rules, heuristics, or indicators attached to it.'] },
    {
      raw: 'not json',
      shown: ['This data could not be structured', 'The stored value is not valid JSON, so it is shown as plain text.', 'not json'],
    },
    {
      raw: '["only text"]',
      shown: ['This data could not be structured', 'The stored value is not valid JSON, so it is shown as plain text.', '["only text"]'],
    },
  ])('shows $raw as $shown.0', ({ raw, shown }) => {
    expect(lines(renderView(<ReasonsDetails raw={raw} />))).toEqual(shown);
  });

  it('shows a lone reason record as one finding without a score', () => {
    const view = renderView(<ReasonsDetails raw={JSON.stringify({ summary: 'Unscored note' })} />);
    expect(lines(view)).toEqual(['Detection reasons', '1', 'Finding 1', 'Unscored note']);
    expect(cards('.reason-card')[0].style.borderLeftColor).toBe('var(--mantine-color-dark-4)');
  });
});

// A field a card shows must not appear again in its grids, and a field it
// reads must not be left out.
describe('ReasonsDetails shows each field once', () => {
  function reasonCard(reason: object): HTMLElement {
    renderView(<ReasonsDetails raw={JSON.stringify([reason])} />);
    return cards('.reason-card')[0];
  }

  it('titles a finding by its message without repeating it in the rule details', () => {
    const card = reasonCard({ message: 'Suspicious PowerShell download cradle', score: 60 });
    expect(lines(card)).toEqual(['Finding 1', 'Suspicious PowerShell download cradle', '60']);
  });

  it('takes the kind and origin from the reason when the signature leaves them empty', () => {
    const card = reasonCard({
      summary: 'Legacy finding',
      sigclass: 'YARA Rule',
      sigtype: 'custom',
      signature: { rule_name: 'LEGACY_RULE', kind: null, origin: '', author: 'Analyst' },
    });
    expect(fields(details(card, 'Rule details'))).toEqual([
      ['Origin', 'custom'],
      ['Kind', 'YARA Rule'],
      ['Author', 'Analyst'],
    ]);
  });

  it('lists the kind and origin first when they come from the reason', () => {
    const card = reasonCard({
      summary: 'Legacy finding',
      sigclass: 'YARA Rule',
      sigtype: 'custom',
      signature: { rule_name: 'LEGACY_RULE', author: 'Analyst' },
    });
    expect(fields(details(card, 'Rule details'))).toEqual([
      ['Origin', 'custom'],
      ['Kind', 'YARA Rule'],
      ['Author', 'Analyst'],
    ]);
  });

  it('shows the context THOR records with a match, and its encoding', () => {
    const card = reasonCard(YARA_REASON);
    const stringDetails = details(card, 'String details');
    expect(lines(stringDetails)).toEqual([
      'String details',
      'Context',
      '8d4424806a0039c475fa83ec80e9764efeff',
      'Context Encoding',
      'hex',
    ]);
  });

  it('shows the fields of a match data record without a value once', () => {
    const card = reasonCard({
      summary: 'Section match',
      matched: [{ data: { section: '.text', virtual_size: 4096, encoding: 'plain' }, field: '/sections/0' }],
    });
    expect(lines(card)).toEqual([
      'Finding 1',
      'Section match',
      'Matched strings',
      '1',
      'String 1',
      'Section',
      '.text',
      'Virtual Size',
      '4096',
      'Encoding',
      'plain',
      'field /sections/0',
    ]);
  });

  it('shows the fields of a match context record without a value once', () => {
    const card = reasonCard({
      summary: 'Section match',
      matched: [{ data: 'UPX0', context: { section: '.text', virtual_size: 4096 }, field: '/sections/0' }],
    });
    expect(lines(details(card, 'String details'))).toEqual([
      'String details',
      'Context',
      'Section',
      '.text',
      'Virtual Size',
      '4096',
    ]);
  });
});

// The records and lists under keys a card does not read itself: a list of
// values as chips and a record as its fields, under the key; anything else
// in a section, as the Subject tab shows it.
describe('records and lists a card does not read itself', () => {
  it('shows the import diagnostic of an unparsed input record', () => {
    // What the importer stores as the reasons of a record cut off mid-line.
    const view = renderView(
      <ReasonsDetails
        raw={JSON.stringify({
          import_diagnostic: {
            kind: 'malformed_json',
            line: 3,
            message: 'unexpected end of JSON input',
            preserved: true,
            raw_sha256: 'f6e9a0d2214daf75bcd44f509d3ab6bc28181a93246134ef3509d4d7e268ff88',
            source_file: 'audit.jsonl',
          },
        })}
      />,
    );
    // Without a summary, the finding is titled by its place.
    expect(lines(view)).toEqual([
      'Detection reasons',
      '1',
      'Finding 1',
      'Finding 1',
      'Rule details',
      'Import Diagnostic',
      'Kind',
      'malformed_json',
      'Line',
      '3',
      'Message',
      'unexpected end of JSON input',
      'Preserved',
      'True',
      'Raw Sha256',
      'f6e9a0d2214daf75bcd44f509d3ab6bc28181a93246134ef3509d4d7e268ff88',
      'Source File',
      'audit.jsonl',
    ]);
  });

  it('puts an empty value and a list of records in sections', () => {
    renderView(
      <ReasonsDetails
        raw={JSON.stringify([{
          ...SIGMA_REASON,
          signature: {
            rule_name: 'Windows Defender Threat Detected',
            false_positives: [],
            related: [{ id: 'cf0c254b-22f1-4b2b-8221-e137b3c0af94', type: 'derived' }],
          },
          matched: undefined,
        }])}
      />,
    );
    expect(lines(details(cards('.reason-card')[0], 'Rule details'))).toEqual([
      'Rule details',
      'False Positives',
      '0 items',
      'Related',
      '1 item',
      'Id',
      'Type',
      'cf0c254b-22f1-4b2b-8221-e137b3c0af94',
      'derived',
    ]);
  });

  it('shows the records and lists of a match, its data and its context', () => {
    renderView(
      <ReasonsDetails
        raw={JSON.stringify([{
          ...YARA_REASON,
          matched: [{
            data: { data: 'UPX0', encoding: 'plain', sections: ['.text', 'UPX0'] },
            context: { data: '00555058300000', encoding: 'hex', window: { before: 4, after: 4 } },
            offset: 512,
            field: '/content',
            rule_strings: ['$upx0', '$upx1'],
          }],
        }])}
      />,
    );
    expect(lines(details(cards('.reason-card')[0], 'String details'))).toEqual([
      'String details',
      'Context',
      '00555058300000',
      'Context Encoding',
      'hex',
      'Sections',
      '.text',
      'UPX0',
      'Context Window',
      'Before',
      '4',
      'After',
      '4',
      'Rule Strings',
      '$upx0',
      '$upx1',
    ]);
  });

  it('shows the records and lists of a reference', () => {
    renderView(
      <ReferencesDetails
        raw={JSON.stringify([{
          target_id: 'Process:4242',
          relation_name: 'parent',
          image: { path: 'C:\\Windows\\explorer.exe', signed: true },
        }])}
      />,
    );
    expect(lines(cards('.reference-card')[0])).toEqual([
      'Reference 1',
      'parent',
      'Target',
      'Process:4242',
      'Image',
      'Path',
      'C:\\Windows\\explorer.exe',
      'Signed',
      'True',
    ]);
  });
});

describe('ReferencesDetails with THOR references', () => {
  it('shows each relation and its target, and offers to open the target', () => {
    const view = renderView(
      <ReferencesDetails raw={JSON.stringify([...THOR_REFERENCES, ...EXTRA_FIELDS_REFERENCES])} onSelectEvent={() => {}} />,
    );
    expect(lines(view.querySelector('.structured-view-heading')!)).toEqual(['Related objects', '5']);
    expect(cards('.reference-card').map((card) => lines(card))).toEqual([
      ['Reference 1', 'origin', 'derived from', 'Target', 'File:<REDACTED_PATH>\\<REDACTED_HOST>'],
      ['Reference 2', 'parent', 'derived from', 'Target', 'File:<REDACTED_PATH>\\<REDACTED_HOST>'],
      ['Reference 3', 'file', 'relates to', 'Target', 'File:<REDACTED_PATH>\\64bitmailagent.exe'],
      [
        'Reference 4',
        'parent',
        'derived from',
        'Target',
        'Process:4242',
        'Also known as',
        'ppid',
        'creator',
        'Confidence',
        '0.9',
        'Note',
        'from the process tree',
      ],
      ['Reference 5', 'advisory', 'Target', 'https://example.org/advisory'],
    ]);
    expect(fields(cards('.reference-card')[3])).toEqual([
      ['Confidence', '0.9'],
      ['Note', 'from the process tree'],
    ]);
    // A web address is not looked up, and only copied.
    expect(screen.getAllByRole('button').map((button) => button.getAttribute('aria-label'))).toEqual([
      'Open referenced object File:<REDACTED_PATH>\\<REDACTED_HOST>',
      'Open referenced object File:<REDACTED_PATH>\\<REDACTED_HOST>',
      'Open referenced object File:<REDACTED_PATH>\\64bitmailagent.exe',
      'Open referenced object Process:4242',
      'Copy URL',
    ]);
    expect(screen.queryAllByRole('link')).toEqual([]);
  });

  it('offers no lookup without a handler', () => {
    renderView(<ReferencesDetails raw={JSON.stringify(THOR_REFERENCES)} />);
    expect(screen.queryAllByRole('button')).toEqual([]);
    expect(cards('.reference-card')).toHaveLength(3);
  });

  it.each([
    { raw: undefined, shown: ['No references', 'This event does not point to related timeline objects.'] },
    { raw: 'null', shown: ['No references', 'This event does not point to related timeline objects.'] },
    {
      raw: '{"target_id":"Process:7"}',
      shown: ['Related objects', '1', 'Reference 1', 'Target', 'Process:7'],
    },
    {
      raw: 'not json',
      shown: ['This data could not be structured', 'The stored value is not valid JSON, so it is shown as plain text.', 'not json'],
    },
    { raw: '["Process:7","Process:8"]', shown: ['Related objects', '2', 'Items', '2 items', 'Process:7', 'Process:8'] },
  ])('shows $raw as $shown.0', ({ raw, shown }) => {
    expect(lines(renderView(<ReferencesDetails raw={raw} />))).toEqual(shown);
  });
});

// THOR writes its reasons and references as lists of records. A list that
// also holds other values shows each entry under its number, as many as the
// heading counts.
describe('lists that mix records with other values', () => {
  const heading = () => lines(document.querySelector('.structured-view-heading')!);

  it('shows every entry of a reason list', () => {
    renderView(
      <ReasonsDetails raw={JSON.stringify([HEURISTIC_REASON, 'Registry key larger than 1 MB', ['T1112', 'T1547']])} />,
    );
    expect({ heading: heading(), cards: cards('.reason-card').map((card) => lines(card)) }).toEqual({
      heading: ['Detection reasons', '3'],
      cards: [
        [
          'Finding 1',
          'Uncommon size of registry key',
          '50',
          'Matched strings',
          '1',
          'String 1',
          '1096142',
          'field <REDACTED_PATH>/size',
          'offset 0',
          'Rule details',
          'Origin',
          'internal',
          'Kind',
          'Internal Heuristic',
        ],
        ['Finding 2', 'Registry key larger than 1 MB'],
        ['Finding 3', 'Items', '2 items', 'T1112', 'T1547'],
      ],
    });
  });

  it('shows every entry of a reference list, numbered by its place', () => {
    renderView(
      <ReferencesDetails raw={JSON.stringify(['Process:4242', THOR_REFERENCES[2]])} onSelectEvent={() => {}} />,
    );
    expect({ heading: heading(), cards: cards('.reference-card').map((card) => lines(card)) }).toEqual({
      heading: ['Related objects', '2'],
      cards: [
        ['Reference 1', 'Process:4242'],
        ['Reference 2', 'file', 'relates to', 'Target', 'File:<REDACTED_PATH>\\64bitmailagent.exe'],
      ],
    });
    expect(screen.getAllByRole('button').map((button) => button.getAttribute('aria-label'))).toEqual([
      'Open referenced object File:<REDACTED_PATH>\\64bitmailagent.exe',
    ]);
  });
});

describe('SubjectDetails with a THOR file subject', () => {
  it('shows the scalars in a grid and each nested record or list in its own section', () => {
    const view = renderView(<SubjectDetails raw={JSON.stringify(FILE_SUBJECT)} />);
    expect(lines(view)).toEqual([
      'Subject details',
      'Type',
      'file',
      'Path',
      '<REDACTED_PATH>\\<REDACTED_HOST>',
      'Exists',
      'yes',
      'Extension',
      '.exe',
      'Magic Header',
      'EXE',
      'Size',
      '253952',
      'Hashes',
      '3 fields',
      'Md5',
      'c740c442fcd81928b072ef4d0634fe53',
      'Sha1',
      'c2f30d61715afea55498207ce25add2eaad8af98',
      'Sha256',
      '8a40f76fb3cc15f052a02b558541478692b29b93e96f1ccd719681c22065ef7e',
      'File Times',
      '3 fields',
      'Modified',
      '2024-11-14T02:57:15.6139819Z',
      'Accessed',
      '2024-11-14T02:57:15.6139819Z',
      'Created',
      '2024-11-14T02:57:15.6139819Z',
      'Permissions',
      '3 fields',
      'Type',
      'Windows permissions',
      'Owner',
      '<REDACTED_USER>',
      'Acl',
      '2 items',
      'Group',
      'Access',
      '<REDACTED_USER>',
      'R',
      '<REDACTED_USER> APPLICATION PACKAGES',
      'F',
      'Pe Info',
      '4 fields',
      'Company',
      'Microsoft Corporation',
      'Signed',
      'False',
      'Signatures',
      'Not set',
      'Internal Name',
      'SecurityHealthSystray',
    ]);
  });

  it('says when the event has no subject', () => {
    expect(lines(renderView(<SubjectDetails raw="{}" />))).toEqual([
      'No subject details',
      'This event does not include a structured subject.',
    ]);
  });
});

// Evidence comes from the scanned host, so a web address in it is text with
// a copy control, not a link one click opens. A signature's references come
// from the rule's author and stay links.
describe('web addresses', () => {
  const ADDRESS = 'http://198.51.100.7/stage2.ps1';
  let writes: string[];

  beforeEach(() => {
    writes = [];
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (text: string) => { writes.push(text); } },
      configurable: true,
    });
  });

  afterEach(() => {
    delete (navigator as { clipboard?: unknown }).clipboard;
  });

  it('shows an evidence address as text and copies it with a button', async () => {
    const view = renderView(<SubjectDetails raw={JSON.stringify({ type: 'url', url: ADDRESS })} />);

    expect(view.querySelector('a')).toBeNull();
    expect(fields(view)).toEqual([['Type', 'url'], ['Url', ADDRESS]]);
    const copy = screen.getByRole<HTMLButtonElement>('button', { name: 'Copy URL' });
    // A native button: Tab reaches it, Enter and Space press it.
    expect({ tag: copy.tagName, type: copy.type, tabIndex: copy.tabIndex }).toEqual({
      tag: 'BUTTON',
      type: 'button',
      tabIndex: 0,
    });

    copy.focus();
    fireEvent.click(copy);

    expect((await screen.findByRole('status')).textContent).toBe('Copied');
    expect(writes).toEqual([ADDRESS]);
    expect(document.activeElement?.getAttribute('aria-label')).toBe('URL copied');
  });

  it('says when the address could not be copied', async () => {
    delete (navigator as { clipboard?: unknown }).clipboard;
    renderView(<SubjectDetails raw={JSON.stringify({ url: ADDRESS })} />);

    fireEvent.click(screen.getByRole('button', { name: 'Copy URL' }));

    expect((await screen.findByRole('status')).textContent).toBe('Copy failed: select the URL to copy it');
  });

  it('links only the references of a signature', () => {
    const reason = {
      ...YARA_REASON,
      matched: [{ data: ADDRESS, field: '/content' }],
    };
    renderView(<ReasonsDetails raw={JSON.stringify([reason])} />);
    renderView(<ReferencesDetails raw={JSON.stringify([{ target_id: ADDRESS }])} onSelectEvent={() => {}} />);

    expect(screen.getAllByRole('link').map((link) => ({
      href: link.getAttribute('href'),
      target: link.getAttribute('target'),
      rel: link.getAttribute('rel'),
    }))).toEqual([
      { href: 'https://github.com/upx/upx', target: '_blank', rel: 'noopener noreferrer' },
    ]);
    // The matched string and the reference target.
    expect(screen.getAllByRole('button', { name: 'Copy URL' })).toHaveLength(2);
  });
});

// The Refs tab looks a target up when it is clicked:
// GET /api/reference-targets?target_id=<target>&limit=20.

const TARGET = 'File:C:\\Windows\\System32\\csrss.exe';

function match(eventId: string, title: string, overrides: Partial<ReferenceTargetMatch> = {}): ReferenceTargetMatch {
  return {
    event_id: eventId,
    object_id: TARGET,
    ts: '2024-01-10T12:00:00Z',
    ts_precision: 'second',
    object_type: 'file',
    time_kind: 'MODIFIED',
    title,
    entity: 'C:\\Windows\\System32\\csrss.exe',
    score: 0,
    ...overrides,
  };
}

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (error: Error) => void;
}

function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise;
    reject = rejectPromise;
  });
  return { promise, resolve, reject };
}

let requests: string[];
let answers: Array<Deferred<Response>>;

// Each lookup waits until the test answers it.
beforeEach(() => {
  requests = [];
  answers = [];
  vi.stubGlobal('fetch', vi.fn((input: RequestInfo | URL) => {
    requests.push(String(input));
    const answer = deferred<Response>();
    answers.push(answer);
    return answer.promise;
  }));
});

function targetsFound(events: ReferenceTargetMatch[], hasMore = false): Response {
  const body: ReferenceTargetResponse = { target_id: TARGET, events, has_more: hasMore };
  return new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } });
}

async function answer(response: Response) {
  await act(async () => {
    answers[answers.length - 1].resolve(response);
  });
}

const LOOKUP = `/api/reference-targets?target_id=${encodeURIComponent(TARGET).replace(/%20/g, '+')}&limit=20`;

function renderReference(onSelectEvent: (event: ReferenceTargetMatch, targetId: string) => void | Promise<void>) {
  renderView(
    <ReferencesDetails
      raw={JSON.stringify([{ target_id: TARGET, relation_name: 'file', relation_type: 'relates to' }])}
      onSelectEvent={onSelectEvent}
    />,
  );
}

const target = () => screen.getByRole('button', { name: `Open referenced object ${TARGET}` });
const targetSpins = () => document.querySelector('.reference-target__action .mantine-Loader-root') !== null;
const resolution = () => {
  const card = cards('.reference-card')[0];
  return lines(card).slice(lines(card).indexOf(TARGET) + 1);
};

describe('ReferenceCard lookup', () => {
  it('spins while it looks the target up and asks only once', async () => {
    renderReference(() => {});
    expect(targetSpins()).toBe(false);

    fireEvent.click(target());
    fireEvent.click(target());
    expect(requests).toEqual([LOOKUP]);
    expect(targetSpins()).toBe(true);
    expect(resolution()).toEqual([]);
  });

  it('opens the only matching event', async () => {
    const opening = deferred<void>();
    const onSelectEvent = vi.fn(() => opening.promise);
    renderReference(onSelectEvent);
    const only = match('00000000000000c3', 'csrss.exe');

    fireEvent.click(target());
    await answer(targetsFound([only]));
    expect(onSelectEvent).toHaveBeenCalledExactlyOnceWith(only, TARGET);
    // Still spinning until the pane has opened the event.
    expect(targetSpins()).toBe(true);
    fireEvent.click(target());
    expect(requests).toHaveLength(1);

    await act(async () => opening.resolve());
    expect(targetSpins()).toBe(false);
    expect(resolution()).toEqual([]);

    // A resolved single match is looked up again on the next click.
    fireEvent.click(target());
    expect(requests).toEqual([LOOKUP, LOOKUP]);
  });

  it('lists several matches, opens the one picked and hides the list on the next click', async () => {
    const onSelectEvent = vi.fn();
    renderReference(onSelectEvent);
    const first = match('00000000000000d4', 'csrss.exe', { score: 75 });
    const second = match('00000000000000e5', '', { entity: 'C:\\Windows\\System32\\csrss.exe', time_kind: 'CREATED', object_type: 'process' });

    fireEvent.click(target());
    await answer(targetsFound([first, second], true));
    expect(onSelectEvent).not.toHaveBeenCalled();
    expect(targetSpins()).toBe(false);
    expect(resolution()).toEqual([
      '2 matching timeline events · more matches available',
      '75',
      '2024-01-10 12:00:00 UTC',
      'file',
      'csrss.exe',
      'Modified',
      '2024-01-10 12:00:00 UTC',
      'process',
      'C:\\Windows\\System32\\csrss.exe',
      'Created',
    ]);
    // The time kind as stored shows on hover.
    expect(screen.getByText('Created').getAttribute('title')).toBe('CREATED');
    expect(screen.getByLabelText(`Events matching ${TARGET}`)).toBeTruthy();

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Open C:\\Windows\\System32\\csrss.exe' }));
    });
    expect(onSelectEvent).toHaveBeenCalledExactlyOnceWith(second, TARGET);
    expect(resolution()).toHaveLength(10);

    fireEvent.click(target());
    expect(resolution()).toEqual([]);
    expect(requests).toEqual([LOOKUP]);

    fireEvent.click(target());
    expect(requests).toEqual([LOOKUP, LOOKUP]);
  });

  it('spins on the match it is opening', async () => {
    const opening = deferred<void>();
    renderReference(() => opening.promise);
    fireEvent.click(target());
    await answer(targetsFound([match('00000000000000d4', 'first'), match('00000000000000e5', 'second')]));

    fireEvent.click(screen.getByRole('button', { name: 'Open second' }));
    const spinning = () => ['Open first', 'Open second'].map(
      (name) => screen.getByRole('button', { name }).querySelector('.mantine-Loader-root') !== null,
    );
    expect(spinning()).toEqual([false, true]);
    expect(targetSpins()).toBe(true);

    await act(async () => opening.resolve());
    expect(spinning()).toEqual([false, false]);
  });

  it('says when no imported event matches, until the next click', async () => {
    renderReference(() => {});
    fireEvent.click(target());
    await answer(targetsFound([]));
    expect(screen.getByRole('status').textContent).toBe('No imported timeline event matches this object.');
    expect(resolution()).toEqual(['No imported timeline event matches this object.']);

    fireEvent.click(target());
    expect(screen.queryByRole('status')).toBeNull();
    expect(requests).toEqual([LOOKUP]);
  });

  it('shows why the lookup failed and tries again on the next click', async () => {
    renderReference(() => {});
    fireEvent.click(target());
    await answer(new Response(JSON.stringify({ error: 'no active case' }), { status: 503, statusText: 'Service Unavailable' }));
    expect(screen.getByRole('alert').textContent).toBe('API error: 503 Service Unavailable: no active case');
    expect(targetSpins()).toBe(false);

    fireEvent.click(target());
    expect(requests).toEqual([LOOKUP, LOOKUP]);
    expect(screen.queryByRole('alert')).toBeNull();
    await answer(targetsFound([]));
    expect(screen.getByRole('status')).toBeTruthy();
  });

  it('shows why opening the only match failed', async () => {
    renderReference(() => Promise.reject(new Error('The event is no longer in this case')));
    fireEvent.click(target());
    await answer(targetsFound([match('00000000000000c3', 'csrss.exe')]));
    expect(screen.getByRole('alert').textContent).toBe('The event is no longer in this case');
    expect(targetSpins()).toBe(false);
  });

  it('shows why opening a listed match failed and keeps the list', async () => {
    renderReference((event) => (event.title === 'second' ? Promise.reject(new Error('gone')) : undefined));
    fireEvent.click(target());
    await answer(targetsFound([match('00000000000000d4', 'first'), match('00000000000000e5', 'second')]));

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Open second' }));
    });
    expect(screen.getByRole('alert').textContent).toBe('gone');
    expect(screen.getByRole('button', { name: 'Open first' })).toBeTruthy();
  });
});

// Random records built from the keys the cards read, with values of every
// JSON type: no shape may break a view. Each test renders 200 views, which
// takes over a second alone and up to 16 s on a busy machine.
describe('structured views with random records', { timeout: 30_000 }, () => {
  const KEYS = [
    'summary', 'name', 'message', 'type', 'score', 'sigtype', 'sigclass', 'signature', 'matched',
    'rule_name', 'rulename', 'description', 'kind', 'origin', 'tags', 'reference', 'ref',
    'data', 'value', 'match', 'string', 'encoding', 'context', 'field', 'offset',
    'target_id', 'target', 'id', 'relation_name', 'relation_names', 'relation_type', 'extra',
  ];
  const SCALARS = [null, '', 'text', 'https://example.org/x', 0, 42.5, Number.MAX_SAFE_INTEGER, true, false];

  // A seeded generator (mulberry32) keeps the shapes the same on every run.
  function generator(seed: number) {
    let state = seed;
    return (limit: number) => {
      state = (state + 0x6d2b79f5) | 0;
      let mixed = Math.imul(state ^ (state >>> 15), 1 | state);
      mixed = (mixed + Math.imul(mixed ^ (mixed >>> 7), 61 | mixed)) ^ mixed;
      return Math.floor((((mixed ^ (mixed >>> 14)) >>> 0) / 4294967296) * limit);
    };
  }

  function randomRecord(next: (limit: number) => number, depth: number): Record<string, unknown> {
    return Object.fromEntries(
      Array.from({ length: next(7) }, () => [KEYS[next(KEYS.length)], randomValue(next, depth + 1)]),
    );
  }

  function randomValue(next: (limit: number) => number, depth: number): unknown {
    const choice = next(depth > 3 ? 3 : 5);
    if (choice < 3) return SCALARS[next(SCALARS.length)];
    if (choice === 3) return Array.from({ length: next(4) }, () => randomValue(next, depth + 1));
    return randomRecord(next, depth);
  }

  it.each([
    ['ReasonsDetails', (raw: string) => <ReasonsDetails raw={raw} />],
    ['ReferencesDetails', (raw: string) => <ReferencesDetails raw={raw} onSelectEvent={() => {}} />],
    ['SubjectDetails', (raw: string) => <SubjectDetails raw={raw} />],
  ] as const)('%s renders 200 random shapes', (_, view) => {
    const next = generator(13);
    for (let index = 0; index < 200; index += 1) {
      // Mostly lists of records, the shape THOR writes, and every fifth a
      // bare value.
      const value = index % 5 === 4
        ? randomValue(next, 0)
        : Array.from({ length: 1 + next(3) }, () => randomRecord(next, 0));
      const raw = JSON.stringify(value);
      expect(() => {
        renderView(view(raw));
        cleanup();
      }, raw).not.toThrow();
    }
  });
});

describe('ReasonsDetails with the muted rules of a case', () => {
  const muted: MutedReason = {
    id: 7, kind: 'Sigma Rule', name: 'Windows Defender Threat Detected', created_at: '2026-11-22T16:00:00Z',
  };

  function control(overrides: Partial<MutedReasonsControl> = {}): MutedReasonsControl {
    return {
      reasons: [muted],
      paused: false,
      hosts: [],
      find: (identity) => (reasonKey(identity) === reasonKey(muted) ? muted : undefined),
      mute: vi.fn(async () => {}),
      unmute: vi.fn(async () => {}),
      setPaused: vi.fn(async () => {}),
      openList: vi.fn(),
      ...overrides,
    };
  }

  function renderReasons(shown: MutedReasonsControl, host?: string) {
    renderView(
      <MutedReasonsContext.Provider value={shown}>
        <ReasonsDetails raw={JSON.stringify([SIGMA_REASON, HEURISTIC_REASON, { summary: 'A note without a score' }])} host={host} />
      </MutedReasonsContext.Provider>,
    );
    return cards('.reason-card');
  }

  it('asks where to mute in a case of several hosts, and names a rule muted on this host', async () => {
    const onHost: MutedReason = { ...muted, id: 8, host: 'RUNE' };
    const shown = control({
      hosts: ['rune', 'colossus'],
      reasons: [onHost],
      find: (identity, host) => (reasonKey(identity) === reasonKey(muted) && host?.toLowerCase() === 'rune' ? onHost : undefined),
      showRule: vi.fn(),
    });
    const [sigma, heuristic] = renderReasons(shown, 'rune');
    expect(within(sigma).getByText('Muted on RUNE')).toBeTruthy();
    expect(within(sigma).getByText('This rule does not count towards the scores of this host.')).toBeTruthy();

    fireEvent.click(within(heuristic).getByRole('button', { name: 'Mute this rule' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Only on rune' }));
    await waitFor(() => expect(shown.mute).toHaveBeenCalledWith({
      kind: 'Internal Heuristic', name: 'Uncommon size of registry key',
    }, 'rune'));

    fireEvent.click(within(heuristic).getByRole('button', { name: 'Rules view' }));
    expect(shown.showRule).toHaveBeenCalledWith({ kind: 'Internal Heuristic', name: 'Uncommon size of registry key' });
  });

  it('marks a muted rule and lets it count again', async () => {
    const shown = control();
    const [sigma] = renderReasons(shown);
    expect(sigma.classList.contains('reason-card-muted')).toBe(true);
    expect(within(sigma).getByText('Muted')).toBeTruthy();
    expect(within(sigma).getByText('This rule does not count towards the scores of this case.')).toBeTruthy();
    // The score stays readable, struck through.
    expect(within(sigma).getByLabelText('Score 70, muted')).toBeTruthy();

    fireEvent.click(within(sigma).getByRole('button', { name: 'Unmute' }));
    await waitFor(() => expect(shown.unmute).toHaveBeenCalledWith(muted));
    fireEvent.click(within(sigma).getByRole('button', { name: 'Muted rules…' }));
    expect(shown.openList).toHaveBeenCalled();
  });

  it('mutes a rule, and a heuristic by its summary', async () => {
    const shown = control();
    const [, heuristic, note] = renderReasons(shown);
    expect(heuristic.classList.contains('reason-card-muted')).toBe(false);
    fireEvent.click(within(heuristic).getByRole('button', { name: 'Mute this rule' }));
    await waitFor(() => expect(shown.mute).toHaveBeenCalledWith({
      kind: 'Internal Heuristic', name: 'Uncommon size of registry key',
    }));
    // What gives no score cannot be muted.
    expect(within(note).queryByRole('button', { name: 'Mute this rule' })).toBeNull();
  });

  it('says that a paused list mutes nothing, and why a change failed', async () => {
    const shown = control({ paused: true, unmute: vi.fn(async () => { throw new Error('the case is read-only'); }) });
    const [sigma] = renderReasons(shown);
    expect(sigma.classList.contains('reason-card-muted')).toBe(false);
    expect(within(sigma).getByText('Muted, paused')).toBeTruthy();
    expect(within(sigma).getByLabelText('Score 70')).toBeTruthy();

    fireEvent.click(within(sigma).getByRole('button', { name: 'Unmute' }));
    expect((await within(sigma).findByRole('alert')).textContent).toBe('the case is read-only');
  });
});
