import { call, expect, listen, open, test, world } from './support.ts';

test('explains a denied call', async ({ page }) => {
  await open(page, 'demo-analyst', call('denied'));
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(
    'triage-bot tried to close INC-1042',
  );
  await expect(page.getByText('It did not happen.')).toBeVisible();
  const passage = page.locator('.passage');
  await expect(passage).toContainText('DENY');
  await expect(passage).toContainText('close_forbidden');
  await expect(passage).toContainText('No dispatch reserved');
  await expect(passage).toContainText('Nothing was sent');
  await expect(page.getByText('Newer events unverified')).toBeVisible();
  await expect(page.getByRole('link', { name: 'View policy revision p4' })).toHaveAttribute(
    'href',
    '/policies/p4',
  );
  await page.getByRole('button', { name: 'Show safe event fields' }).click();
  await expect(page.getByText('Event ID')).toBeVisible();
});

test('says that a permit is not a result', async ({ page }) => {
  await open(page, 'demo-analyst', call('dispatching'));
  await expect(page.getByText('Not known yet.')).toBeVisible();
  await expect(page.getByText('Permission to send, not proof that it happened.')).toBeVisible();
  await expect(page.getByText('Dispatch reserved · completion unconfirmed')).toBeVisible();
});

test('warns above the timeline about an unknown effect, and never offers a resend', async ({
  page,
}) => {
  await open(page, 'demo-analyst', call('unknown'));
  const warning = page.locator('.notice').filter({ hasText: 'Effect unknown · do not retry' });
  await expect(warning).toBeVisible();
  const [above, below] = await Promise.all([
    warning.boundingBox(),
    page.locator('.passage').boundingBox(),
  ]);
  expect((above?.y ?? 0) + (above?.height ?? 0)).toBeLessThanOrEqual(below?.y ?? 0);
  await expect(page.getByRole('button', { name: /retry|resend|send|again/i })).toHaveCount(0);
  // An analyst may read this but not reconcile it.
  await expect(page.getByText('Record the outcome')).toHaveCount(0);
});

test('lets an operator record the outcome from a receipt', async ({ page }) => {
  await open(page, 'demo-operator', call('unknown'));
  await expect(page.getByRole('radio', { checked: true })).toHaveCount(0);
  await page.getByRole('button', { name: 'Record outcome' }).click();
  await expect(page.getByLabel('Receipt reference')).toHaveAttribute('aria-invalid', 'true');
  await page.getByRole('radio', { name: 'It happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-synthetic-1');
  await page.getByRole('button', { name: 'Record outcome' }).click();
  await expect(page.locator('.answer')).toContainText(
    'It happened. An operator recorded this from a receipt.',
  );
  await expect(page.getByText('do not retry')).toHaveCount(0);
  // The form is gone, so focus goes to the title above the new answer.
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
});

test('shows in words and in shape whether a settled change happened', async ({ page }) => {
  await open(page, 'demo-analyst', call('reconciled-none'));
  const outside = page.locator('.passage-side[data-side="outside"]');
  await expect(page.locator('.answer')).toHaveText(
    'It did not happen. An operator recorded this from a receipt.',
  );
  await expect(outside).toContainText('Did not happen, by receipt');
  await expect(outside.locator('.glyph').first()).toHaveAttribute('data-form', 'undone');
  // No solid line, because nobody knows whether the request arrived.
  await expect(outside).toHaveAttribute('data-arrival', 'unconfirmed');

  await page.goto(call('reconciled'));
  await expect(page.locator('.answer')).toContainText('It happened.');
  await expect(outside).toContainText('Happened, by receipt');
  await expect(outside.locator('.glyph').first()).toHaveAttribute('data-form', 'done');
  await expect(outside).toHaveAttribute('data-arrival', 'reached');
});

test('does not mark the target for a call that was never sent', async ({ page }) => {
  await open(page, 'demo-analyst', call('late'));
  const outside = page.locator('.passage-side[data-side="outside"]');
  await expect(outside).toContainText('Nothing was sent');
  await expect(outside.locator('.glyph')).toHaveCount(0);
});

test('says once that a call finished, and leaves the focus alone', async ({ page }) => {
  await open(page, 'demo-analyst', call('dispatching'));
  const said = await listen(page);
  const copy = page.getByRole('button', { name: 'Copy full call ID' });
  await copy.focus();
  await page.waitForResponse('**/api/v1/calls/*');
  await world(page, '/call/settle', { name: 'dispatching' });
  await expect(page.locator('.answer')).toHaveText('It happened. The target confirmed it.');
  await expect.poll(said).toEqual(['It happened. The target confirmed it.']);
  await expect(copy).toBeFocused();
});

test('keeps the receipt when the answer is lost, and checks before asking again', async ({
  page,
  expected,
}) => {
  expected.lostRequests();
  await open(page, 'demo-operator', call('unknown'));
  await page.route('**/reconcile', async (route) => {
    await route.fetch();
    await route.abort();
  });
  await page.getByRole('radio', { name: 'Nothing happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-synthetic-2');
  await page.getByRole('button', { name: 'Record outcome' }).click();
  await expect(page.locator('.answer')).toContainText('It did not happen.');
  await expect(page.getByRole('button', { name: 'Record outcome' })).toHaveCount(0);
});

test('keeps the last answer on screen when a refresh fails', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-analyst', call('pending'));
  await page.route('**/api/v1/calls/*', (route) => route.abort());
  await expect(page.getByText(/could not be refreshed|not current|out of date/i)).toBeVisible();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('INC-2048');
});

test('says plainly that a record and its signed evidence do not agree', async ({ page }) => {
  await open(page, 'demo-analyst', '/events');
  await world(page, '/event/tamper', { call: 'unknown', kind: 'call.permitted' });
  await page.goto(call('unknown'));
  const warning = page
    .locator('.notice')
    .filter({ hasText: 'This record and its signed evidence do not agree' });
  await expect(warning).toBeVisible();
  await expect(warning).toContainText('Do not rely on this page.');
  await expect(page.locator('.verification')).toContainText(
    'The record and its signed evidence do not agree.',
  );
  await expect(page.locator('.verification .badge[data-tone="good"]')).toHaveCount(0);

  const events = page.locator('.ledger-entry');
  const bad = events.filter({ hasText: 'call.permitted' });
  await expect(bad.locator('.ledger-check')).toHaveText(/: Not verified$/);
  const good = events.filter({ hasText: 'approval.granted' });
  await expect(good.locator('.ledger-check')).toHaveText(/: Verified$/);
  // An honest call does not carry the warning.
  await page.goto(call('denied'));
  await expect(page.getByRole('heading', { level: 1 })).toContainText('INC-1042');
  await expect(warning).toHaveCount(0);
});
