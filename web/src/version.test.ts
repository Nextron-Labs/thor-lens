import { describe, expect, it } from 'vitest';
import releaseLine from '../../internal/version/VERSION?raw';
import { APP_VERSION } from './version';

describe('APP_VERSION', () => {
  // vite.config.ts takes it from THORLENS_VERSION, which `make build-release`
  // sets to <release line>-<commit>, and else from internal/version/VERSION,
  // the file that the Go binary embeds too.
  it('starts with the release line that the Go binary embeds', () => {
    expect(releaseLine.trim()).toMatch(/^\d+\.\d+(\.\d+)?$/);
    expect(APP_VERSION.startsWith(releaseLine.trim())).toBe(true);
  });
});
