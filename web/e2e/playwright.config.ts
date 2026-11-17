import { defineConfig, devices } from '@playwright/test';

// The browser test of the built application. `make e2e` builds the web UI and
// a binary into a temporary directory, copies scenarios/ beside it and runs
// this configuration with THORLENS_E2E_DIR set to that directory. The binary
// serves an empty cases directory there, so each run starts at the importer.
const workDir = process.env.THORLENS_E2E_DIR;
if (!workDir) {
  throw new Error('THORLENS_E2E_DIR is not set: run `make e2e` from the repository root');
}
const port = Number(process.env.THORLENS_E2E_PORT || 18090);
const baseURL = `http://127.0.0.1:${port}`;

export default defineConfig({
  testDir: '.',
  outputDir: '../test-results',
  // One service holds the state of the whole flow, and a retry would start
  // with the case that the failed attempt opened.
  workers: 1,
  retries: 0,
  forbidOnly: !!process.env.CI,
  // The flow takes seconds; the limits leave room for a loaded runner, and a
  // step that waits for something that never appears fails after 15 seconds.
  timeout: 60_000,
  expect: { timeout: 15_000 },
  reporter: [['list'], ['html', { outputFolder: '../playwright-report', open: 'never' }]],
  use: {
    baseURL,
    actionTimeout: 15_000,
    navigationTimeout: 15_000,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [
    {
      name: 'chrome',
      use: {
        ...devices['Desktop Chrome'],
        // The installed Google Chrome locally; CI installs Playwright's Chromium.
        channel: process.env.CI ? undefined : 'chrome',
      },
    },
  ],
  webServer: {
    command: `"${workDir}/thorlens" serve --port ${port} --cases-dir "${workDir}/cases" --scenario-dir "${workDir}/scenarios"`,
    cwd: workDir,
    url: `${baseURL}/api/app-state`,
    reuseExistingServer: false,
    timeout: 60_000,
    stdout: 'pipe',
    stderr: 'pipe',
  },
});
