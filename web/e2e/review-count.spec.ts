import { call, expect, listen, movePointer, open, record, test, world } from './support.ts';

const link = 'nav[aria-label="Main"] a[href="/approvals"]';

test('shows the number of open reviews on every page and in the title', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  await expect(page.locator(link)).toHaveText('Reviews 4 open');
  await expect(page).toHaveTitle('(4) Reviews · Aegis');
  await page.goto(call('pending'));
  await expect(page.locator(link)).toHaveText('Reviews 4 open');
  await expect(page).toHaveTitle(/^\(4\) .+ · Aegis$/);
});

test('raises the number when a request arrives while someone is elsewhere', async ({ page }) => {
  await open(page, 'demo-lead', '/policies');
  await expect(page).toHaveTitle('(4) Policies · Aegis');
  const said = await listen(page);
  await world(page, '/approval/request', { name: 'late' });
  await expect(page).toHaveTitle('(5) Policies · Aegis', { timeout: 10_000 });
  await expect(page.locator(link)).toHaveText('Reviews 5 open');
  await expect.poll(said).toEqual(['A new request waits for a review. 5 open.']);

  // A decided review lowers it, and that is nothing to interrupt a person for.
  await world(page, '/approval/decide', { name: 'late', vote: 'reject' });
  await expect(page).toHaveTitle('(4) Policies · Aegis', { timeout: 10_000 });
  expect(await said()).toHaveLength(1);
});

test('does not interrupt people who cannot decide', async ({ page }) => {
  await open(page, 'demo-operator', '/policies');
  await expect(page.locator(link)).toHaveText('Reviews 4 open');
  const said = await listen(page);
  await world(page, '/approval/request', { name: 'late' });
  await expect(page.locator(link)).toHaveText('Reviews 5 open', { timeout: 10_000 });
  expect(await said()).toEqual([]);
});

test('takes an overdue review off the number without waiting for the server', async ({ page }) => {
  await open(page, 'demo-reviewer', call('pending'));
  await expect(page.locator(link)).toHaveText('Reviews 4 open');
  await world(page, '/approval/expire-in', { name: 'pending', ms: 100 });
  await expect(page.locator(link)).toHaveText('Reviews 3 open', { timeout: 10_000 });
});

test('admits that it does not know the number', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/policies');
  await expect(page).toHaveTitle('(4) Policies · Aegis');
  await page.route('**/api/v1/approvals?*', (route) => route.abort());
  await expect(page).toHaveTitle('(?) Policies · Aegis', { timeout: 10_000 });
  await expect(page.locator(link)).toHaveText('Reviews ?, number of open reviews not known');
  await page.unroute('**/api/v1/approvals?*');
  await expect(page).toHaveTitle('(4) Policies · Aegis', { timeout: 10_000 });
});

const events = 'nav[aria-label="Main"] a[href="/events"]';

test('says on every page that a call has an unknown effect', async ({ page }) => {
  await open(page, 'demo-operator', '/policies');
  await expect(page.locator(events)).toHaveAccessibleName('Events 1 with an unknown effect');
  // Where there is room, the sign says in a word what it counts.
  await expect(page.locator(events).getByText('unknown', { exact: true })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator(events).locator('.count')).toBeVisible();
  await expect(page.locator(events).getByText('unknown', { exact: true })).toBeHidden();
  // It goes when somebody settles the call.
  await world(page, '/call/settle', { name: 'unknown' });
  await expect(page.locator(events)).toHaveText('Events', { timeout: 15_000 });
});

test('does not pass off an unread number of unknown effects as none', async ({
  page,
  expected,
}) => {
  expected.refusals(503);
  await page.route('**/api/v1/calls?*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await open(page, 'demo-operator', '/events');
  await expect(page.locator(events)).toHaveText('Events ?, number of unknown effects not known');
  await expect(page.locator('.views a[href="/calls?state=unknown"]')).toContainText('?');
  await expect(page.locator('.feed tbody tr').first()).toBeVisible();
});

test('says that nobody knows the number while Aegis does not answer', async ({ page }) => {
  await page.route('**/api/v1/calls?*', () => undefined);
  await open(page, 'demo-operator', '/events');
  await expect(page.locator(events)).toHaveText('Events ?, number of unknown effects not known', {
    timeout: 8000,
  });
  await expect(page.locator('.pin')).toContainText('Unknown effects are not checked.');
});

test('does not keep an old none when the numbers cannot be read', async ({ page, expected }) => {
  // It waits for two rounds of questions, and ten seconds lie between them.
  test.slow();
  expected.refusals(503);
  await open(page, 'demo-operator', '/events');
  // Before the first answer it says "Events" too.
  await expect(page.locator(events)).toHaveText('Events 1 unknown with an unknown effect');
  await world(page, '/call/settle', { name: 'unknown' });
  await expect(page.locator(events)).toHaveText('Events', { timeout: 15_000 });
  for (const source of ['calls?*', 'approvals?*']) {
    await page.route(`**/api/v1/${source}`, (route) =>
      route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
    );
  }
  await expect(page.locator(events)).toHaveText('Events ?, number of unknown effects not known', {
    timeout: 15_000,
  });
  for (const state of ['unknown', 'pending']) {
    await expect(page.locator(`.views a[href="/calls?state=${state}"]`)).toContainText('?', {
      timeout: 10_000,
    });
  }
});

test('never counts its own timer as a person', async ({ page }) => {
  const sent = record(page);
  // A list of calls that ended has no timer of its own.
  await open(page, 'demo-operator', '/calls?state=denied');
  const asked = () => sent.filter((each) => each.path.startsWith('/approvals'));
  await expect.poll(() => asked().length, { timeout: 20_000 }).toBeGreaterThan(2);
  // Only the first question comes from opening the page.
  expect(asked().map((each) => each.path)).toEqual(asked().map(() => '/approvals?state=open'));
  expect(
    asked()
      .slice(1)
      .every((each) => each.background),
  ).toBe(true);
  // The number of unknown effects is asked for on every page too. The list is not.
  const own = sent.filter((each) => !each.path.startsWith('/approvals') && each.background);
  const count = '/calls?state=unknown&order=oldest&limit=100';
  expect([...new Set(own.map((each) => each.path))].filter((path) => path !== count)).toEqual([]);

  // Someone who works on the page uses the session, and the next poll says so once.
  const counted = () =>
    asked()
      .slice(1)
      .filter((each) => !each.background).length;
  await movePointer(page);
  await expect.poll(counted, { timeout: 10_000 }).toBe(1);
  await expect.poll(() => asked().at(-1)?.background, { timeout: 10_000 }).toBe(true);
});

for (const persona of ['demo-developer', 'demo-p1', 'demo-p2']) {
  test(`asks for no number as ${persona}, who cannot open the queue`, async ({ page }) => {
    const sent = record(page);
    await open(page, persona, '/events');
    await expect(page).toHaveTitle('Events · Aegis');
    await expect
      .poll(() => sent.filter((each) => each.background).length, { timeout: 10_000 })
      .toBeGreaterThan(1);
    expect(sent.filter((each) => each.path.startsWith('/approvals'))).toEqual([]);
    await expect(page.locator(link)).toHaveCount(0);
  });
}

test('moves an ended review out of the open ones at once', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  const waiting = page.getByRole('table', { name: 'Open reviews' });
  const ended = page.getByRole('table', { name: 'Decided and ended reviews' });
  const row = /INC-2048/;
  await expect(waiting.getByRole('row', { name: row })).toHaveCount(1);
  await expect(ended.getByRole('row', { name: row })).toHaveCount(0);
  await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
  await expect(ended.getByRole('row', { name: row })).toContainText('waiting for agent');
  await expect(waiting.getByRole('row', { name: row })).toHaveCount(0);
  await world(page, '/approval/use', { name: 'pending' });
  await expect(ended.getByRole('row', { name: row })).toContainText('ApprovedSucceeded', {
    timeout: 6000,
  });
  await expect(ended.getByRole('row', { name: row })).toHaveCount(1);
});

test('keeps the queue and the menu on one line of a narrow phone', async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 780 });
  await open(page, 'demo-reviewer', '/approvals');
  for (let i = 0; i < 8; i++) await world(page, '/approval/request', { name: `late-${String(i)}` });
  const queue = page.getByRole('banner').getByRole('link', { name: 'Reviews 12 open' });
  await expect(queue).toBeVisible({ timeout: 10_000 });
  const menu = page.getByRole('button', { name: 'Menu' });
  expect((await menu.boundingBox())?.y).toBe((await queue.boundingBox())?.y);
});

test('lines up the times in the queue whatever the names are', async ({ page }) => {
  await open(page, 'demo-reviewer', '/approvals');
  for (const width of [360, 768]) {
    await page.setViewportSize({ width, height: 900 });
    const starts = await page
      .locator('.open-queue tbody .cell-expiry')
      .evaluateAll((cells) => cells.map((cell) => Math.round(cell.getBoundingClientRect().left)));
    expect(starts).toHaveLength(4);
    expect(new Set(starts).size, `${String(width)} px`).toBe(1);
  }
});

test('shows that the number is not known when the first answer is late', async ({ page }) => {
  await open(page, 'demo-operator', '/policies');
  let release: () => void = () => undefined;
  const held = new Promise<void>((resolve) => (release = resolve));
  await page.route('**/api/v1/approvals?*', async (route) => {
    await held;
    await route.continue();
  });
  await page.reload();
  await expect(page).toHaveTitle('(?) Policies · Aegis', { timeout: 8000 });
  release();
  await expect(page).toHaveTitle('(4) Policies · Aegis');
});

test('keeps the keyboard on the tab when no review is left', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-reviewer', '/approvals');
  const queue = page.getByRole('banner').getByRole('link', { name: /^Reviews/ });
  await expect(queue).toHaveText('Reviews 4 open');
  await queue.focus();
  for (const name of ['pending', 'pending-soon', 'pending-own', 'pending-hostile']) {
    await world(page, '/approval/decide', { name, vote: 'reject' });
  }
  // The tab stays where it was and loses only its number.
  await expect(queue).toHaveText('Reviews', { timeout: 10_000 });
  await expect(queue).toBeFocused();
});
