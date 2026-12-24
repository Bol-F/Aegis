import type { Request } from '@playwright/test';
import type { CallDetail } from '../src/api/types.ts';
import { agent, call, expect, listen, open, review, test, world } from './support.ts';

test('explains a denied call', async ({ page }) => {
  await open(page, 'demo-analyst', call('denied'));
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(
    'Denied: triage-bot tried to close INC-1042',
  );
  await expect(page.getByText('It did not happen.')).toBeVisible();
  const passage = page.locator('.passage');
  await expect(passage).toContainText('Denied');
  await expect(passage).toContainText('close_forbidden');
  await expect(passage).toContainText('No dispatch reserved');
  await expect(passage).toContainText('Nothing was sent');
  // What the verifier covers elsewhere is no news about this call.
  await expect(page.locator('.verification .badge')).toHaveText(['Not verified yet']);
  await expect(page.locator('.verification .badge')).toHaveAttribute('data-tone', 'plain');
  await expect(page.locator('.verification')).toContainText('These events are newer.');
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
  await expect(page.getByText('Dispatch reserved, completion unconfirmed')).toBeVisible();
});

test('warns above the timeline about an unknown effect, and never offers a resend', async ({
  page,
}) => {
  await open(page, 'demo-analyst', call('unknown'));
  const warning = page.getByText('Effect unknown. Do not retry.');
  await expect(warning).toBeVisible();
  const [above, below] = await Promise.all([
    warning.boundingBox(),
    page.locator('.passage').boundingBox(),
  ]);
  expect((above?.y ?? 0) + (above?.height ?? 0)).toBeLessThanOrEqual(below?.y ?? 0);
  await expect(page.getByRole('button', { name: /retry|resend|send|again/i })).toHaveCount(0);
  // An analyst may read this but not reconcile it.
  await expect(page.getByText('Record the outcome')).toHaveCount(0);
  await expect(page.getByRole('heading', { name: 'Needs an operator' })).toBeVisible();
});

test('lets an operator record the outcome from a receipt', async ({ page }) => {
  await open(page, 'demo-operator', call('unknown'));
  await expect(page.getByRole('radio', { checked: true })).toHaveCount(0);
  const record = page.getByRole('button', { name: 'Continue' });
  await record.click();
  await expect(page.getByLabel('Receipt reference')).toHaveAttribute('aria-invalid', 'true');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page.getByRole('radio', { name: 'It happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-synthetic-1');
  await record.click();
  // It cannot be changed later, so the choice is repeated first.
  const dialog = page.getByRole('dialog');
  for (const text of ['INC-1987', 'It happened', 'rcpt-synthetic-1', 'You cannot change this']) {
    await expect(dialog).toContainText(text);
  }
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(record).toBeFocused();
  await expect(page.getByText('do not retry').first()).toBeVisible();
  await record.click();
  await dialog.getByRole('button', { name: 'Record that it happened' }).click();
  await expect(page.locator('.verdict')).toContainText('Happened, by receipt');
  await expect(page.locator('.answer')).toHaveText(
    'It happened. An operator recorded this from a receipt.',
  );
  await expect(page.getByText('do not retry')).toHaveCount(0);
  // The form is gone, so focus goes to the title above the new answer.
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
});

test('leads to the receipt in steps, and says how long nobody knows', async ({ page }) => {
  await open(page, 'demo-operator', call('unknown'));
  const form = page.locator('.section', {
    has: page.getByRole('heading', { name: 'Record the outcome' }),
  });
  await expect(form.locator('.unanswered')).toHaveText(/^\d+ min without an answer$/);
  const steps = form.getByRole('listitem');
  await expect(steps).toHaveCount(2);
  await expect(steps.first()).toContainText(call('unknown').replace('/calls/', ''));
  await expect(steps.last()).toContainText('Look it up at Lab ticket service.');
  // Somebody reviewed this change, so its ticket is known.
  await expect(steps.last().getByRole('link', { name: /^Open the ticket/ })).toHaveAttribute(
    'href',
    /^https:\/\/tickets\.example\.test\//,
  );
  const record = form.getByRole('button', { name: 'Continue' });
  await expect(record).toHaveAttribute('data-tone', 'waiting');
  await form.getByRole('radio', { name: 'Nothing happened' }).check();
  await expect(record).toHaveAttribute('data-tone', 'waiting');
  await form.getByLabel('Receipt reference').fill('rcpt-synthetic-1');
  await expect(record).toHaveAttribute('data-tone', 'primary');
});

test('has no way to record anything when someone found no receipt', async ({ page }) => {
  const sent: string[] = [];
  page.on('request', (request) => {
    if (request.method() !== 'GET') sent.push(request.url());
  });
  await open(page, 'demo-operator', call('unknown'));
  sent.length = 0;
  await page.getByRole('radio', { name: 'I found no receipt' }).check();
  await expect(page.locator('.reconcile')).toContainText('Leave this call open.');
  await expect(page.locator('.reconcile').getByRole('button')).toHaveCount(0);
  await expect(page.getByLabel('Receipt reference')).toHaveCount(0);
  await page.keyboard.press('Enter');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  // Someone who then finds it goes on where they were.
  await page.getByRole('radio', { name: 'It happened' }).check();
  await expect(page.getByLabel('Receipt reference')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Continue' })).toBeVisible();
  expect(sent).toEqual([]);
});

test('shows in words and in shape whether a settled change happened', async ({ page }) => {
  await open(page, 'demo-analyst', call('reconciled-none'));
  const outside = page.locator('.passage-side[data-side="outside"]');
  await expect(page.locator('.verdict')).toContainText('Did not happen, by receipt');
  await expect(page.locator('.answer')).toHaveText(
    'It did not happen. An operator recorded this from a receipt.',
  );
  await expect(outside).toContainText('Did not happen, by receipt');
  await expect(outside.locator('.glyph').first()).toHaveAttribute('data-form', 'undone');
  const undone = await outside.locator('.glyph').first().innerHTML();
  // No solid line, because nobody knows whether the request arrived.
  await expect(outside).toHaveAttribute('data-arrival', 'unconfirmed');

  await page.goto(call('reconciled'));
  await expect(page.locator('.answer')).toContainText('It happened.');
  await expect(outside).toContainText('Happened, by receipt');
  await expect(outside.locator('.glyph').first()).toHaveAttribute('data-form', 'done');
  // A name for the shape is not enough. What is drawn must differ too.
  expect(await outside.locator('.glyph').first().innerHTML()).not.toBe(undone);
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
  await expect(page.locator('.verdict')).toContainText('Succeeded');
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
  await page.getByRole('button', { name: 'Continue' }).click();
  await page
    .getByRole('dialog')
    .getByRole('button', { name: /^Record that nothing/ })
    .click();
  await expect(page.locator('.answer')).toContainText('It did not happen.');
  await expect(page.getByRole('button', { name: 'Continue' })).toHaveCount(0);
});

test('says that it could not check when nothing answers after a lost record', async ({
  page,
  expected,
}) => {
  expected.lostRequests();
  await open(page, 'demo-operator', call('unknown'));
  await page.getByRole('radio', { name: 'Nothing happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-synthetic-3');
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.route('**/api/v1/calls/**', (route) => route.abort());
  await page
    .getByRole('dialog')
    .getByRole('button', { name: /^Record that nothing/ })
    .click();
  const notice = page.getByRole('alert').filter({ hasText: 'The answer was lost' });
  await expect(notice).toContainText('could not be checked');
  await expect(notice).not.toContainText('still shows');
  await expect(page.getByLabel('Receipt reference')).toHaveValue('rcpt-synthetic-3');
  await page.unroute('**/api/v1/calls/**');
  await page.route('**/reconcile', (route) => route.abort());
  await page.getByRole('button', { name: 'Continue' }).click();
  await page
    .getByRole('dialog')
    .getByRole('button', { name: /^Record that nothing/ })
    .click();
  await expect(notice).toContainText('The server still shows this call as unknown.');
});

test('keeps the last answer on screen when a refresh fails', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-analyst', call('pending'));
  await page.route('**/api/v1/calls/*', (route) => route.abort());
  const said = await listen(page);
  await expect(
    page.locator('.notice').getByText(/could not be refreshed|not current|out of date/i),
  ).toBeVisible();
  await page.unroute('**/api/v1/calls/*');
  await expect.poll(said).toContain('This page is current again.');
  expect((await said())[0]).toMatch(/This page is not current\.$/);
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

test('says who has to act next', async ({ page }) => {
  await open(page, 'demo-lead', call('pending'));
  await expect(page.getByText('Needs a reviewer')).toBeVisible();
  await page.getByRole('link', { name: 'Open the review' }).click();
  await expect(page).toHaveURL(review('pending'));
  await page.goto(call('approved'));
  await expect(page.getByText('Waits for the agent')).toBeVisible();
  await page.goto(call('denied'));
  await expect(page.locator('.answer')).toContainText('It did not happen.');
  await expect(page.locator('.next-step')).toBeHidden();
});

test('puts the form to settle a call on the first screen', async ({ page }) => {
  for (const [width, height] of [
    [1440, 900],
    [390, 844],
  ] as const) {
    await page.setViewportSize({ width, height });
    if (width === 1440) await open(page, 'demo-operator', call('unknown'));
    await expect(page.getByRole('heading', { name: 'Record the outcome' })).toBeInViewport();
  }
});

test('lists the calls that are in one state now', async ({ page }) => {
  await open(page, 'demo-operator', '/health');
  await page.getByRole('link', { name: 'Show this call' }).click();
  await expect(page).toHaveURL('/calls?state=unknown');
  const rows = page.locator('.calls tbody tr');
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText('INC-1987');
  await expect(page.getByRole('link', { name: /^Events/ })).toHaveAttribute('aria-current', 'page');
  const heard = await listen(page);
  // The first count may still be on its way.
  const said = async () => (await heard()).filter((text) => text !== '1 call. Oldest first.');
  await world(page, '/call/settle', { name: 'unknown' });
  await expect(page.getByText('No call has an unknown effect')).toBeVisible({ timeout: 10_000 });
  await expect.poll(said).toEqual(['No calls.']);

  // The event still says "unknown", but the call is not unknown any more.
  await page.getByLabel('Other states').selectOption('succeeded');
  await expect(page).toHaveURL('/calls?state=succeeded');
  await expect(rows.first()).toContainText('Succeeded');
  await page.goBack();
  await expect(page).toHaveURL('/calls?state=unknown');
});

test('loads more calls and reads them all again', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await world(page, '/events', { count: 70 });
  const states = await page.request.get('/api/v1/calls?state=denied&limit=1');
  expect(states.ok()).toBe(true);
  await page.goto('/calls?state=denied');
  const rows = page.locator('.calls tbody tr');
  await expect(rows).toHaveCount(50);
  await page.getByRole('button', { name: 'More calls' }).click();
  await expect.poll(() => rows.count()).toBeGreaterThan(50);
  const links = await rows
    .getByRole('link')
    .evaluateAll((all) => all.map((each) => each.getAttribute('href')));
  expect(new Set(links).size).toBe(links.length);
  // Loading the list again keeps the pages that someone opened.
  await page.getByRole('button', { name: 'Load again' }).click();
  await expect(page.getByRole('status').getByText('The list was loaded again.')).toHaveCount(1);
  await expect(rows).toHaveCount(links.length);
});

test('never shows a failed read as an empty list', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/health');
  await page.route('**/api/v1/calls?*', (route) => route.abort());
  await page.goto('/calls?state=unknown');
  await expect(page.getByText('Aegis did not answer')).toBeVisible();
  await expect(page.getByText('No call has an unknown effect')).toHaveCount(0);
  await page.unroute('**/api/v1/calls?*');
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.locator('.calls tbody tr')).toHaveCount(1);
  await page.route('**/api/v1/calls?*', (route) => route.abort());
  await expect(page.locator('.notice').getByText(/This page is not current/)).toBeVisible({
    timeout: 10_000,
  });
  await expect(page.locator('.calls tbody tr')).toHaveCount(1);

  // One answer changes two things, and both are said.
  const said = await listen(page);
  await world(page, '/call/settle', { name: 'unknown' });
  await page.unroute('**/api/v1/calls?*');
  await expect
    .poll(async () => (await said()).join(' '), { timeout: 15_000 })
    .toContain('No calls.');
  expect((await said()).join(' ')).toContain('This page is current again.');
});

test('speaks to an owner only of the own agents', async ({ page }) => {
  await open(page, 'demo-developer', '/calls?state=unknown');
  await expect(
    page.getByText('None of your agents has a call with an unknown effect'),
  ).toBeVisible();
  await expect(page.getByText('Only calls of your agents.')).toBeVisible();
  await expect(page.getByText('No call has an unknown effect')).toHaveCount(0);
});

test('says when a list of ended calls was loaded, and loads it again', async ({ page }) => {
  await open(page, 'demo-operator', '/calls?state=succeeded');
  const rows = page.locator('.calls tbody tr');
  const before = await rows.count();
  await expect(page.getByText(/^Loaded at \d\d:\d\d:\d\d UTC$/)).toBeVisible();
  await world(page, '/call/settle', { name: 'unknown' });
  const said = await listen(page);
  await page.getByRole('button', { name: 'Load again' }).click();
  await expect(rows).toHaveCount(before + 1);
  await expect.poll(async () => (await said()).join(' ')).toContain('The list was loaded again.');
  await expect(page.getByRole('button', { name: 'Load again' })).toBeFocused();
  // A list that asks by itself needs no button.
  await page.getByRole('link', { name: 'Effect unknown' }).click();
  await expect(page.getByText('No call has an unknown effect')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Load again' })).toHaveCount(0);
});

test('keeps the keyboard in the list when the last page is there', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await world(page, '/events', { count: 70 });
  await page.goto('/calls?state=denied');
  const more = page.getByRole('button', { name: 'More calls' });
  const rows = page.locator('.calls tbody tr');
  await more.focus();
  for (let shown = 50; (await more.count()) > 0; shown = await rows.count()) {
    await expect(more).toBeFocused();
    await page.keyboard.press('Enter');
    await expect.poll(() => rows.count()).toBeGreaterThan(shown);
  }
  await expect(page.locator('.calls :focus')).toHaveCount(1);
});

test('does not give the reason for a review as the reason for an approval', async ({ page }) => {
  await open(page, 'demo-analyst', call('approved'));
  const granted = page.locator('.ledger-entry').filter({ hasText: 'approval.granted' });
  await expect(granted).toContainText('Nothing was sent yet.');
  await expect(granted).not.toContainText('needs');
  await expect(page.getByText('Allowed after a review')).toHaveCount(0);
  await page.goto(call('unknown'));
  await expect(page.locator('.fact').filter({ hasText: 'Recorded decision' })).toContainText(
    'after a review',
  );
  await expect(page.getByText('Effect became unknown')).toBeVisible();
});

test('names the page that each way back leads to', async ({ page }) => {
  await open(page, 'demo-lead', '/overview');
  // A call beside its list has the way back in its own bar.
  const back = page.locator('.page-back a, .call-bar a');
  for (const [from, to, label] of [
    ['/overview', call('unknown'), 'Back to the overview'],
    ['/calls?state=unknown', call('unknown'), 'Back to calls by state'],
    ['/health', '/calls?state=unknown', 'Back to health'],
    ['/events', call('unknown'), 'Back to events'],
    ['/approvals', review('pending'), 'Back to reviews'],
  ] as const) {
    await page.goto(from);
    await expect(page.locator('.loading')).toHaveCount(0);
    await page.locator(`main a[href="${to}"]`).first().click();
    await expect(page).toHaveURL(to);
    await expect(back).toHaveText(label);
    await back.click();
    await expect(page).toHaveURL(from);
  }
  // Another state of the same list, and an agent that the overview names.
  await page.goto('/calls?state=unknown');
  await page.getByLabel('Other states').selectOption('failed');
  await expect(back).toHaveText('Back to the previous state');
  await back.click();
  await expect(page).toHaveURL('/calls?state=unknown');
  const at = new Date(Date.now() + 3_600_000).toISOString();
  await world(page, '/agent/expire', { name: 'report-bot', at });
  await page.goto('/overview');
  await page.locator(`main a[href="${agent('report-bot')}"]`).click();
  await expect(back).toHaveText('Back to the overview');
  await back.click();
  await expect(page).toHaveURL('/overview');
  // From a call to its agent and its policy, and back.
  await page.goto(call('unknown'));
  for (const part of ['/agents/', '/policies/']) {
    await page.locator(`main a[href^="${part}"]`).first().click();
    await expect(back).toHaveText('Back to the call');
    await back.click();
    await expect(page).toHaveURL(call('unknown'));
  }
});

test('does not call a part of the history all of it', async ({ page }) => {
  await open(page, 'demo-developer', '/events');
  await world(page, '/feed/window', { size: 1 });
  await page.goto('/calls?state=reconciled');
  await expect(page.getByText('No call of your agents found so far')).toBeVisible();
  await expect(page.getByText(/^None of your agents has a call/)).toHaveCount(0);
  await expect(page.locator('.feed-count')).toHaveText('No calls so far.');
  const more = page.getByRole('button', { name: 'More calls' });
  while ((await more.count()) > 0) {
    const answer = page.waitForResponse('**/api/v1/calls?*');
    await more.click();
    await answer;
    await expect(page.getByRole('button', { name: 'Loading more calls' })).toHaveCount(0);
  }
  await expect(page.getByText(/^None of your agents has a call in the state/)).toBeVisible();
});

test('says when an effect became unknown, and when someone settled it', async ({ page }) => {
  await open(page, 'demo-analyst', '/events');
  for (const name of ['unknown', 'reconciled', 'reconciled-none']) {
    const answer = await page.request.get(`/api/v1${call(name)}`);
    const { events, reconciliation } = (await answer.json()) as CallDetail;
    const lost = events.find((event) => event.kind === 'call.unknown')?.at.slice(11, 23) ?? '';
    await page.goto(call(name));
    const fact = page.locator('.fact').filter({ hasText: 'Effect became unknown' });
    await expect(fact).toContainText(`${lost} UTC`);
    if (reconciliation === null) continue;
    expect(reconciliation.at.slice(11, 23)).not.toBe(lost);
    await expect(page.locator('.fact').filter({ hasText: 'Settled by' })).toContainText(
      `${reconciliation.at.slice(11, 19)} UTC`,
    );
  }
  await page.goto(call('dispatching'));
  await expect(page.locator('.fact').filter({ hasText: 'Finished' })).toContainText('Not finished');
});

test('leads to the first missing answer, and connects its error', async ({ page }) => {
  await open(page, 'demo-operator', call('unknown'));
  const record = page.getByRole('button', { name: 'Continue' });
  await record.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('radio', { name: 'It happened' })).toBeFocused();
  await expect(page.getByRole('group', { name: 'What did you find?' })).toHaveAccessibleDescription(
    'Choose what you found.',
  );
  await page.getByRole('radio', { name: 'It happened' }).check();
  await page.getByLabel('Receipt reference').fill('no');
  await record.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByLabel('Receipt reference')).toBeFocused();
});

for (const lost of [false, true]) {
  const how = lost ? 'and the own answer is lost' : 'and the own record is refused';
  test(`says that someone else settled the call first, ${how}`, async ({ page, expected }) => {
    if (lost) expected.lostRequests();
    else expected.refusals(409);
    await open(page, 'demo-operator', call('unknown'));
    await page.getByRole('radio', { name: 'Nothing happened' }).check();
    await page.getByLabel('Receipt reference').fill('rcpt-of-mine');
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.route('**/reconcile', async (route) => {
      await world(page, '/call/reconcile', { name: 'unknown', effect: 'effect_confirmed' });
      if (lost) await route.abort();
      else await route.continue();
    });
    await page
      .getByRole('dialog')
      .getByRole('button', { name: /^Record that nothing/ })
      .click();
    await expect(page.locator('.answer')).toContainText('It happened.');
    const notice = page.getByRole('alert').filter({ hasText: 'recorded the outcome first' });
    await expect(notice).toContainText('other-operator');
    await expect(notice).toContainText('Your record was not stored');
    await expect(notice).toContainText('Nothing happened');
    await expect(notice).toContainText('rcpt-of-mine');
    await expect(notice).toContainText('The two records do not agree.');
  });
}

test('says that the own record was not stored when someone settles the call later', async ({
  page,
  expected,
}) => {
  expected.lostRequests();
  await open(page, 'demo-operator', call('unknown'));
  await page.route('**/reconcile', (route) => route.abort());
  await page.getByRole('radio', { name: 'Nothing happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-of-mine');
  await page.getByRole('button', { name: 'Continue' }).click();
  await page
    .getByRole('dialog')
    .getByRole('button', { name: /^Record that nothing/ })
    .click();
  await expect(page.getByRole('alert')).toContainText('still shows this call as unknown');

  // The next refresh finds the record of someone else.
  await world(page, '/call/reconcile', { name: 'unknown', effect: 'effect_confirmed' });
  const notice = page.getByRole('alert').filter({ hasText: 'recorded the outcome first' });
  await expect(notice).toContainText('Your record was not stored');
  await expect(notice).toContainText('rcpt-of-mine');
});

test('knows an earlier record of the same person', async ({ page, expected }) => {
  expected.lostRequests();
  expected.refusals(409);
  await open(page, 'demo-operator', call('unknown'));
  const record = async (receipt: string) => {
    await page.getByRole('radio', { name: 'It happened' }).check();
    await page.getByLabel('Receipt reference').fill(receipt);
    await page.getByRole('button', { name: 'Continue' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Record that it happened' }).click();
  };
  let first: Request | null = null;
  await page.route('**/reconcile', async (route) => {
    if (first === null) {
      first = route.request();
      await route.abort();
      return;
    }
    // Now the first record arrives, late.
    const { headers, data } = { headers: first.headers(), data: first.postData() ?? '' };
    const late = await page.request.post(first.url(), { headers, data });
    expect(late.status()).toBe(200);
    await route.continue();
  });
  await record('rcpt-with-a-typo');
  await expect(page.getByRole('alert')).toContainText('still shows this call as unknown');
  await record('rcpt-corrected');
  const notice = page.getByRole('alert').filter({ hasText: 'Your earlier record is stored' });
  await expect(notice).toContainText('rcpt-with-a-typo');
  await expect(notice).toContainText('rcpt-corrected');
  await expect(page.getByText('recorded the outcome first')).toHaveCount(0);
});

test('never puts an unknown effect back over a recorded outcome', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', call('unknown'));
  let slow = false;
  await page.route(`**/api/v1${call('unknown')}`, async (route) => {
    if (!slow) return route.continue();
    slow = false;
    // This answer was true when Aegis wrote it, and it takes its time.
    const response = await route.fetch();
    await world(page, '/call/reconcile', { name: 'unknown', effect: 'effect_confirmed' });
    await new Promise((resolve) => setTimeout(resolve, 3000));
    await route.fulfill({ response }).catch(() => undefined);
  });
  await page.route('**/reconcile', async (route) => {
    slow = true;
    await route.abort();
  });
  await page.getByRole('radio', { name: 'It happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-of-mine');
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Record that it happened' }).click();
  const answer = page.locator('.answer');
  await expect(answer).toContainText('It happened.', { timeout: 10_000 });
  const seen = await answer.evaluate(
    (element) =>
      new Promise<string[]>((resolve) => {
        const texts: string[] = [];
        const watch = new MutationObserver(() => texts.push(element.textContent));
        watch.observe(element, { subtree: true, childList: true, characterData: true });
        setTimeout(() => {
          watch.disconnect();
          resolve(texts);
        }, 3500);
      }),
  );
  expect(seen).toEqual([]);
});

test('says that the record of someone else agrees with the own one', async ({ page, expected }) => {
  expected.refusals(409);
  await open(page, 'demo-operator', call('unknown'));
  await page.getByRole('radio', { name: 'It happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-of-mine');
  await page.getByRole('button', { name: 'Continue' }).click();
  await world(page, '/call/reconcile', { name: 'unknown', effect: 'effect_confirmed' });
  await page.getByRole('dialog').getByRole('button', { name: 'Record that it happened' }).click();
  const notice = page.getByRole('alert').filter({ hasText: 'recorded the outcome first' });
  await expect(notice).toContainText('Both records say the same');
  await expect(notice).not.toContainText('do not agree');
});

test('says that the own record is stored although its answer was lost', async ({
  page,
  expected,
}) => {
  expected.lostRequests();
  await open(page, 'demo-operator', call('unknown'));
  await page.route('**/reconcile', async (route) => {
    await route.fetch();
    await route.abort();
  });
  await page.getByRole('radio', { name: 'It happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-synthetic-4');
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Record that it happened' }).click();
  await expect(page.getByRole('alert')).toContainText('your record is stored');
  await expect(page.getByText('recorded the outcome first')).toHaveCount(0);
});

test('notices on a finished call what the verifier finds later', async ({ page }) => {
  await open(page, 'demo-analyst', call('closed'));
  const warning = page.getByText('This record and its signed evidence do not agree', {
    exact: true,
  });
  await expect(page.locator('.verification')).toContainText('Verified through sequence');
  await expect(warning).toHaveCount(0);
  await world(page, '/verification', { status: 'mismatch' });
  await expect(warning).toBeVisible({ timeout: 15_000 });
});

test('offers in the select only the states that have no link', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  for (const state of ['unknown', 'pending', 'succeeded']) {
    await page.goto(`/calls?state=${state}`);
    await expect(page.locator('.state-choice select')).toBeVisible();
    const options = page.getByLabel(/^(Other states|State now)$/).locator('option');
    const names = await options.allTextContents();
    expect(names.length).toBeGreaterThan(5);
    for (const link of ['Effect unknown', 'Waiting for a reviewer']) {
      expect(names).not.toContain(link);
    }
  }
});

test('claims no recovery when another state fails as well', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-operator', '/calls?state=unknown');
  const said = await listen(page);
  await page.route('**/api/v1/calls?*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await expect(page.locator('.notice').getByText(/This page is not current/)).toBeVisible({
    timeout: 10_000,
  });
  await page.getByRole('link', { name: 'Waiting for a reviewer' }).click();
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible();
  expect((await said()).join(' ')).not.toContain('current again');
});

test('does not pass an old list off as the present while Aegis is slow', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-p2', '/calls?state=unknown');
  await expect(page.getByText('No call has an unknown effect')).toBeVisible();
  await page.getByRole('link', { name: 'Health' }).click();
  await expect(page.getByText('This page reaches Aegis')).toBeVisible();
  await page.clock.runFor(30_000);
  await page.route('**/api/v1/calls?*', () => undefined);
  await page.goBack();
  await expect(page.getByText('No call has an unknown effect')).toBeVisible();
  await page.clock.runFor(4000);
  await expect(page.locator('.notice').getByText(/^Aegis has not answered yet/)).toBeVisible();
});

test('does not call an old page current before Aegis has answered', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-p2', '/agents');
  await expect(page.getByText('triage-bot').first()).toBeVisible();
  await page.route('**/api/v1/agents', () => undefined);
  const said = await listen(page);
  // A read is running when the person leaves, and Aegis is still silent when they come back.
  await page.clock.runFor(14_000);
  await page.getByRole('link', { name: 'Health' }).click();
  await expect(page.getByText('This page reaches Aegis')).toBeVisible();
  // Only the clock of the page ticks meanwhile. Otherwise Health could miss an answer
  // and speak of itself.
  await page.clock.setSystemTime(await page.evaluate(() => Date.now() + 20_000));
  await page.clock.runFor(1000);
  await page.goBack();
  await expect(page.getByText('triage-bot').first()).toBeVisible();
  await page.clock.runFor(4000);
  await expect(page.locator('.notice').getByText(/^Aegis has not answered yet/)).toBeVisible();
  expect((await said()).join(' ')).not.toContain('current again');
});

test('puts the call that waits longest on top', async ({ page }) => {
  await open(page, 'demo-operator', '/calls?state=pending');
  const times = await page
    .locator('.calls tbody time')
    .evaluateAll((all) => all.map((each) => each.getAttribute('datetime') ?? ''));
  expect(times.length).toBeGreaterThan(2);
  expect(times).toEqual([...times].sort());
  const asked = page.waitForRequest(/\/calls\?state=unknown/);
  await page.goto('/overview');
  expect((await asked).url()).toContain('order=oldest');
});

test('keeps the keyboard on the page when someone else decides a review', async ({ page }) => {
  await open(page, 'demo-lead', call('pending'));
  await page.getByRole('link', { name: 'Open the review' }).focus();
  await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
  await expect(page.getByText('Waits for the agent')).toBeVisible();
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
});

for (const [how, hours] of [
  ['behind', -1],
  ['ahead', 1],
] as const) {
  test(`says how long nobody knows with a clock that is ${how}`, async ({ page }) => {
    await page.addInitScript((shift) => {
      const now = Date.now.bind(Date);
      Date.now = () => now() + shift;
    }, hours * 3_600_000);
    await open(page, 'demo-operator', '/events');
    await expect(page.locator('.pin-age')).toHaveText(/^1\d min without an answer\.$/);
    await page.goto(call('unknown'));
    await expect(page.locator('.unanswered').first()).toHaveText(/^1\d min without an answer$/);
  });
}

test('says that the link to the ticket could not be read, and reads it again', async ({
  page,
  expected,
}) => {
  expected.lostRequests();
  let lost = true;
  await page.route('**/api/v1/approvals/*', (route) => (lost ? route.abort() : route.fallback()));
  await open(page, 'demo-operator', call('unknown'));
  const steps = page.locator('.reconcile-steps');
  await expect(steps).toContainText('The link to its ticket could not be read.');
  lost = false;
  await steps.getByRole('button', { name: 'Try again' }).click();
  await expect(steps.getByRole('link', { name: /^Open the ticket at its source/ })).toBeVisible();
  await expect(steps).not.toContainText('could not be read');
  await expect(page.locator('body')).not.toBeFocused();
});

test('says that there is nothing to record when someone found no receipt', async ({ page }) => {
  await open(page, 'demo-operator', call('unknown'));
  const said = await listen(page);
  await page.getByRole('radio', { name: 'It happened' }).check();
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  const none = page.getByRole('radio', { name: 'I found no receipt' });
  await expect(none).toBeChecked();
  await expect(none).toBeFocused();
  await expect.poll(said).toContain('Leave this call open. There is nothing to record.');
});
