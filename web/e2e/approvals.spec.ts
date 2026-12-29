import type { Page } from '@playwright/test';
import type { Approval } from '../src/api/types.ts';
import {
  call,
  expect,
  hideServerTime,
  listen,
  open,
  pressAtOnce,
  resize,
  review,
  test,
  world,
} from './support.ts';

const approve = 'Approve this exact change';

/** A phone shows the request first, and the choices when someone asks for them. */
async function unfold(page: Page) {
  await expect(page.locator('.vote-panel')).toBeVisible();
  const button = page.getByRole('button', { name: 'Decide', exact: true });
  if (await button.isVisible()) await button.click();
}

async function chooseAndAsk(page: Page, decision = approve, reason = 'matches_ticket') {
  await unfold(page);
  await page.getByRole('radio', { name: decision }).check();
  await page.getByLabel('Review reason').selectOption(reason);
  await next(page).click();
  await expect(page.getByRole('dialog')).toBeVisible();
}

/** The form can be used only while it shows this button. */
const next = (page: Page) => page.getByRole('button', { name: 'Continue' });

const confirm = (page: Page, name = approve) =>
  page.getByRole('dialog').getByRole('button', { name }).click();

test('orders the queue by expiry', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const requests = page.locator('.queue').first().getByRole('link');
  await expect(requests.first()).toHaveAccessibleName(
    'Review Close INC-2051 asked by resolver-bot',
  );
  await requests.nth(1).click();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(
    'resolver-bot asks to close INC-2048',
  );
});

test('says in ended reviews whether the change happened', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const row = (name: string) => page.locator('.decided tbody tr', { hasText: name });
  await expect(row('INC-1949')).toContainText('Did not happen, by receipt');
  await expect(row('INC-1949').locator('.glyph')).toHaveAttribute('data-form', 'undone');
  await expect(row('INC-1950')).toContainText('Happened, by receipt');
  await expect(row('INC-1950').locator('.glyph')).toHaveAttribute('data-form', 'done');
  await page.goto(review('reconciled-none'));
  await expect(page.locator('.review-status')).toHaveText(
    'Approval used. Did not happen, by receipt',
  );
});

test('needs a decision and then a reason, and preselects neither', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  const reason = page.getByLabel('Review reason');
  await expect(page.getByRole('radio', { checked: true })).toHaveCount(0);
  await expect(reason).toBeDisabled();
  await next(page).click();
  await expect(page.getByText('Choose a decision and a reason first.')).toBeVisible();
  await expect(page.getByRole('radio').first()).toBeFocused();

  for (const name of ['Reject request', approve]) {
    await page.getByRole('radio', { name }).check();
    await expect(reason).toHaveValue('');
    await next(page).click();
    await expect(page.getByText('Select a reason first.')).toBeVisible();
    await expect(reason).toBeFocused();
    await expect(page.getByRole('dialog')).toHaveCount(0);
  }
});

test('offers only the reasons that fit the decision', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  const reason = page.getByLabel('Review reason');
  const codes = () =>
    reason
      .locator('option')
      .evaluateAll((options) => options.map((option) => (option as HTMLOptionElement).value));

  await page.getByRole('radio', { name: approve }).check();
  expect(await codes()).toEqual(['', 'verified_with_requester', 'matches_ticket']);
  await reason.selectOption('matches_ticket');

  // The reason was for an approval, so it goes with it.
  await page.getByRole('radio', { name: 'Reject request' }).check();
  await expect(reason).toHaveValue('');
  expect(await codes()).toEqual([
    '',
    'wrong_target',
    'not_needed',
    'insufficient_context',
    'suspicious_request',
  ]);
  // An empty field is not enough, because the browser shows one for a stale reason too.
  await next(page).click();
  await expect(page.getByText('Select a reason first.')).toBeVisible();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await chooseAndAsk(page, 'Reject request', 'not_needed');
  await confirm(page, 'Reject request');
  await expect(page.getByText('Your vote is recorded')).toBeVisible();
  await expect(page.locator('.vote-panel')).toContainText('Not needed');
});

test('repeats the exact change and records the vote', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  await chooseAndAsk(page);
  const dialog = page.getByRole('dialog');
  for (const text of ['Lab ticket service', 'lab-tickets', 'INC-2048', 'Status to closed']) {
    await expect(dialog).toContainText(text);
  }
  // Enter must not decide anything just because the dialog opened.
  await page.keyboard.press('Enter');
  await expect(dialog).toBeVisible();
  await confirm(page);
  await expect(page.getByText('Your vote is recorded')).toBeVisible();
  await expect(page.getByText('Approved, waiting for agent').first()).toBeVisible();
  await expect(next(page)).toHaveCount(0);
});

test('drops the result of the vote once the agent used the approval', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  await chooseAndAsk(page);
  await confirm(page);
  await expect(page.getByText('Your vote is recorded')).toBeVisible();
  await expect(page.locator('.vote-result')).toBeFocused();
  const said = await listen(page);
  await world(page, '/approval/use', { name: 'pending' });
  await expect(page.locator('.review-status')).toContainText('Approval used. Succeeded');
  await expect(page.getByText('Your vote is recorded')).toHaveCount(0);
  await expect(page.getByText('Nothing was sent yet')).toHaveCount(0);
  await expect(page.locator('.vote-panel')).toContainText('demo-reviewer');
  expect(await said()).toEqual(['The agent used its approval. Outcome: Succeeded.']);
  // The result had the focus. What replaced it has it now.
  await expect(page.getByRole('heading', { name: 'What happened to this review' })).toBeFocused();
});

const isFocused = (element: Element) => element === document.activeElement;

test('can be decided with the keyboard alone', async ({ page, browserName }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const focused = page.locator(':focus');
  const tabTo = async (text: string | RegExp, near = focused) => {
    for (let count = 0; count < 40; count += 1) {
      await page.keyboard.press('Tab');
      if (((await near.count()) > 0 ? await near.textContent() : '')?.match(text)) return;
    }
    throw new Error(`No focus on ${String(text)}`);
  };
  // Tab stops at no link in WebKit. In Safari that is a setting of the person.
  if (browserName === 'webkit') await page.getByRole('link', { name: 'INC-2048' }).focus();
  else await tabTo(/INC-2048/, page.locator('tr:focus-within'));
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
  // Tab enters the group at its first choice, and Space selects it.
  const radio = page.getByRole('radio', { name: 'Reject request' });
  for (let count = 0; count < 40 && !(await radio.evaluate(isFocused)); count += 1) {
    await page.keyboard.press('Tab');
  }
  await page.keyboard.press('Space');
  await expect(radio).toBeChecked();
  await tabTo(/Select review reason/);
  await page.keyboard.press('ArrowDown');
  await expect(focused).not.toHaveValue('');
  await tabTo(/^Continue$/);
  await page.keyboard.press('Enter');
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  // Focus starts at the title and stays inside the dialog.
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(next(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(dialog).toBeVisible();
  await tabTo(/^Cancel$/);
  await tabTo(/^Reject request$/);
  const reject = dialog.getByRole('button', { name: 'Reject request' });
  await expect(reject).toBeFocused();
  // It confirms nothing in the first moment, so that a second press does no harm.
  await expect(reject).not.toHaveAttribute('aria-disabled');
  await page.keyboard.press('Space');
  await expect(page.getByText('Your vote is recorded')).toBeVisible();
  await expect(page.locator('.vote-result')).toBeFocused();
});

test('disables both controls while the vote is on its way', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  let release: () => void = () => undefined;
  const held = new Promise<void>((resolve) => (release = resolve));
  let votes = 0;
  await page.route('**/vote', async (route) => {
    votes += 1;
    await held;
    await route.continue();
  });
  await chooseAndAsk(page);
  await confirm(page);
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeDisabled();
  await dialog.getByRole('button', { name: 'Recording your vote' }).click({ force: true });
  await page.keyboard.press('Escape');
  await expect(dialog).toBeVisible();
  release();
  await expect(page.getByText('Your vote is recorded')).toBeVisible();
  expect(votes).toBe(1);
});

test('finds a recorded vote after its answer was lost', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-reviewer', review('pending'));
  let votes = 0;
  await page.route('**/vote', async (route) => {
    votes += 1;
    await route.fetch();
    await route.abort();
  });
  await chooseAndAsk(page);
  await confirm(page);
  await expect(page.getByText('The answer was lost, but your vote is recorded')).toBeVisible();
  await expect(next(page)).toHaveCount(0);
  expect(votes).toBe(1);
});

test('offers a vote again only after the server shows none', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-reviewer', review('pending'));
  await page.route('**/vote', (route) => route.abort());
  await chooseAndAsk(page);
  // The record cannot be read either, so the page does not know what happened.
  await page.route('**/api/v1/approvals/*', (route) => route.abort());
  await confirm(page);
  const again = page.getByRole('button', { name: 'Check the review again' });
  await expect(again).toBeVisible();
  await expect(next(page)).toHaveCount(0);
  await page.unroute('**/api/v1/approvals/*');
  await again.click();
  await expect(page.getByText('The answer was lost, and Aegis has no vote')).toBeVisible();
  await expect(next(page)).toBeEnabled();
  await expect(page.getByLabel('Review reason')).toHaveValue('matches_ticket');
});

test('refuses a vote on a record that changed, and shows the change', async ({
  page,
  expected,
}) => {
  expected.refusals(412);
  await open(page, 'demo-reviewer', review('pending'));
  await chooseAndAsk(page);
  await world(page, '/approval/change', { name: 'pending' });
  await confirm(page);
  await expect(page.getByText('This record changed. Your vote was not recorded.')).toBeVisible();
  await expect(page.locator('.vote-result')).toContainText('https://tickets.example.test/moved');
  await expect(next(page)).toBeEnabled();
});

test('shows a decision that someone else made first', async ({ page, expected }) => {
  expected.refusals(409);
  await open(page, 'demo-reviewer', review('pending'));
  await chooseAndAsk(page);
  // Polls bring the old record until the vote is out, so the page cannot know.
  let voted = false;
  page.on('request', (request) => (voted ||= request.url().endsWith('/vote')));
  const old = await page.request.get(`/api/v1${review('pending')}`);
  await page.route(`**/api/v1${review('pending')}`, (route) =>
    voted ? route.continue() : route.fulfill({ response: old }),
  );
  await world(page, '/approval/decide', { name: 'pending', vote: 'reject' });
  await confirm(page);
  await expect(page.getByText('This review was already decided.')).toBeVisible();
  await expect(page.locator('.vote-panel')).toContainText('other-reviewer');
  await expect(next(page)).toHaveCount(0);
});

test('stops the confirmation when someone else decides meanwhile', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  await chooseAndAsk(page);
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('button', { name: approve }).focus();
  await world(page, '/approval/decide', { name: 'pending', vote: 'reject' });

  await expect(dialog.getByRole('alert')).toContainText('other-reviewer rejected this request.');
  await expect(dialog.getByRole('button', { name: approve })).toBeDisabled();
  await expect(dialog.locator('.time-left')).toHaveCount(0);
  const close = dialog.getByRole('button', { name: 'Close' });
  await expect(close).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(dialog).toHaveCount(0);
  // The button that opened the dialog is gone, so focus goes to what replaced it.
  await expect(page.getByRole('heading', { name: 'What happened to this review' })).toBeFocused();
});

test('moves on from the confirm button when the time runs out', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-reviewer', review('pending'));
  // The server still calls the review open, so only the page's countdown ends it.
  await hideServerTime(page);
  await chooseAndAsk(page);
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('button', { name: approve }).focus();
  await page.clock.fastForward('05:00');

  await expect(dialog.getByRole('alert')).toContainText('The review expired.');
  await expect(dialog.getByRole('button', { name: approve })).toBeDisabled();
  await expect(dialog.getByRole('button', { name: 'Close' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(dialog).toHaveCount(0);
});

test('says once that someone else decided, and keeps the keyboard in place', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  const said = await listen(page);
  await page.getByRole('radio', { name: approve }).check();
  await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
  await expect(page.getByRole('heading', { name: 'What happened to this review' })).toBeFocused();
  // An approved review is still polled. The same record says nothing more.
  await page.waitForResponse(`**/api/v1${review('pending')}`);
  await page.waitForResponse(`**/api/v1${review('pending')}`);
  expect(await said()).toEqual(['other-reviewer approved this request. It waits for the agent.']);
});

test('does not take the focus from another part of the page', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  const evidence = page.getByRole('button', { name: 'Show safe evidence' });
  await evidence.focus();
  await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
  await expect(page.locator('.review-status')).toContainText('Approved');
  await expect(evidence).toBeFocused();
});

test('shows until when an approval can be used', async ({ page }) => {
  await open(page, 'demo-reviewer', review('approved'));
  const status = page.locator('.review-status');
  await expect(status).toContainText(/Can be used until \d\d:\d\d:\d\d UTC, \d\d:\d\d left/);
  await world(page, '/approval/expire-in', { name: 'approved', ms: 500 });
  await expect(status).toHaveText('Approved, but not used in time', { timeout: 8000 });
});

test('opens the call behind a review for a reviewer, and no other call', async ({
  page,
  expected,
}) => {
  expected.refusals(404);
  await open(page, 'demo-reviewer', review('pending'));
  await page.getByRole('radio', { name: approve }).check();
  await page.getByLabel('Review reason').selectOption('matches_ticket');
  await page.getByRole('button', { name: 'Show safe evidence' }).click();
  await expect(page.locator('.ledger-entry').first()).toBeVisible();
  // It opens beside the clock and the form, which keep what the person chose.
  await expect(page).toHaveURL(review('pending'));
  await expect(page.locator('.decision-bar .time-left')).toBeVisible();
  await expect(page.getByRole('radio', { name: approve })).toBeChecked();
  await expect(page.getByLabel('Review reason')).toHaveValue('matches_ticket');

  await page.getByRole('link', { name: 'Open the page of this call' }).click();
  await expect(page).toHaveURL(call('pending'));
  await expect(page.getByText('It has not happened.')).toBeVisible();
  await page.getByRole('link', { name: 'Back to the review' }).click();
  await expect(page).toHaveURL(review('pending'));

  await page.goto(call('denied'));
  await expect(page.getByText('It does not exist, or you may not see it.')).toBeVisible();
});

test('stops at expiry without a request that decides anything', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  await chooseAndAsk(page);
  await world(page, '/approval/expire-in', { name: 'pending', ms: 2500 });
  await page.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  await expect(next(page)).toHaveCount(0, { timeout: 8000 });
  await expect(page.getByText('Expired').first()).toBeVisible();
  await expect(page.locator('.time-left').filter({ hasText: '-' })).toHaveCount(0);
});

test('explains a review that already expired', async ({ page }) => {
  await open(page, 'demo-reviewer', review('expired'));
  await expect(page.locator('.review-status')).toHaveText('Expired');
  await expect(next(page)).toHaveCount(0);
});

for (const [persona, name, text] of [
  ['demo-reviewer', 'pending-own', 'You own this agent, so someone else must review'],
  ['demo-operator', 'pending', 'Operators'],
  ['demo-analyst', 'pending', ''],
] as const) {
  test(`gives ${persona} no vote on ${name}`, async ({ page }) => {
    await open(page, persona, review(name));
    await expect(page.getByText('You cannot decide this review')).toBeVisible();
    await expect(page.locator('.vote-panel')).toContainText(text);
    await expect(next(page)).toHaveCount(0);
  });
}

test('links a ticket safely, and only a web address', async ({ page }) => {
  await open(page, 'demo-reviewer-hostile', review('pending'));
  await expect(page.getByText('Aegis checked the form of its values, not whether')).toBeVisible();
  const link = page.getByRole('link', { name: 'Open the ticket at its source' });
  await expect(link).toHaveAttribute('rel', 'noopener noreferrer');
  await expect(link).toHaveAttribute('href', /^https:/);
  await page.goto(review('pending-hostile'));
  await expect(page.getByRole('heading', { level: 1 })).toContainText('<img');
  await expect(link).toHaveCount(0);
  await expect(page.locator('a[href^="javascript"]')).toHaveCount(0);
});

test('moves no row while someone uses the queue', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const rows = page.locator('.open-queue tbody tr');
  await expect(rows).toHaveCount(4);
  const second = rows.nth(1);
  await second.hover();
  const before = await second.boundingBox();
  await world(page, '/approval/decide', { name: 'pending-soon', vote: 'reject' });
  await world(page, '/approval/request', { name: 'late' });
  const fresh = page.getByRole('button', { name: 'Show 1 new request' });
  await expect(fresh).toBeVisible();
  await expect(rows.first()).toContainText('No longer open');
  await expect(rows).toHaveCount(4);
  expect(await second.boundingBox()).toEqual(before);

  await fresh.click();
  await expect(fresh).toHaveCount(0);
  await expect(rows).toHaveCount(4);
  await expect(rows.filter({ hasText: 'No longer open' })).toHaveCount(0);
  await expect(page.locator(':focus')).toHaveAccessibleName(
    /^Review Close INC-70\d\d asked by resolver-bot$/,
  );
});

test('shows new requests by itself once the queue is left alone', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-reviewer', '/approvals');
  const rows = page.locator('.open-queue tbody tr');
  await rows.nth(1).hover();
  await world(page, '/approval/request', { name: 'late' });
  await page.clock.runFor(4000);
  await expect(page.getByRole('button', { name: 'Show 1 new request' })).toBeVisible();
  await page.clock.runFor(10_000);
  await expect(rows).toHaveCount(5);
  await expect(page.getByRole('button', { name: 'Show 1 new request' })).toHaveCount(0);
});

test('says in the queue which request this person cannot decide', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const note = page.locator('.open-queue .queue-note');
  await expect(note).toHaveCount(1);
  await expect(note).toContainText('You own this agent');
});

test('keeps the target, the change and the time in view on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-reviewer', review('pending'));
  const bar = page.locator('.decision-bar');
  await unfold(page);
  await page.getByRole('radio', { name: approve }).check();
  for (const step of [
    page.getByRole('radio', { name: approve }),
    page.getByLabel('Review reason'),
    next(page),
  ]) {
    await step.scrollIntoViewIfNeeded();
    await step.focus();
    await expect(bar).toBeInViewport({ ratio: 0.99 });
    await expect(bar).toContainText('Close INC-2048');
    await expect(bar).toContainText('Lab ticket service');
    await expect(bar).toContainText(/\d\d:\d\d left/);
    // The bar covers nothing that has the focus.
    const [top, bottom] = await Promise.all([
      step.evaluate((element) => element.getBoundingClientRect().top),
      bar.evaluate((element) => element.getBoundingClientRect().bottom),
    ]);
    expect(top).toBeGreaterThanOrEqual(bottom);
  }
});

for (const [width, height] of [
  [1440, 900],
  [1280, 720],
  [1024, 768],
  [390, 844],
  [360, 740],
] as const) {
  test(`can be decided without scrolling at ${String(width)} by ${String(height)}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height });
    await open(page, 'demo-reviewer', review('pending'));
    await expect(page.locator('.decision-bar')).toBeInViewport({ ratio: 1 });
    await expect(page.getByText('Status to closed')).toBeInViewport({ ratio: 1 });
    await unfold(page);
    await expect(page.getByRole('radio', { checked: true })).toHaveCount(0);
    await page.getByRole('radio', { name: approve }).check();
    await page.getByLabel('Review reason').selectOption('matches_ticket');
    for (const control of [
      page.locator('.choice').first(),
      page.locator('.choice').last(),
      page.getByLabel('Review reason'),
      next(page),
    ]) {
      await expect(control).toBeInViewport({ ratio: 1 });
    }
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
  });
}

test('keeps the choices where they are when a person chooses on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-reviewer', review('pending'));
  await unfold(page);
  const other = page.locator('.choice').first();
  const before = await other.boundingBox();
  await page.getByRole('radio', { name: approve }).check();
  await expect(page.getByLabel('Review reason')).toBeEnabled();
  expect(await other.boundingBox()).toEqual(before);
});

test('opens the decision on a phone in its place, and keeps what was chosen', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-reviewer', review('pending'));
  const decide = page.getByRole('button', { name: 'Decide', exact: true });
  const choices = page.getByRole('radio');
  await expect(decide).toBeInViewport({ ratio: 1 });
  await expect(decide).toHaveAttribute('aria-expanded', 'false');
  await expect(choices.first()).toBeHidden();
  // The request can be read before anyone is asked to decide.
  for (const fact of ['Status to closed', 'ticket-team']) {
    await expect(page.getByText(fact, { exact: true }).first()).toBeInViewport({ ratio: 1 });
  }
  await decide.focus();
  await page.keyboard.press('Enter');
  await expect(choices.first()).toBeFocused();
  await expect(page.getByRole('radio', { checked: true })).toHaveCount(0);
  await page.getByRole('radio', { name: approve }).check();
  await page.getByLabel('Review reason').selectOption('matches_ticket');
  const hide = page.getByRole('button', { name: 'Hide the decision' });
  await expect(hide).toHaveAttribute('aria-expanded', 'true');
  await hide.focus();
  await page.keyboard.press('Enter');
  await expect(choices.first()).toBeHidden();
  await expect(decide).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('radio', { name: approve })).toBeChecked();
  await expect(page.getByLabel('Review reason')).toHaveValue('matches_ticket');
  // A large screen has room for both, so it has nothing to unfold.
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(hide).toBeHidden();
  await expect(choices.first()).toBeVisible();
});

test('has the way to the ticket beside the request, also on a phone', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  const ticket = page.getByRole('link', { name: /^Open the ticket/ });
  for (const [width, height] of [
    [1440, 900],
    [390, 844],
    [360, 740],
  ] as const) {
    await page.setViewportSize({ width, height });
    await expect(ticket).toBeInViewport({ ratio: 1 });
    const [link, panel] = [
      await ticket.boundingBox(),
      await page.locator('.vote-panel').boundingBox(),
    ];
    if (width < 900) expect((link?.y ?? 0) + (link?.height ?? 0)).toBeLessThan(panel?.y ?? 0);
  }
});

test('gives the main button its weight only when a decision and a reason are there', async ({
  page,
}) => {
  await open(page, 'demo-reviewer', review('pending'));
  await expect(next(page)).toHaveAttribute('data-tone', 'waiting');
  await page.getByRole('radio', { name: approve }).check();
  await expect(next(page)).toHaveAttribute('data-tone', 'waiting');
  await page.getByLabel('Review reason').selectOption('matches_ticket');
  await expect(next(page)).toHaveAttribute('data-tone', 'primary');
});

test('says in each row of the queue what this person can do', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  await expect(page.getByText('4 open, and you can decide 3 of them')).toBeVisible();
  const queue = page.locator('.open-queue tbody');
  const actions = queue.getByRole('link');
  await expect(actions).toHaveText(['Review', 'Review', 'Open', 'Review']);
  // The own agent is the one that someone else must decide.
  await expect(queue.getByRole('row').nth(2)).toContainText('You own this agent');
  // Only the request that ends first has the main color.
  await expect(queue.locator('[data-tone="primary"]')).toHaveCount(1);
  await expect(actions.first()).toHaveAttribute('data-tone', 'primary');
  await expect(actions.first()).toHaveCSS('text-decoration-line', 'none');
  // A click anywhere in the row leads there as well.
  await queue
    .getByRole('row')
    .nth(1)
    .click({ position: { x: 20, y: 10 } });
  await expect(page).toHaveURL(review('pending'));
});

test('marks a request that ends within two minutes', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const marked = page.locator('.open-queue .time-left[data-urgent]');
  await expect(marked).toHaveCount(1);
  await expect(
    page.locator('.open-queue tbody tr').first().locator('.time-left[data-urgent]'),
  ).toHaveText(/ left$/);
});

test('tells the reviewers that an approval led to an unknown effect', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const line = page.locator('.pin');
  await expect(line).toContainText('Did resolver-bot close INC-1987?');
  await expect(line).toContainText('An operator settles it.');
  // What waits for a decision runs out, so it stays above.
  const [queue, band, ended] = await Promise.all(
    [page.locator('.open-queue'), line, page.locator('.decided')].map((part) => part.boundingBox()),
  );
  expect(band?.y ?? 0).toBeGreaterThanOrEqual((queue?.y ?? 0) + (queue?.height ?? 0));
  expect(ended?.y ?? 0).toBeGreaterThanOrEqual((band?.y ?? 0) + (band?.height ?? 0));
  await line.getByRole('link').click();
  await expect(page).toHaveURL(new RegExp(`${review('unknown')}$|${call('unknown')}$`));
});

test('covers nothing that has the focus with the decision on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-reviewer', review('pending'));
  const panel = page.locator('.vote-panel');
  const check = async (what: string) => {
    for (const control of [
      page.getByRole('link', { name: /^Open the ticket/ }),
      page.getByRole('button', { name: 'Show safe evidence' }),
    ]) {
      for (let scrolled = 0; scrolled <= 400; scrolled += 80) {
        await page.evaluate((top) => {
          if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
          window.scrollTo(0, top);
        }, scrolled);
        await control.focus();
        // WebKit moves it into view a moment later.
        const covered = async () => {
          const [bottom, top] = await Promise.all([
            control.evaluate((element) => element.getBoundingClientRect().bottom),
            panel.evaluate((element) => element.getBoundingClientRect().top),
          ]);
          return bottom - top;
        };
        await expect
          .poll(covered, { message: `${what}, scrolled by ${String(scrolled)}` })
          .toBeLessThanOrEqual(0);
      }
    }
  };
  await check('nothing chosen');
  // The choices need more room than the button that asks for them.
  await unfold(page);
  await page.getByRole('radio', { name: approve }).check();
  for (const [width, height] of [
    [390, 844],
    [360, 740],
    [320, 640],
  ] as const) {
    await page.setViewportSize({ width, height });
    await check(`a choice at ${String(width)} by ${String(height)}`);
  }
});

test('leads to the next review after a vote', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-reviewer', review('pending'));
  await chooseAndAsk(page);
  await confirm(page);
  const link = page.getByRole('link', { name: 'Next review: Close INC-2051' });
  await expect(link).toBeInViewport();
  await link.click();
  await expect(page).toHaveURL(review('pending-soon'));
  await expect(page.locator('.page-back a')).toHaveText('Back to the previous review');
  // Nothing of the last decision is left.
  await expect(page.getByRole('radio', { checked: true })).toHaveCount(0);
  await expect(page.getByText('Your vote is recorded')).toHaveCount(0);
});

test('keeps the three facts in view on a phone held sideways', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await open(page, 'demo-reviewer', review('pending'));
  const bar = page.locator('.decision-bar');
  await next(page).scrollIntoViewIfNeeded();
  await next(page).focus();
  await expect(bar).toBeInViewport({ ratio: 0.99 });
  for (const text of ['Close INC-2048', 'Lab ticket service', /\d\d:\d\d left/]) {
    await expect(bar).toContainText(text);
  }
  const box = await bar.boundingBox();
  expect(box?.height).toBeLessThan(390 / 4);
  const button = await next(page).boundingBox();
  expect(button?.y).toBeGreaterThanOrEqual((box?.y ?? 0) + (box?.height ?? 0));
});

test('moves no row while someone uses the queue with the keyboard', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const rows = page.locator('.open-queue tbody tr');
  await expect(rows).toHaveCount(4);
  await rows.nth(1).getByRole('link').focus();
  await page.keyboard.press('Shift');
  await world(page, '/approval/decide', { name: 'pending-soon', vote: 'reject' });
  await world(page, '/approval/request', { name: 'late' });
  await expect(page.getByRole('button', { name: 'Show 1 new request' })).toBeVisible();
  await expect(rows).toHaveCount(4);
  await expect(rows.nth(1).getByRole('link')).toBeFocused();
});

test('gives the keyboard the next request when the one it was on is gone', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-reviewer', '/approvals');
  const rows = page.locator('.open-queue tbody tr');
  const first = rows.first().getByRole('link');
  await first.focus();
  await expect(first).toHaveAccessibleName(/INC-2051/);
  await world(page, '/approval/decide', { name: 'pending-soon', vote: 'reject' });
  await page.clock.runFor(4000);
  await expect(rows.first()).toContainText('No longer open');
  await page.clock.runFor(10_000);
  await expect(rows).toHaveCount(3);
  await expect(first).toHaveAccessibleName(/INC-2048/);
  await expect(first).toBeFocused();
});

test('does not call a full list of reviews complete', async ({ page }) => {
  await open(page, 'demo-lead', '/policies');
  const answer = await page.request.get('/api/v1/approvals?state=open');
  const { items } = (await answer.json()) as { items: object[] };
  const full = Array.from({ length: 100 }, (_, index) => ({
    ...items[0],
    id: `00000000-0000-4000-8000-${String(index).padStart(12, '0')}`,
    state: 'approved',
  }));
  await page.route('**/api/v1/approvals?state=open', (route) =>
    route.fulfill({ json: { items: full } }),
  );
  await page.goto('/approvals');
  await expect(page.getByText('None of the listed requests waits for a decision')).toBeVisible();
  await expect(page.getByText('Nothing is waiting for a decision')).toHaveCount(0);
  await page.goto('/overview');
  await expect(page.getByText('More requests may wait than Aegis lists')).toBeVisible();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(
    'At least 2 things need a person',
  );
  await expect(page.getByText('No request waits for a reviewer.')).toHaveCount(0);
});

test('shows in the evidence of a review what happened after it opened', async ({ page }) => {
  await open(page, 'demo-reviewer', review('approved'));
  await page.getByRole('button', { name: 'Show safe evidence' }).click();
  const entries = page.locator('.ledger-entry');
  await expect(entries.filter({ hasText: 'approval.granted' })).toHaveCount(1);
  await expect(entries.filter({ hasText: 'call.succeeded' })).toHaveCount(0);
  await world(page, '/approval/use', { name: 'approved' });
  await expect(entries.filter({ hasText: 'call.succeeded' })).toHaveCount(1, { timeout: 10_000 });
});

test('says what follows if the agent does not come back', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  await page.getByRole('radio', { name: approve }).check();
  await expect(page.locator('.vote-panel')).toContainText(
    'If the agent does not come back in time, nothing is sent.',
  );
});

test('shows the whole target at 400 percent', async ({ page }) => {
  // 1280 by 1024 pixels at 400 percent, and a narrower window.
  for (const [width, height] of [
    [320, 256],
    [360, 300],
  ] as const) {
    await page.setViewportSize({ width, height });
    if (width === 320) await open(page, 'demo-reviewer', review('pending'));
    const target = page.locator('.decision-bar-target dd');
    await expect(target).toHaveText('Lab ticket service');
    const lines = await target.evaluate((element) => {
      const range = document.createRange();
      range.selectNodeContents(element);
      return new Set([...range.getClientRects()].map((box) => Math.round(box.top))).size;
    });
    expect(lines).toBe(1);
    const bar = await page.locator('.decision-bar').boundingBox();
    expect(bar?.height).toBeLessThan(height / 2);
  }
});

test('says which of the two lists is not current', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-reviewer', '/approvals');
  await expect(page.getByRole('heading', { name: 'Decided and ended reviews' })).toBeVisible();
  const said = await listen(page);
  const fail = (state: string) =>
    page.route(`**/api/v1/approvals?state=${state}`, (route) =>
      route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
    );
  await fail('decided');
  await expect
    .poll(said, { timeout: 15_000 })
    .toEqual(['Aegis cannot reach its database. The list of ended reviews is not current.']);
  await fail('open');
  const both = async () => (await said()).join(' ');
  await expect
    .poll(both, { timeout: 15_000 })
    .toContain('The list of open reviews is not current.');
  await page.unroute('**/api/v1/approvals?state=open');
  await expect
    .poll(both, { timeout: 15_000 })
    .toContain('The list of open reviews is current again.');
  expect(await both()).not.toContain('ended reviews is current again');
  await page.unroute('**/api/v1/approvals?state=decided');
  await expect
    .poll(both, { timeout: 15_000 })
    .toContain('The list of ended reviews is current again.');
});

test('keeps the keyboard when the next review or a decided one goes away', async ({ page }) => {
  await open(page, 'demo-reviewer', review('approved'));
  for (const name of ['pending-hostile', 'pending']) {
    await world(page, '/approval/decide', { name, vote: 'reject' });
  }
  const link = page.getByRole('link', { name: /^Next review/ });
  await expect(link).toContainText('INC-2051');
  await link.focus();
  await world(page, '/approval/decide', { name: 'pending-soon', vote: 'reject' });
  await expect(link).toHaveCount(0, { timeout: 10_000 });
  await expect(page.getByRole('heading', { name: 'What happened to this review' })).toBeFocused();

  await page.goto('/approvals');
  const row = page.locator('.decided').getByRole('link', { name: /INC-2039/ });
  await row.focus();
  await world(page, '/approval/use', { name: 'approved' });
  await expect(page.locator('.decided tr').filter({ hasText: 'INC-2039' })).toContainText(
    'ApprovedSucceeded',
    { timeout: 15_000 },
  );
  await expect(page.locator('.decided :focus')).toHaveCount(1);
});

test('does not say that nothing waits when the list was cut', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const answer = await page.request.get('/api/v1/approvals?state=open');
  const { items } = (await answer.json()) as { items: object[] };
  const full = Array.from({ length: 100 }, (_, index) => ({
    ...items[0],
    id: `00000000-0000-4000-8000-${String(index).padStart(12, '0')}`,
    can_vote: false,
    cannot_vote_reason: 'owner_cannot_review',
  }));
  await page.route('**/api/v1/approvals?state=open', (route) =>
    route.fulfill({ json: { items: full } }),
  );
  await page.goto(review('approved'));
  await expect(page.getByText(/^None of the 100 listed requests/)).toBeVisible();
  await expect(page.getByText('No other request waits for your decision.')).toHaveCount(0);
  await page.getByRole('link', { name: 'See the queue' }).click();
  await expect(page).toHaveURL('/approvals');
});

test('names the columns for a screen reader on a phone too', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-reviewer', '/approvals');
  const [queue, ended] = [page.locator('.open-queue'), page.locator('.decided')];
  for (const name of ['Time left', 'Request', 'Owner', 'Expires, UTC', 'Action', 'Target']) {
    await expect(queue.getByRole('columnheader', { name, exact: true }), name).toHaveCount(1);
  }
  const columns = ['Decided or expired, UTC', 'Request', 'Decided by', 'Review', 'At the target'];
  for (const name of columns) {
    await expect(ended.getByRole('columnheader', { name, exact: true }), name).toHaveCount(1);
  }
  // The eye has no columns there, so a word says what each name is.
  const first = queue.locator('tbody tr').first();
  await expect(first.locator('.cell-owner')).toHaveText('owned by ticket-team');
  await expect(first.locator('.cell-outcome')).toHaveText('at Lab ticket service');
  await expect(first.getByText('owned by')).toBeVisible();
  await expect(first.getByText('at', { exact: true })).toBeVisible();
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(first.getByText('owned by')).toBeHidden();
  await expect(first.getByText('at', { exact: true })).toBeHidden();
});

test('shows an unknown effect after an approval as what it is', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const row = (name: string) => page.locator('.decided tbody tr', { hasText: name });
  const unknown = row('INC-1987');
  await expect(unknown).toHaveAttribute('data-state', 'unknown');
  await expect(unknown).toContainText('Effect unknown. Do not retry.');
  await expect(unknown.locator('.glyph')).toHaveAttribute('data-form', 'unknown');
  await expect(unknown.locator('.way')).toHaveAttribute('data-track', 'unconfirmed');
  await expect(unknown).not.toContainText('Nothing sent');
  // Aegis ended this one after the approval, and the review does not say so.
  await expect(row('INC-1978')).toContainText('Too late to send. Nothing was sent.');

  const beyond = page.locator('.beyond');
  await page.goto(review('unknown'));
  await expect(beyond.getByRole('heading')).toHaveText('Effect unknown. Do not retry.');
  await expect(beyond).toHaveAttribute('data-form', 'unknown');
  for (const name of ['rejected', 'expired']) {
    await page.goto(review(name));
    await expect(beyond.getByRole('heading'), name).toHaveText('Nothing sent');
    await expect(beyond.locator('.glyph'), name).toHaveCount(0);
  }
});

test('approves nothing with a double-click on the button before', async ({ page }) => {
  let votes = 0;
  await page.route('**/vote', async (route) => {
    votes += 1;
    await route.abort();
  });
  await open(page, 'demo-reviewer', review('pending'));
  await pressAtOnce(page);
  await chooseAndAsk(page);
  const button = page.getByRole('dialog').getByRole('button', { name: approve });
  await expect(button).toHaveAttribute('data-tried', 'true');
  await expect(button).not.toHaveAttribute('aria-disabled');
  await expect(page.getByRole('dialog')).toBeVisible();
  expect(votes).toBe(0);
});

test('tells a reviewer of an unknown effect where the band is out of view', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-reviewer', '/approvals');
  const line = page.locator('.page-note').getByRole('link', {
    name: '1 approved change has an unknown effect. Do not retry.',
    exact: true,
  });
  await expect(line).toBeInViewport({ ratio: 1 });
  await line.click();
  await expect(page).toHaveURL(call('unknown'));
  // The band says it where there is room, so nothing is said twice.
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/approvals');
  await expect(page.locator('.pin')).toBeInViewport({ ratio: 1 });
  await expect(line).toBeHidden();
  // A long queue pushes the band down, and then the line is there again.
  for (const name of ['third', 'fourth', 'fifth']) await world(page, '/approval/request', { name });
  await page.goto('/approvals');
  await expect(page.locator('.open-queue tbody tr')).toHaveCount(7);
  await expect(line).toBeInViewport({ ratio: 1 });
});

test('says of an unknown effect in every low window what lies below it', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  await expect(page.locator('.unknown-below')).toHaveCount(1);
  // A phone on its side, a laptop at 200 percent, and windows of a tablet and a laptop.
  for (const [width, height] of [
    [844, 390],
    [683, 325],
    [768, 600],
    [960, 540],
    [1024, 600],
    [1280, 500],
    [1366, 420],
  ] as const) {
    await resize(page, width, height);
    const seen = await page.evaluate(() =>
      ['.unknown-below a', '.pin a'].some((name) => {
        const box = document.querySelector(name)?.getBoundingClientRect();
        return box !== undefined && box.height > 0 && box.bottom <= innerHeight;
      }),
    );
    expect(seen, `${String(width)} by ${String(height)}`).toBe(true);
  }
});

test('keeps the keyboard when what it says of an unknown effect goes away', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await open(page, 'demo-reviewer', '/approvals');
  for (const name of ['third', 'fourth', 'fifth']) await world(page, '/approval/request', { name });
  await page.goto('/approvals');
  const line = page.locator('.unknown-below').getByRole('link');
  await expect(line).toBeVisible();
  await line.focus();
  // The seventh request ends, and the band is in view again.
  await world(page, '/approval/decide', { name: 'fifth', vote: 'reject' });
  await expect(page.locator('.open-queue tbody tr')).toHaveCount(6, { timeout: 15_000 });
  await expect(line).toBeFocused();
  // An operator settles the call, so nothing is left to say.
  await world(page, '/call/settle', { name: 'unknown' });
  await expect(line).toHaveCount(0, { timeout: 15_000 });
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
});

test('keeps the keyboard when the open reviews can be read again', async ({ page, expected }) => {
  expected.refusals(503);
  await page.route('**/api/v1/approvals?state=open', (route) =>
    route.fulfill({ status: 503, json: { reason: 'storage_unavailable' } }),
  );
  await open(page, 'demo-reviewer', '/approvals');
  const band = page.locator('.pin');
  await band.getByRole('link').focus();
  await expect(band.getByRole('link')).toBeFocused();
  await page.unroute('**/api/v1/approvals?state=open');
  await expect(page.locator('.open-queue tbody tr').first()).toBeVisible({ timeout: 15_000 });
  // The band now stands below the queue.
  await expect(band).toBeVisible();
  await expect(page.locator(':focus')).toHaveText('Reviews');
});

test('says of a review that nobody decided that it was not decided', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const row = page.locator('.decided tbody tr', { hasText: 'INC-1981' });
  await expect(row.locator('.cell-left')).toHaveText('Not decided');
  await expect(row).toContainText('No longer valid');
});

test('covers no request with the head of the page and its line', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  await expect(page.locator('.unknown-below')).toHaveCount(1);
  for (const width of [320, 350, 360, 390, 640, 700, 844, 900, 1000]) {
    await resize(page, width, 640);
    const { head, room } = await page.evaluate(() => ({
      head: document.querySelector('.page-head')?.getBoundingClientRect().height ?? Infinity,
      room: Number.parseFloat(getComputedStyle(document.documentElement).scrollPaddingTop),
    }));
    expect(room, `${String(width)} px`).toBeGreaterThanOrEqual(head);
  }
});

for (const persona of ['demo-reviewer', 'demo-owner']) {
  test(`says that a change got an unknown effect to the reviewer: ${persona}`, async ({ page }) => {
    let known = false;
    await page.route('**/api/v1/approvals?state=decided', async (route) => {
      const response = await route.fetch();
      const { items } = (await response.json()) as { items: Approval[] };
      const settled = items.filter((each) => each.call_state !== 'unknown');
      await route.fulfill({ response, json: { items: known ? items : settled } });
    });
    const answered = page.waitForResponse('**/api/v1/approvals?state=decided');
    await open(page, persona, review('pending'));
    // What the first answer brings is not new.
    await answered;
    const requester = page.locator('.fact', { hasText: 'Requester' });
    await expect(requester).toContainText('resolver-bot');
    await expect(requester).not.toContainText('unknown effect');
    const said = await listen(page);
    known = true;
    await expect(requester).toContainText('Its change to INC-1987 has an unknown effect.', {
      timeout: 15_000,
    });
    expect((await said()).filter((text) => text !== '')).toEqual([
      'A call has an unknown effect. Do not retry it.',
    ]);
  });
}

test('counts for an owner who reviews only what the lists of this person show', async ({
  page,
}) => {
  // The number needs both answers. The list itself asks for fewer calls.
  const answered = Promise.all([
    page.waitForResponse('**/api/v1/calls?state=unknown&order=oldest&limit=100'),
    page.waitForResponse('**/api/v1/approvals?state=decided'),
  ]);
  await open(page, 'demo-owner', '/calls?state=unknown');
  await answered;
  const none = async () => {
    await expect(page.getByRole('link', { name: /^Events/ })).toHaveText('Events');
    await expect(page.getByRole('link', { name: /^Effect unknown/ })).toHaveText('Effect unknown');
  };
  await none();
  await expect(page.locator('.feed tbody [data-kind="call"]')).toHaveCount(0);
  const waiting = page.getByRole('link', { name: 'Waiting for a reviewer' });
  await expect(waiting).toHaveText('Waiting for a reviewer 1');
  await waiting.click();
  await expect(page.locator('.feed tbody [data-kind="call"]')).toHaveCount(1);
  await none();
});

for (const name of ['pending', 'approved']) {
  test(`says only what was true when Aegis last answered: ${name}`, async ({ page, expected }) => {
    expected.lostRequests();
    await open(page, 'demo-reviewer', review(name));
    const beyond = page.locator('.beyond').getByRole('heading', { level: 2 });
    const status = page.locator('.review-status');
    await expect(beyond).toHaveText('Nothing sent yet');
    if (name === 'pending') await expect(status).toContainText(/No action sent(?! when)/);
    await page.route('**/api/v1/**', (route) => route.abort());
    await expect(beyond).toHaveText('Nothing sent when last checked');
    if (name === 'pending') await expect(status).toContainText('No action sent when last checked');
  });
}

test('leads to each unknown effect also when the open reviews cannot be read', async ({
  page,
  expected,
}) => {
  expected.refusals(503);
  await page.route('**/api/v1/approvals?state=open', (route) =>
    route.fulfill({ status: 503, json: { reason: 'storage_unavailable' } }),
  );
  await page.route('**/api/v1/approvals?state=decided', async (route) => {
    const response = await route.fetch();
    const { items } = (await response.json()) as { items: Approval[] };
    const twice = items.map((each) =>
      each.resource === 'INC-2012'
        ? { ...each, call_state: 'unknown', call_reason: 'outcome_unknown' }
        : each,
    );
    await route.fulfill({ response, json: { items: twice } });
  });
  await open(page, 'demo-reviewer', '/approvals');
  const band = page.locator('.pin');
  await expect(band).toContainText('2 approved changes have an unknown effect.');
  await expect(band).not.toContainText('marked below');
  await resize(page, 360, 800);
  const warning = page.locator('.unknown-below');
  await expect(warning).toContainText('2 approved changes have an unknown effect. Do not retry them.');
  await expect(warning).toBeInViewport({ ratio: 1 });
  await expect(band.getByRole('link', { name: 'Close INC-2012' })).toBeVisible();
  await band.getByRole('link', { name: 'Close INC-1987' }).click();
  await expect(page).toHaveURL(call('unknown'));
});

test('does not say that it is too late while a vote is on its way', async ({ page }) => {
  const { promise: waits, resolve: answer } = Promise.withResolvers<undefined>();
  await open(page, 'demo-reviewer', review('pending'));
  const said = await listen(page);
  await page.route('**/vote', async (route) => {
    const response = await route.fetch();
    await waits;
    await route.fulfill({ response });
  });
  // The page behind the dialog must not learn of the vote before the answer.
  await world(page, '/approval/expire-in', { name: 'pending', ms: 6000 });
  await chooseAndAsk(page);
  await page.route('**/api/v1/approvals/*', async (route) => {
    await waits;
    await route.fallback();
  });
  await confirm(page);
  const dialog = page.getByRole('dialog');
  await expect(dialog.locator('.time-left')).toContainText('00:00', { timeout: 10_000 });
  await expect(dialog).toContainText('Recording your vote');
  await expect(dialog.getByRole('alert')).toHaveCount(0);
  // Neither the page behind it nor the voice of the dialog says so.
  await expect(page.getByText('time to decide is over')).toHaveCount(0);
  await expect(page.locator('.beyond')).toContainText('If Aegis recorded an approval');
  expect((await said()).join(' ')).not.toContain('time to decide is over');
  answer(undefined);
  await expect(page.getByText('Your vote is recorded')).toBeVisible();
});

test('says that a lost approval was recorded and ended unused', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-reviewer', review('pending'));
  await page.route('**/vote', async (route) => {
    await route.fetch();
    await page.route('**/api/v1/approvals/*', async (read) => {
      const response = await read.fetch();
      const record = (await response.json()) as Approval;
      const ended = { state: 'expired', call_state: 'expired', call_reason: 'approval_expired' };
      await read.fulfill({ response, json: { ...record, ...ended } });
    });
    await route.abort();
  });
  await chooseAndAsk(page);
  await confirm(page);
  const result = page.locator('.vote-result');
  await expect(result).toContainText('Aegis recorded your approval.');
  await expect(result).not.toContainText('does not count');
  await expect(result).toBeFocused();
});

test('says before a decision that nobody knows an earlier effect', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  const requester = page.locator('.fact', { hasText: 'Requester' });
  await expect(requester).toContainText('Its change to INC-1987 has an unknown effect.');
  // It goes once somebody settles that call.
  await world(page, '/call/settle', { name: 'unknown' });
  await expect(requester).not.toContainText('unknown effect', { timeout: 15_000 });
});

test('says of the target only what is known after a lost vote', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-reviewer', review('pending'));
  const beyond = page.locator('.beyond');
  await expect(beyond.getByRole('heading', { level: 2 })).toHaveText('Nothing sent yet');
  await expect(beyond).toContainText('If you approve');
  await page.route('**/vote', async (route) => {
    await route.fetch();
    await page.route('**/api/v1/**', (other) => other.abort());
    await route.abort();
  });
  await chooseAndAsk(page);
  await confirm(page);
  await expect(page.getByText('Your vote may have been recorded.')).toBeVisible();
  await expect(beyond.getByRole('heading')).toHaveText('Not known now');
  await expect(beyond).not.toContainText('If you approve');
  await expect(page.locator('.review-status')).toContainText('Your vote is not confirmed');
  await expect(page.locator('.review-status')).not.toContainText('No action sent');
});

test('offers no approval at the target after the time ran out', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-reviewer', review('pending'));
  await world(page, '/approval/expire-in', { name: 'pending', ms: 5000 });
  await expect(page.locator('.decision-bar')).toContainText(/00:0\d left/);
  await page.route('**/api/v1/**', (route) => route.abort());
  await expect(page.getByText('The time to decide is over', { exact: true })).toBeVisible({
    timeout: 10_000,
  });
  const beyond = page.locator('.beyond');
  await expect(beyond).toContainText('nobody can approve this request any more');
  await expect(beyond).not.toContainText('If you approve');
});

test('keeps the last request in its place, although nothing else is listed', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  // The first request of an installation, with no ended review beside it.
  await page.route('**/api/v1/approvals?*', async (route) => {
    const response = await route.fetch();
    const { items } = (await response.json()) as { items: { resource: string }[] };
    const only = items.filter(({ resource }) => resource === 'INC-2048');
    const open = !route.request().url().includes('decided');
    await route.fulfill({ response, json: { items: open ? only : [] } });
  });
  await page.goto('/approvals');
  const row = page.locator('.open-queue tbody tr');
  await expect(row).toHaveCount(1);
  await row.getByRole('link').focus();
  await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
  await expect(row).toContainText('No longer open', { timeout: 10_000 });
  await expect(row.getByRole('link')).toBeFocused();
  // It was approved, so nothing here may say that Aegis ended it.
  await expect(row.locator('.way')).toHaveCount(0);
});

test('says on an empty page too that the ended reviews are not current', async ({
  page,
  expected,
}) => {
  expected.refusals(503);
  await page.clock.install();
  await open(page, 'demo-empty', '/approvals');
  await expect(page.locator('.page-state')).toContainText('Nothing is waiting for a decision');
  const said = await listen(page);
  await page.route('**/api/v1/approvals?*decided*', (route) =>
    route.fulfill({ status: 503, json: { reason: 'storage_unavailable' } }),
  );
  await page.clock.runFor(11_000);
  await expect(page.locator('.open-queue + .notice')).toContainText(
    'The list of ended reviews is not current.',
  );
  await expect
    .poll(said)
    .toContainEqual(expect.stringContaining('The list of ended reviews is not current.'));
  await expect(page.getByText('Nothing is waiting for a decision')).toBeVisible();
});

test('keeps names and times apart in the lists at every width', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  await page.route('**/api/v1/approvals?*', async (route) => {
    const response = await route.fetch();
    const { items } = (await response.json()) as { items: { agent: string }[] };
    await route.fulfill({
      response,
      json: { items: items.map((each) => ({ ...each, agent: 'payments-agent' })) },
    });
  });
  await page.goto('/approvals');
  await expect(page.locator('.decided tbody tr').first()).toBeVisible();
  for (const width of [320, 360, 390, 480, 768, 844, 900, 960, 1024, 1160, 1280, 1920]) {
    await resize(page, width, 844);
    const faults = await page.evaluate(() => {
      const boxes = (cell: Element | null) => {
        if (!cell) return [];
        const walker = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
        const found: DOMRect[] = [];
        for (let node = walker.nextNode(); node; node = walker.nextNode()) {
          if (node.parentElement?.closest('.visually-hidden')) continue;
          const range = document.createRange();
          range.selectNodeContents(node);
          found.push(...range.getClientRects());
        }
        return found.filter((box) => box.width > 1);
      };
      return [...document.querySelectorAll('.queue tbody tr')].flatMap((row) => {
        // Without a wall, the names have the row up to the time.
        const walled = getComputedStyle(row.querySelector('.wall-less') ?? row).display === 'none';
        const wall = walled
          ? (row.querySelector('.cell-outcome')?.getBoundingClientRect().left ?? 0)
          : row.getBoundingClientRect().right;
        const over = [...row.querySelectorAll('.cell-left, .cell-owner, .cell-request')]
          .filter((cell) => boxes(cell).some((box) => box.right > wall + 1))
          .map((cell) => `over the wall: ${cell.textContent}`);
        const names = boxes(row.querySelector('.cell-request'));
        const beside = ['.cell-left', '.cell-owner', '.cell-expiry'];
        const covered = beside
          .flatMap((name) => boxes(row.querySelector(name)))
          .some((time) =>
            names.some(
              (name) =>
                name.right > time.left + 1 &&
                name.left < time.right - 1 &&
                name.bottom > time.top + 1 &&
                name.top < time.bottom - 1,
            ),
          );
        return covered ? [...over, `covered: ${row.textContent}`] : over;
      });
    });
    expect(faults, `${String(width)} px`).toEqual([]);
  }
});

test('says once, inside the dialog, that someone else decided', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  const said = await listen(page);
  await chooseAndAsk(page);
  const dialog = page.getByRole('dialog');
  await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
  await expect(dialog.getByRole('alert')).toContainText('other-reviewer approved this request.');
  await expect(dialog.getByText('other-reviewer approved this request.')).toHaveCount(1);
  expect((await said()).join(' ')).not.toContain('approved this request');
});

test('says once, inside the dialog, that the time is over', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  const said = await listen(page);
  await world(page, '/approval/expire-in', { name: 'pending', ms: 5000 });
  await chooseAndAsk(page);
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByRole('alert')).toContainText('can no longer decide', {
    timeout: 10_000,
  });
  await expect(dialog.getByRole('alert')).toContainText('expired');
  await expect(dialog.locator('[aria-live="polite"]').last()).toHaveText('');
  expect((await said()).join(' ')).not.toContain('time to decide is over');
});
