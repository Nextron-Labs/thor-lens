// @vitest-environment jsdom
import { MantineProvider } from '@mantine/core';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it } from 'vitest';
import type { IngestReceiverLimits } from '../api/types';
import { theme } from '../theme';
import { ReceiverLimitsNotice } from './ReceiverLimitsNotice';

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

afterEach(cleanup);

const limits: IngestReceiverLimits = {
  max_scans: 10000,
  max_scans_per_connection: 1000,
  max_diagnostic_bytes: 64 << 20,
  max_session_bytes: 0,
  min_free_bytes: 1 << 30,
  refused_records: 0,
  unstored_diagnostics: 0,
  paused: false,
};

function renderNotice(value?: IngestReceiverLimits) {
  return render(
    <MantineProvider theme={theme}>
      <ReceiverLimitsNotice limits={value} />
    </MantineProvider>,
  );
}

describe('ReceiverLimitsNotice', () => {
  it('shows nothing while no limit applies', () => {
    renderNotice(limits);
    expect(screen.queryByRole('status')).toBeNull();
    cleanup();
    renderNotice(undefined);
    expect(screen.queryByRole('status')).toBeNull();
  });

  it('says why receiving is paused and that it resumes by itself', () => {
    renderNotice({
      ...limits,
      paused: true,
      pause_reason: 'less than 1024 MiB are free on the disk of the cases directory',
    });
    const notice = screen.getByRole('status');
    expect(notice.textContent).toContain('Receiving paused');
    expect(notice.textContent).toContain('Less than 1024 MiB are free on the disk of the cases directory.');
    expect(notice.textContent).toContain('resumes by itself');
  });

  it('counts refused records and rejected frames that were not kept', () => {
    renderNotice({ ...limits, refused_records: 1200, unstored_diagnostics: 3 });
    const notices = screen.getAllByRole('status').map((notice) => notice.textContent);
    expect(notices).toHaveLength(2);
    expect(notices[0]).toContain('1,200 records of scans beyond a scan limit were kept as receiver diagnostics');
    expect(notices[0]).toContain('The limits are now 10,000 scans per session and 1,000 per connection.');
    expect(notices[1]).toContain('3 rejected frames were counted but not kept');
    expect(notices[1]).toContain('64 MiB');
  });
});
