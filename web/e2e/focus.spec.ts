import type { Locator, Page } from '@playwright/test';
import { agent, expect, listen, open, review, test, world } from './support.ts';

// Where the keyboard is, and what assistive technology hears, when an answer
// changes the page under a person.

const unavailable = { json: { reason: 'storage_unavailable' }, status: 503 };

/** Counts how often the text of an alert changes, because each change is read out. */
async function watchAlert(page: Page): Promise<() => Promise<number>> {
  const changes = await page.getByRole('alert').evaluateHandle((alert) => {
    const seen = { count: 0 };
    new MutationObserver(() => (seen.count += 1)).observe(alert, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    return seen;
  });
  return () => changes.evaluate(({ count }) => count);
}

test('reads a failure out once, although every answer has another request ID', async ({
  page,
  expected,
}) => {
  expected.refusals(404);
  await open(page, 'demo-operator', '/calls/00000000-0000-4000-8000-000000000000');
  const line = page.getByText(/^Request ID/);
  const first = await line.textContent();
  const changes = await watchAlert(page);
  await expect(page.getByRole('alert')).toContainText('Not found');
  // The page asks again every two seconds, and shows the ID of the last answer.
  await expect.poll(() => line.textContent()).not.toBe(first);
  const second = await line.textContent();
  await expect.poll(() => line.textContent()).not.toBe(second);
  expect(await changes()).toBe(0);
});

for (const { part, path, address, show, title } of [
  {
    part: 'the evidence of a review',
    path: review('pending'),
    address: '**/api/v1/calls/*',
    show: (page: Page) => page.getByRole('button', { name: 'Show safe evidence' }).click(),
    title: 'Signed evidence',
  },
  {
    part: 'the changes of a policy',
    path: '/policies/p4',
    address: '**/api/v1/policies/p3',
    show: () => Promise.resolve(),
    title: 'Changes from p3',
  },
]) {
  test(`stays with ${part} when it loads after all`, async ({ page, expected }) => {
    expected.refusals(503);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.route(address, (route) => route.fulfill(unavailable));
    await open(page, 'demo-lead', path);
    await show(page);
    const retry = page.getByRole('button', { name: 'Try again' });
    await expect(retry).toBeVisible();
    await page.unroute(address);
    await retry.click();
    await expect(retry).toHaveCount(0);
    const heading = page.getByRole('heading', { name: title, exact: true });
    await expect(heading).toBeFocused();
    await expect(heading).toBeInViewport();
  });
}

for (const [button, confirm] of [
  ['Disable agent', 'Disable agent'],
  ['Change owner', 'Change owner'],
  ['Rotate credential', 'Rotate credential'],
] as const) {
  test(`keeps the keyboard in the dialog after a refusal: ${button}`, async ({
    page,
    expected,
  }) => {
    expected.refusals(412);
    await open(page, 'demo-operator', agent('report-bot'));
    await page.getByRole('button', { name: button }).click();
    const dialog = page.getByRole('dialog');
    const action = dialog.getByRole('button', { name: confirm });
    if (button === 'Change owner') await dialog.getByRole('combobox').selectOption({ index: 1 });
    await expect(action).toBeEnabled();
    // Someone else changes the agent after this person opened the question.
    await world(page, '/agent/change', { name: 'report-bot' });
    await action.focus();
    await page.keyboard.press('Enter');
    await expect(dialog.getByRole('alert')).toContainText('This agent changed');
    await expect(action).toBeFocused();
  });
}

test('shows the first new event at 400 percent, also with the filter open', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 256 });
  await open(page, 'demo-operator', '/events');
  const first = page.locator('.feed tbody tr').first().getByRole('link');
  for (const filter of ['closed', 'open']) {
    if (filter === 'open') {
      await page.getByRole('button', { name: 'Filter', exact: true }).click();
      await expect(page.getByRole('search')).toBeVisible();
    }
    // Reading further down holds the new rows back.
    await page.locator('.feed tbody tr').nth(5).scrollIntoViewIfNeeded();
    await world(page, '/events', { count: 2 });
    const show = page.getByRole('button', { name: 'Show 2 new events' });
    await show.focus();
    await page.keyboard.press('Enter');
    await expect(show).toHaveCount(0);
    await expect(first).toBeFocused();
    await expect(first).toBeInViewport();
  }
});

/** The keyboard is on something that a person can use or read, not on the page itself. */
async function expectPlace(page: Page): Promise<void> {
  await expect.poll(() => page.evaluate(() => document.activeElement?.tagName)).not.toBe('BODY');
}

async function expectGone(link: Locator): Promise<void> {
  await expect(link).toHaveCount(0, { timeout: 15_000 });
}

test('keeps the keyboard near its place when a poll removes a link', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-p2', '/overview');
  const dispatch = page.getByRole('main').getByRole('link', { name: 'Dispatch', exact: true });
  await dispatch.focus();
  await page.route('**/api/v1/health', (route) => route.fulfill(unavailable));
  await expectGone(dispatch);
  await expectPlace(page);
  await page.unroute('**/api/v1/health');

  await page.goto('/agents');
  const links = page.locator('.agents').getByRole('link');
  const [gone, next] = [await links.nth(1).textContent(), await links.nth(2).textContent()];
  await links.nth(1).focus();
  await page.route('**/api/v1/agents', async (route) => {
    const response = await route.fetch();
    const { items } = (await response.json()) as { items: { name: string }[] };
    await route.fulfill({ json: { items: items.filter(({ name }) => name !== gone) }, response });
  });
  await expectGone(links.filter({ hasText: gone ?? '' }));
  await expect(links.filter({ hasText: next ?? '' })).toBeFocused();
});

test('keeps the keyboard on the page when the first request arrives', async ({ page }) => {
  await open(page, 'demo-empty', '/events');
  const steps = page.getByRole('link', { name: 'steps to the first governed call' });
  await steps.focus();
  await world(page, '/rejection', { code: 'agent_inactive' });
  await expectGone(steps);
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
});

test('stays on a decided review while the agent uses the approval', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const row = page.locator('.decided tr').filter({ hasText: 'INC-2039' });
  await row.getByRole('link').focus();
  // The approval leaves one list before the other one has it.
  await page.route('**/api/v1/approvals?state=decided', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 800));
    await route.continue().catch(() => undefined);
  });
  const rows = await page.locator('.decided').evaluateHandle((table) => {
    const seen = { missing: 0 };
    new MutationObserver(() => {
      if (!table.textContent.includes('INC-2039')) seen.missing += 1;
    }).observe(table, { childList: true, subtree: true });
    return seen;
  });
  await world(page, '/approval/use', { name: 'approved' });
  await expect(row).toContainText('ApprovedSucceeded', { timeout: 15_000 });
  await expect(row.getByRole('link')).toBeFocused();
  expect(await rows.evaluate(({ missing }) => missing)).toBe(0);
});

test('says when someone else changes an agent or publishes a policy', async ({ page }) => {
  await open(page, 'demo-operator', agent('report-bot'));
  let said = await listen(page);
  await world(page, '/agent/status', { name: 'report-bot', status: 'disabled' });
  await expect(page.getByRole('button', { name: 'Enable agent' })).toBeVisible({ timeout: 15_000 });
  await expect.poll(async () => (await said()).join(' ')).toContain('Agent disabled.');

  await page.goto('/policies/p4');
  await expect(page.getByRole('link', { name: 'Draft a new revision' })).toBeVisible();
  said = await listen(page);
  await world(page, '/policy/publish');
  const again = page.getByRole('link', { name: 'Publish these rules again' });
  await expect(again).toBeVisible({ timeout: 15_000 });
  await expect
    .poll(async () => (await said()).join(' '))
    .toContain('Replaced by a later revision.');
});

test('leads to a time that is not complete', async ({ page }) => {
  await open(page, 'demo-operator', '/events?range=custom');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  for (const label of ['From, UTC', 'To, UTC']) {
    const field = page.getByLabel(label);
    await field.focus();
    // The date without the time.
    await page.keyboard.type('12232026');
    await page.getByRole('button', { name: 'Apply times' }).click();
    await expect(field).toHaveAttribute('aria-invalid', 'true');
    await expect(field).toHaveAccessibleDescription('Enter a complete date and time.');
    await expect(field).toBeFocused();
    expect(new URL(page.url()).search).toBe('?range=custom');
    await field.fill('2026-12-23T10:00');
  }
});
