import { expect, test } from '@playwright/test';

// One analyst session on a fresh service: import the committed standard log
// fixture through the browser importer, then visit each main view. Each step
// checks what the view renders from the service's responses, so a renamed
// field that breaks a page fails here while both unit suites pass.
//
// The browser is new, so every section shows its guided tour on the first
// visit. A step that opens a section waits for that tour and leaves it before
// it uses the section: the explanation may stand over a control. The session
// leaves the tours as a user can: Skip tour, Next to Done, Escape, and Skip
// all tours, after which no further section shows one.
// "Tour" in Operations has five steps: the step on "Muted rules" belongs to
// the views that show scores.
const caseName = 'e2e-standard-log';
const fixtureName = 'standard-log-seeds.jsonl';
const hotfixTitle = 'Suspicious hotfix summary found';
const builtInScenarios = [
  'Event investigation',
  'Highlights and rabbit hole investigation',
  'Multi-host outlier triage',
  'Persistence sweep triage',
  'Score shadow correlation',
  'Top score neighborhood triage',
];

const timelineTour = [
  'Six views of one case',
  'Evidence over time',
  'Filters',
  'Evidence table',
  'Keyboard',
  'Status bar',
];

test('imports a log and opens the timeline, case, rules, agents and operations views', async ({ page }, testInfo) => {
  const pageErrors: string[] = [];
  page.on('pageerror', (error) => pageErrors.push(error.message));
  const fixture = `${testInfo.project.testDir}/../../testdata/${fixtureName}`;
  const tour = (title: string) => page.getByRole('dialog', { name: title, exact: true });
  const anyTour = page.locator('.lens-tour-callout');

  await test.step('the start page shows its tour to a new browser', async () => {
    await page.goto('/');
    await expect(tour('Where a case begins')).toContainText('Start page tour');
    await tour('Where a case begins').getByRole('button', { name: 'Skip tour' }).click();
    await expect(anyTour).toHaveCount(0);
  });

  await test.step('import the fixture through the browser importer', async () => {
    const fileChooser = page.waitForEvent('filechooser');
    await page.getByRole('button', { name: /^Choose a log/ }).click();
    await (await fileChooser).setFiles(fixture);
    await expect(page.getByRole('list', { name: 'Files selected for this case' })).toContainText(fixtureName);
    await page.getByRole('textbox', { name: 'Case name' }).fill(caseName);
    await page.getByRole('button', { name: 'Import and create case' }).click();

    await expect(page.getByRole('heading', { name: 'Import completed' })).toBeVisible();
    // File, format, source records, assessments, timed assessments.
    await expect(page.getByRole('row', { name: new RegExp(`^${fixtureName} thor_log 9 5 3 `) })).toBeVisible();
    await page.getByRole('button', { name: 'Open Timeline' }).click();
    await expect(page.getByRole('button', { name: `Current case ${caseName}. Show case actions` })).toBeVisible();
  });

  await test.step('the timeline shows its tour, which points at one part after the other', async () => {
    for (const [index, title] of timelineTour.entries()) {
      await expect(tour(title)).toContainText(`Timeline tour${index + 1} of ${timelineTour.length}`);
      // The outline stands around the part the step explains.
      await expect(page.locator('.lens-tour-ring')).toBeVisible();
      await tour(title).getByRole('button', { name: index + 1 < timelineTour.length ? 'Next' : 'Done' }).click();
    }
    await expect(anyTour).toHaveCount(0);
  });

  const rows = page.getByRole('table', { name: 'Evidence' }).getByRole('rowgroup').nth(1).getByRole('row');

  await test.step('the timeline lists the rows and a filter narrows them', async () => {
    await expect(rows).toHaveCount(11);
    await expect(page.getByText('11 table results', { exact: true })).toBeVisible();

    await page.getByRole('button', { name: 'Minimum score 60+: Warning and above' }).click();
    await expect(rows).toHaveCount(1);
    await expect(page.getByText('1 table result', { exact: true })).toBeVisible();
    await expect(rows.first()).toContainText(hotfixTitle);
  });

  await test.step('the inspector opens on a row and bookmarks it', async () => {
    await rows.filter({ hasText: hotfixTitle }).click();
    await expect(page.getByRole('button', { name: 'Close evidence details' })).toBeVisible();
    // The details open for the first time: their tour starts, with the
    // keyboard in it, and Escape closes the tour and not the details.
    await expect(tour('From this event to its surroundings')).toContainText('Evidence details tour1 of 3');
    await page.keyboard.press('Escape');
    await expect(anyTour).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'Close evidence details' })).toBeVisible();
    await expect(page.getByRole('tabpanel', { name: 'Overview' })).toContainText(`${fixtureName}:3`);

    // The first finding: the tour of the muted rules leads from "Mute this
    // rule" to "Muted rules" in the status bar, which is there with no muted
    // rule too.
    const mutedRules = page.getByRole('contentinfo', { name: 'Status' }).getByRole('button', { name: 'Muted rules: none' });
    await expect(mutedRules).toBeVisible();
    await page.getByRole('tab', { name: 'Reasons' }).click();
    await expect(page.getByRole('button', { name: 'Mute this rule' }).first()).toBeVisible();
    await expect(tour('Mute a noisy rule')).toContainText('Muted rules tour1 of 2');
    await tour('Mute a noisy rule').getByRole('button', { name: 'Next' }).click();
    await expect(tour('The muted rules')).toContainText('Muted rules tour2 of 2');
    await expect(page.locator('.lens-tour-ring')).toBeVisible();
    await tour('The muted rules').getByRole('button', { name: 'Done' }).click();
    await expect(anyTour).toHaveCount(0);

    await page.getByRole('button', { name: 'Add human bookmark' }).click();
    await expect(page.getByRole('button', { name: 'Remove human bookmark' })).toBeVisible();
  });

  await test.step('the case view shows the bookmarked point', async () => {
    await page.getByRole('button', { name: 'Case', exact: true }).click();
    await expect(tour('Four lanes')).toContainText('Case tour1 of 3');
    await tour('Four lanes').getByRole('button', { name: 'Skip all tours' }).click();
    await expect(anyTour).toHaveCount(0);
    await expect(page.getByRole('radio', { name: 'Actionable (1)' })).toBeChecked();
    await expect(page.getByText('1 timeline point', { exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: `Open case event ${hotfixTitle}` })).toBeVisible();
  });

  await test.step('the rules view shows each rule and what it matched', async () => {
    await page.getByRole('button', { name: 'Rules', exact: true }).click();
    // The fixture's three reasons: a heuristic and two filename IOCs.
    const rules = page.getByRole('navigation', { name: 'Rules' });
    await expect(rules.locator('[data-rule-key]')).toHaveCount(3);
    await rules.getByRole('button', { name: /No Windows hotfix was installed/ }).click();
    await expect(page.locator('.rules-panel-title')).toHaveText('No Windows hotfix was installed for the last 90 days.');
    await expect(page.getByRole('tab', { name: 'Objects 1' })).toBeVisible();

    // "Muted rules" in the status bar shows the muted rules alone.
    await page.getByRole('contentinfo', { name: 'Status' }).getByRole('button', { name: 'Muted rules: none' }).click();
    await expect(page.getByText('No rule is muted in this case.')).toBeVisible();
  });

  await test.step('the agents page lists the built-in scenarios', async () => {
    await page.getByRole('button', { name: 'Agents', exact: true }).click();
    await expect(page.getByRole('tabpanel', { name: 'Active 0' })).toContainText('No agents are running');

    await page.getByRole('tab', { name: 'Scenarios' }).click();
    const scenarios = page.getByRole('tabpanel', { name: 'Scenarios' });
    await expect(scenarios.getByText(`${builtInScenarios.length} valid`, { exact: true })).toBeVisible();
    for (const name of builtInScenarios) {
      await expect(scenarios.getByRole('button', { name: new RegExp(`^${name} Valid `) })).toBeVisible();
    }
    // After "Skip all tours" a first visit shows none: a tour would have
    // started within a second.
    await page.waitForTimeout(1500);
    await expect(anyTour).toHaveCount(0);
  });

  await test.step('operations shows the open case', async () => {
    await page.getByRole('button', { name: 'Operations', exact: true }).click();
    const operations = page.getByRole('main', { name: 'Operations' });
    await expect(operations.getByText(`Operational health and capacity for ${caseName}.`)).toBeVisible();
    // The MCP card names the case it serves under its details, which start closed.
    const mcp = operations.getByRole('region', { name: 'MCP for AI clients' });
    await mcp.getByRole('button', { name: 'Details' }).click();
    await expect(mcp.getByText(caseName, { exact: true })).toBeVisible();
    // The case's storage figures, which the page shows only for this case.
    await expect(operations.getByText(/^Source input /)).toBeVisible();
    await expect(operations.getByRole('region', { name: 'Storage volume' }).getByRole('progressbar')).toBeVisible();
  });

  await test.step('Tour in the status bar shows the tour of the open view on request', async () => {
    await expect(anyTour).toHaveCount(0);
    await page.getByRole('contentinfo', { name: 'Status' }).getByRole('button', { name: 'Tour' }).click();
    await expect(tour('Six views of one case')).toContainText('Operations tour1 of 5');
    await page.keyboard.press('Escape');
    await expect(anyTour).toHaveCount(0);
  });

  expect(pageErrors).toEqual([]);
});
