import type { Page } from '@playwright/test';
import { brokenRows, call, expect, idOf, listen, open, record, test, world } from './support.ts';

test('answers who asked, for what, what was decided and what happened', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const row = page.getByRole('row').filter({ hasText: 'INC-1987' });
  await expect(row).toContainText('resolver-bot');
  await expect(row).toContainText('Effect unknown');
  await expect(row).toHaveCount(1);
  const denied = page.getByRole('row').filter({ hasText: idOf('call:denied').slice(-4) });
  await expect(denied).toContainText('Denied');
  await expect(denied).toContainText('A rule forbids it');
  await expect(denied).toContainText('Nothing sent');
});

for (const [place, size] of [
  ['beside the list', { width: 1280, height: 800 }],
  ['on a page of its own', { width: 390, height: 844 }],
] as const) {
  test(`keeps the filters and the place of the list with a call ${place}`, async ({ page }) => {
    await page.setViewportSize(size);
    await open(page, 'demo-operator', '/events');
    await page.getByRole('button', { name: 'Filter', exact: true }).click();
    await page.getByLabel('Agent', { exact: true }).selectOption('triage-bot');
    await page.getByLabel('Decision').focus();
    await page.getByLabel('Decision').selectOption('deny');
    await expect(page).toHaveURL('/events?agent=triage-bot&decision=deny');
    await expect(page.getByLabel('Decision')).toBeFocused();

    const links = page.getByRole('table').getByRole('link');
    await expect(links.first()).toBeVisible();
    const decisions = await page.locator('.feed tbody .cell-decision').allTextContents();
    expect(decisions.every((text) => text.startsWith('Denied'))).toBe(true);

    const target = links.nth(14);
    await target.scrollIntoViewIfNeeded();
    await page.mouse.wheel(0, 300);
    // The bars that stay in view may cover the row, and then a click would scroll.
    await target.hover();
    await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(100);
    const scroll = await page.evaluate(() => window.scrollY);
    const name = await target.textContent();
    await target.click();
    const beside = size.width >= 1000;
    const title = page.getByRole('heading', { name: /triage-bot tried to/ });
    await expect(title).toBeFocused();
    if (beside) {
      // The rows get taller beside a call, and the open one still stays in view.
      await expect(target).toHaveAttribute('aria-current', /./);
      await expect(target).toBeInViewport({ ratio: 1 });
    } else {
      expect(await page.evaluate(() => window.scrollY)).toBe(0);
      await expect(page.getByRole('table')).toHaveCount(0);
    }

    await page.getByRole('link', { name: 'Back to filtered events' }).click();
    await expect(page).toHaveURL('/events?agent=triage-bot&decision=deny');
    await expect(page.getByLabel('Agent', { exact: true })).toHaveValue('triage-bot');
    await expect(page.locator(':focus')).toHaveText(name ?? '');
    if (beside) await expect(target).toBeInViewport({ ratio: 1 });
    else await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(scroll);

    await page.reload();
    // What is active shows without opening anything.
    const active = page.getByRole('group', { name: 'Active filters' });
    await expect(active).toContainText('Decision: Denied');
    await page.getByRole('button', { name: 'Filter', exact: true }).click();
    await expect(page.getByLabel('Decision')).toHaveValue('deny');
  });
}

test('removes one filter at a time, and keeps the keyboard in place', async ({ page }) => {
  await open(page, 'demo-operator', '/events?agent=triage-bot&decision=deny&range=24h');
  const active = page.getByRole('group', { name: 'Active filters' });
  await expect(active.getByRole('button')).toHaveText([
    'Agent: triage-bot, remove',
    'Decision: Denied, remove',
    'Last 24 hours, remove',
    'Reset filters',
  ]);
  // The start of the last 24 hours lies on another day.
  await expect(page.getByText(/since \d{1,2} \w{3} \d{4}, \d\d:\d\d:\d\d UTC/)).toBeVisible();
  await active.getByRole('button', { name: 'Decision: Denied' }).click();
  await expect(page).toHaveURL('/events?agent=triage-bot&range=24h');
  await expect(page.getByRole('button', { name: 'Filter', exact: true })).toBeFocused();
  await active.getByRole('button', { name: 'Reset filters' }).click();
  await expect(page).toHaveURL('/events');
  await expect(active).toHaveCount(0);
});

test('shows more events than filters on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-operator', '/events');
  const whole = await page
    .locator('.feed tbody tr')
    .evaluateAll(
      (rows) => rows.filter((row) => row.getBoundingClientRect().bottom <= innerHeight).length,
    );
  expect(whole).toBeGreaterThanOrEqual(5);
});

test('shows how far each call got', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const row = (name: string) =>
    page.locator('.feed tbody tr[data-kind="call"]').filter({ hasText: name });
  await expect(row('INC-1987')).toContainText('Review: Approved');
  await expect(row('INC-1987').locator('.way')).toHaveAttribute('data-track', 'unconfirmed');
  await expect(row('INC-2048')).toContainText('Review required');
  await expect(row('INC-2048')).toContainText('Nothing sent yet');
  await expect(row('INC-2048').locator('.way')).toHaveAttribute('data-track', 'held');
  await expect(row('INC-1100')).toContainText('Succeeded');
  await expect(row('INC-1100').locator('.way')).toHaveAttribute('data-track', 'reached');
});

for (const width of [1024, 1280, 1440, 1920]) {
  test(`keeps every row in its columns while a call is open at ${String(width)} px`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await open(page, 'demo-operator', '/events');
    for (const name of ['unknown', 'denied', 'read']) {
      await page.goto('/events');
      await page.locator(`.feed a[href="${call(name)}"]`).click();
      await expect(page.locator('.call-view .passage')).toBeVisible();
      const { walls, cut } = await page.locator('.feed tbody').evaluate((rows) => {
        const boxes = [...rows.querySelectorAll('[data-kind="call"] .cell-outcome')];
        const right = (each: Element | null) => each?.getBoundingClientRect().right ?? 0;
        return {
          walls: [...new Set(boxes.map((box) => Math.round(box.getBoundingClientRect().left)))],
          // Text in a line has no width of its own to compare, only a place in its cell.
          cut: [
            ...[...rows.querySelectorAll('.journey')].filter(
              (each) => each.scrollWidth > each.clientWidth + 1,
            ),
            ...[...rows.querySelectorAll('.journey-end')].filter(
              (each) => right(each) > right(each.closest('td')) + 1,
            ),
          ].length,
        };
      });
      expect(walls).toHaveLength(1);
      expect(cut).toBe(0);
      // The wall of the rows goes on from the wall of the heading.
      const head = await page.locator('.feed thead .cell-outcome').boundingBox();
      expect(Math.abs((head?.x ?? 0) - (walls[0] ?? 0))).toBeLessThan(2);
      // Why a call failed is the longest text at the target.
      await expect(page.locator('.feed tbody')).toContainText('the target had another version');
      expect(await brokenRows(page)).toEqual({ broken: [], over: [] });
    }
  });

  test(`keeps a row under the pointer when its call opens and closes at ${String(width)} px`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await open(page, 'demo-operator', '/events');
    for (const name of ['denied', 'unknown']) {
      const row = page.locator('.feed tbody tr').filter({
        has: page.locator(`a[href="${call(name)}"]`),
      });
      const top = async () => (await row.boundingBox())?.y ?? Number.NaN;
      const before = await top();
      await row.getByRole('link').click();
      await expect(page.locator('.call-view .passage')).toBeVisible();
      // The pointer still rests on it, and an unknown effect keeps its color.
      if (name === 'unknown') {
        const plane = await row.locator('.cell-outcome').evaluate((cell) => {
          const value = (element: Element, token: string) =>
            getComputedStyle(element).getPropertyValue(token);
          return {
            shown: value(cell, '--plane'),
            amber: value(document.documentElement, '--unknown-hover'),
          };
        });
        expect(plane.shown).toBe(plane.amber);
      }
      expect(await row.evaluate((element) => element.matches(':hover'))).toBe(true);
      // It may move by less than a third of a row: to stay whole at the edge of the
      // window, or because a page that moves so little would only cut its first line.
      expect(Math.abs((await top()) - before)).toBeLessThan(13);
      const scrolled = await page.evaluate(() => window.scrollY);
      expect(scrolled === 0 || scrolled > 12).toBe(true);
      await expect(row).toBeInViewport({ ratio: 0.98 });
      await page.keyboard.press('Escape');
      await expect(page.locator('.call-view')).toHaveCount(0);
      expect(Math.abs((await top()) - before)).toBeLessThan(5);
      expect(await page.evaluate(() => window.scrollY)).toBe(0);
    }
  });
}

test('marks where the independent verification ends', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const mark = page.locator('.feed tbody tr[data-kind="mark"]');
  await expect(mark).toContainText('up to sequence 188');
  const below = await mark.locator('xpath=following-sibling::tr[1]/td[1]').textContent();
  const above = await mark.locator('xpath=preceding-sibling::tr[1]/td[1]').textContent();
  expect(Number(below)).toBeLessThanOrEqual(188);
  expect(Number(above)).toBeGreaterThan(188);
  await world(page, '/verification', { status: 'mismatch' });
  await page.reload();
  await expect(page.getByRole('table')).toBeVisible();
  await expect(mark).toHaveCount(0);
});

test('finds one call by its full ID', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  const field = page.getByLabel('Call ID');
  await field.fill('1042');
  await field.press('Enter');
  await expect(field).toHaveAttribute('aria-invalid', 'true');
  await expect(field).toHaveValue('1042');
  await field.fill(idOf('call:unknown'));
  await field.press('Enter');
  await expect(page.locator('.feed tbody tr')).toHaveCount(1);
});

test('separates no match from no events', async ({ page }) => {
  await open(page, 'demo-operator', '/events?agent=nobody');
  await expect(page.getByText('No events match these filters')).toBeVisible();
  await page.getByRole('button', { name: 'Reset filters' }).last().click();
  await expect(page.getByRole('table')).toBeVisible();
  await expect(page).toHaveURL('/events');
});

test('explains an empty installation', async ({ page }) => {
  await open(page, 'demo-empty', '/events');
  const empty = page.getByText('No request is recorded yet');
  await expect(empty).toBeVisible();
  // An agent whose request Aegis could not read has asked for something.
  await world(page, '/rejection', { code: 'malformed_json' });
  await expect(page.getByText('report-bot').first()).toBeVisible({ timeout: 10_000 });
  await expect(empty).toHaveCount(0);
});

test('adds new calls by itself, and holds them while paused', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const first = page.locator('.feed tbody tr').first();
  await world(page, '/events', { count: 1 });
  await expect(first).toContainText('INC-5001');

  await page.getByRole('button', { name: 'Pause updates' }).click();
  await world(page, '/events', { count: 3 });
  const show = page.getByRole('button', { name: 'Show 3 new events' });
  await expect(show).toBeVisible();
  await expect(first).toContainText('INC-5001');
  await show.click();
  await expect(first).toContainText('INC-5004');

  await world(page, '/events', { count: 1 });
  await expect(page.getByRole('button', { name: 'Show 1 new event' })).toBeVisible();
  await page.getByRole('button', { name: 'Resume updates' }).click();
  await expect(first).toContainText('INC-5005');
});

test('does not move rows while someone reads further down', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await page.mouse.move(600, 600);
  await page.mouse.wheel(0, 700);
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(300);
  const row = page.locator('.feed tbody tr').nth(12);
  const before = await row.textContent();
  await world(page, '/events', { count: 2 });
  await expect(page.getByRole('button', { name: 'Show 2 new events' })).toBeVisible();
  expect(await row.textContent()).toBe(before);
});

test('catches up with more events than one page holds', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await world(page, '/events', { count: 120 });
  await expect(page.locator('.feed tbody tr').first()).toContainText('INC-5120');
  await expect(page.getByRole('row').filter({ hasText: /INC-5\d\d\d/ })).toHaveCount(120);
});

test('freezes the rows with their age when the connection is lost', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/events');
  await page.route('**/api/v1/events*', (route) => route.abort());
  await expect(page.getByText('Connection lost. These rows are frozen.')).toBeVisible();
  await expect(page.getByText(/The last update came at \d\d:\d\d:\d\d UTC/)).toBeVisible();
  await expect(page.getByRole('row').filter({ hasText: 'INC-1987' })).toHaveCount(1);
  await expect(page.getByRole('banner')).toContainText('No connection');
  await page.unroute('**/api/v1/events*');
  await expect(page.getByText('Connection lost.')).toHaveCount(0);
});

for (const [status, reason, title, header] of [
  [400, 'invalid_request', 'Updates stopped', 'Connected'],
  [403, 'forbidden', 'Updates stopped', 'Connected'],
  [429, 'rate_limited', 'Updates stopped', 'Connected'],
  // Aegis itself said this, so the connection to it works.
  [503, 'storage_unavailable', 'Updates stopped', 'Aegis has a fault'],
  // Something between this page and Aegis said this.
  [502, null, 'Connection lost', 'No connection'],
] as const) {
  test(`says "${title}" when an update is answered with ${String(status)}`, async ({
    page,
    expected,
  }) => {
    expected.refusals(status);
    await open(page, 'demo-operator', '/events');
    await page.route('**/api/v1/events*', (route) => route.fulfill({ status, json: { reason } }));
    await expect(page.getByText(`${title}. These rows are frozen.`)).toBeVisible();
    await expect(page.getByRole('status')).toContainText([`${title}. The rows are frozen.`]);
    await expect(page.getByRole('banner')).toContainText(header);
    // Without its database Aegis stops the agents too, and otherwise it does not.
    const stopped = page.getByText('Without its database Aegis permits no new call.');
    await expect(stopped).toHaveCount(reason === 'storage_unavailable' ? 1 : 0);
    await page.unroute('**/api/v1/events*');
    await expect(page.getByText('These rows are frozen.')).toHaveCount(0);
  });
}

test('does not call a request malformed only because Aegis refused it', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await world(page, '/rejection', { code: 'agent_inactive' });
  await world(page, '/rejection', { code: 'added_later' });
  const row = page.getByRole('row').filter({ hasText: 'agent_inactive' });
  await expect(row).toContainText('Request refused before a decision. The agent is disabled.');
  // A code without words still shows.
  await expect(page.getByRole('row').filter({ hasText: 'added_later' })).toContainText(
    'Request refused before a decision',
  );
  await expect(page.getByRole('table')).not.toContainText(/malformed/i);
});

test('reports no failure to someone who left while older events were loading', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await page.route('**/api/v1/events?*before_seq=*', async (route) => {
    await new Promise((resolve) => setTimeout(resolve, 1500));
    await route.continue().catch(() => undefined);
  });
  await page.getByRole('button', { name: 'Older events' }).click();
  await expect(page.getByRole('button', { name: 'Loading older events' })).toBeVisible();
  await page.getByRole('link', { name: 'Health' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Health' })).toBeVisible();
  await page.getByRole('link', { name: /^Events/ }).click();
  await expect(page.getByRole('button', { name: 'Older events' })).toBeEnabled();
  await expect(page.getByText('Older events could not be loaded')).toHaveCount(0);
});

test('never shows a failed read as zero events', async ({ page, expected }) => {
  expected.lostRequests();
  await page.route('**/api/v1/events*', (route) => route.abort());
  await open(page, 'demo-operator', '/events');
  await expect(page.getByText('Aegis did not answer')).toBeVisible();
  await expect(page.getByText(/0 calls|No agent has asked|No events match/)).toHaveCount(0);
  await page.unroute('**/api/v1/events*');
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('table')).toBeVisible();
});

test('loads older events down to the first one', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const older = page.getByRole('button', { name: 'Older events' });
  for (let count = 0; count < 5 && (await older.isVisible()); count += 1) {
    const rows = await page.locator('.feed tbody tr').count();
    await older.click();
    await expect.poll(() => page.locator('.feed tbody tr').count()).toBeGreaterThan(rows);
  }
  await expect(page.getByText('These are the oldest events that match.')).toBeVisible();
  const sequences = await page.locator('.feed tbody .cell-seq').allTextContents();
  const numbers = sequences.map(Number);
  expect(numbers).toEqual([...numbers].sort((a, b) => b - a));
  expect(new Set(numbers).size).toBe(numbers.length);
});

test('says of a settled change whether it happened', async ({ page }) => {
  await open(page, 'demo-analyst', `/events?call_id=${idOf('call:reconciled-none')}`);
  const outcome = page.locator('.feed tbody .cell-outcome');
  // The rows of the whole list may stand there until the filtered ones arrive.
  await expect(outcome).toHaveCount(1);
  await expect(outcome).toContainText(/Did not happen\s*,? by receipt/);
  await expect(outcome.locator('.glyph')).toHaveAttribute('data-form', 'undone');
  await page.goto(`/events?call_id=${idOf('call:reconciled')}`);
  await expect(outcome).toHaveCount(1);
  await expect(outcome).toContainText(/^Happened\s*,? by receipt/);
  await expect(outcome.locator('.glyph')).toHaveAttribute('data-form', 'done');
});

test('says that a filtered outcome may be old', async ({ page }) => {
  await open(page, 'demo-operator', '/events?decision=require_approval');
  await expect(page.getByText('its outcome may have changed')).toBeVisible();
  await expect(page.getByText(/^as of seq \d+$/).first()).toBeVisible();
  // INC-1987 is unknown now, which the event with its decision cannot say.
  const row = page.getByRole('row').filter({ hasText: 'INC-1987' });
  await expect(row).toContainText('Later events may be hidden');
  await expect(row).not.toContainText(/Nothing sent yet|No answer yet/);
  await page.goto(call('unknown'));
  await expect(page.getByText('Effect unknown. Do not retry.').first()).toBeVisible();
});

/** Makes the newest pages of the feed hold nothing that a filter could match. */
async function openQuietFeed(page: Page, filter: string) {
  await open(page, 'demo-operator', '/events');
  await world(page, '/events', { count: 60 });
  await world(page, '/feed/window', { size: 25 });
  await page.goto(`/events?${filter}`);
  await expect(page.getByText('Nothing matched so far in the newest events')).toBeVisible();
}

test('offers older events when the newest ones hold no match', async ({ page }) => {
  await openQuietFeed(page, 'decision=require_approval');
  await expect(page.getByText(/No events match|No agent has asked|oldest events/)).toHaveCount(0);
  const said = await listen(page);
  const asked = record(page);
  const search = page.getByRole('button', { name: 'Search older events' });
  await search.focus();
  await page.keyboard.press('Enter');
  await expect
    .poll(said)
    .toEqual([expect.stringMatching(/^The search found nothing down to sequence \d+\.$/)]);
  // The button keeps the focus, so the search goes on with the same key.
  await expect(search).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.locator('.feed tbody tr').first()).toBeVisible();

  const more = page.getByRole('button', { name: 'Older events' });
  await expect(more).toBeFocused();
  for (let count = 0; count < 12 && (await more.isVisible()); count += 1) {
    const before = asked.filter((each) => each.path.includes('before_seq=')).length;
    await page.keyboard.press('Enter');
    await expect
      .poll(() => asked.filter((each) => each.path.includes('before_seq=')).length)
      .toBeGreaterThan(before);
    await expect(page.getByRole('button', { name: 'Loading older events' })).toHaveCount(0);
  }
  await expect(page.getByText('These are the oldest events that match.')).toBeVisible();
  await expect(page.locator('.feed-end')).toBeFocused();

  // Each page starts right before the last one, and none is a poll.
  const older = asked.filter((each) => each.path.includes('before_seq='));
  const cursors = older.map((each) => Number(/before_seq=(\d+)/.exec(each.path)?.[1]));
  expect(cursors).toEqual([...new Set(cursors)].sort((a, b) => b - a));
  expect(older.some((each) => each.background)).toBe(false);
  // Polling goes on from the newest event, not from an older page.
  const start = asked.filter((each) => each.path.includes('after_seq=')).length;
  await expect
    .poll(() => asked.filter((each) => each.path.includes('after_seq=')).length)
    .toBeGreaterThan(start);
  const polls = asked.filter((each) => each.path.includes('after_seq='));
  expect(new Set(polls.map((each) => each.path)).size).toBe(1);
});

test('claims no failed search when a poll brings the first match', async ({ page }) => {
  await openQuietFeed(page, 'decision=require_approval');
  const said = await listen(page);
  await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
  await expect(page.locator('.feed tbody tr').first()).toContainText('INC-2048');
  expect((await said()).filter((text) => /nothing|no match/i.test(text))).toEqual([]);
});

test('says "no match" only after everything was searched', async ({ page }) => {
  await openQuietFeed(page, 'tool=nothing.here');
  const search = page.getByRole('button', { name: 'Search older events' });
  const progress = page.getByText(/^Aegis looked at every event from sequence \d+ on\./);
  for (let count = 0; count < 20 && (await search.isVisible()); count += 1) {
    await expect(page.getByText('No events match these filters')).toHaveCount(0);
    const before = (await progress.textContent()) ?? '';
    await search.click();
    await expect(page.getByText(before, { exact: true })).toHaveCount(0);
  }
  const none = page.locator('.notice').filter({ hasText: 'No events match these filters' });
  await expect(none).toBeVisible();
  await expect(none).toBeFocused();
});

test('catches up through many events that do not match', async ({ page }) => {
  await openQuietFeed(page, 'decision=require_approval');
  await world(page, '/events', { count: 120 });
  await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
  await expect(page.locator('.feed tbody tr').first()).toContainText('INC-2048');
});

test('claims no recovery when a new filter fails as well', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  const said = await listen(page);
  await page.route('**/api/v1/events?*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await expect(page.getByText('Updates stopped. These rows are frozen.')).toBeVisible();
  await page.getByLabel('Decision').selectOption('deny');
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible();
  expect((await said()).join(' ')).not.toContain('Updates work again');
});

test('leads the keyboard to the first new row', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Pause updates' }).click();
  await world(page, '/events', { count: 2 });
  const show = page.getByRole('button', { name: 'Show 2 new events' });
  await show.focus();
  await page.keyboard.press('Enter');
  await expect(show).toHaveCount(0);
  await expect(page.locator('.feed tbody tr').first().getByRole('link')).toBeFocused();
});

test('does not say that nothing is newer while nobody can know it', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Pause updates' }).click();
  const label = page.locator('.feed-paused');
  await expect(label).toHaveText('Paused. Nothing newer so far.');
  await page.route('**/api/v1/events?*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await expect(label).toHaveText('Paused. Newer events are not checked.');
  await page.unroute('**/api/v1/events?*');
  await world(page, '/events', { count: 3 });
  await expect(label).toHaveText('Paused. 3 newer events wait.');
  await page.route('**/api/v1/events?*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await expect(label).toHaveText('Paused. At least 3 newer events wait.');
});

test('says once whether updates are paused', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Pause updates' }).click();
  // The name says what a press does, so a pressed state would say the opposite.
  const resume = page.getByRole('button', { name: 'Resume updates' });
  await expect(resume).toBeVisible();
  await expect(resume).not.toHaveAttribute('aria-pressed');
  // The rows look as before, so the title says that they stand still.
  const title = page.locator('.page-note');
  await expect(title).toContainText('Paused. Nothing newer so far.');
  await world(page, '/events', { count: 2 });
  await expect(title).toContainText('Paused. 2 newer events wait.');
  await resume.click();
  await expect(title).not.toContainText('Paused');
});

test('denies no request while the first one waits', async ({ page }) => {
  await open(page, 'demo-empty', '/events');
  await expect(page.getByText('No request is recorded yet')).toBeVisible();
  await page.getByRole('button', { name: 'Pause updates' }).click();
  await world(page, '/events', { count: 1 });
  await expect(page.getByRole('button', { name: 'Show 1 new event' })).toBeVisible();
  await expect(page.getByText('No request is recorded yet')).toHaveCount(0);
});

test('says that the filter does not know every agent and tool', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-p2', '/events');
  for (const list of ['agents', 'integrations']) {
    await page.route(`**/api/v1/${list}`, (route) =>
      route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
    );
  }
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  const filter = page.getByRole('search');
  await expect(filter).toContainText(
    'could not list every agent and tool, so a choice may be missing',
  );
  await page.unroute('**/api/v1/agents');
  await page.unroute('**/api/v1/integrations');
  await filter.getByRole('button', { name: 'Try again' }).click();
  await expect(filter).not.toContainText('could not list');
  await expect(page.locator('body')).not.toBeFocused();
});

test('says that the choices of the filter may be old', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-p2', '/agents');
  await expect(page.getByText('retired-bot')).toBeVisible();
  await page.route('**/api/v1/agents', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await page.getByRole('link', { name: 'Events' }).click();
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  const filter = page.getByRole('search');
  await expect(filter.getByLabel('Agent')).toContainText('retired-bot');
  await expect(filter).toContainText('could not list every agent, so a choice may be missing');
});

test('leads to a search that it cannot use', async ({ page }) => {
  await open(page, 'demo-operator', '/events?range=custom');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByLabel('Call ID').fill('a93c');
  await page.getByRole('button', { name: 'Find' }).click();
  await expect(page.getByLabel('Call ID')).toBeFocused();
  await expect(page.getByLabel('Call ID')).toHaveAccessibleDescription(/^Enter the full call ID/);
  await page.getByLabel('From, UTC').fill('2026-12-23T12:00');
  await page.getByLabel('To, UTC').fill('2026-12-23T11:00');
  await page.getByRole('button', { name: 'Apply times' }).click();
  await expect(page.getByLabel('To, UTC')).toBeFocused();
});

test('keeps every outcome beside its icon on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 844 });
  await open(page, 'demo-operator', '/events');
  await expect(page.getByText('Failed, nothing changed').first()).toBeVisible();
  for (const width of [320, 360, 390]) {
    await page.setViewportSize({ width, height: 844 });
    const apart = await page.locator('.cell-outcome .journey').evaluateAll((all) =>
      all.flatMap((row) => {
        const icon = row.querySelector('.glyph')?.getBoundingClientRect();
        const words = row.querySelector('.journey-end');
        const box = words?.getBoundingClientRect();
        if (!icon || !box || (box.left >= icon.right && box.top < icon.bottom)) return [];
        return [words?.textContent];
      }),
    );
    expect(apart, `${String(width)} px`).toEqual([]);
  }
});

test('breaks no word of a decision on a phone', async ({ page }) => {
  for (const width of [320, 360, 390]) {
    await page.setViewportSize({ width, height: 844 });
    if (width === 320) await open(page, 'demo-operator', '/events');
    const words = page.locator('.feed .decision');
    await expect(words.first()).toBeVisible();
    const lines = await words.evaluateAll((all) =>
      all.map((element) => {
        const range = document.createRange();
        // The last text is the word. What stands before it is only read out.
        range.selectNodeContents(element.lastChild ?? element);
        return new Set([...range.getClientRects()].map((box) => Math.round(box.top))).size;
      }),
    );
    expect(lines.length).toBeGreaterThan(5);
    expect(lines, `${String(width)} px`).toEqual(lines.map(() => 1));
    // The words beside it may take two lines, but no word breaks in two, and nothing
    // of the inside runs over the wall.
    const { broken, over } = await brokenRows(page);
    expect(broken, `${String(width)} px`).toEqual([]);
    expect(over, `${String(width)} px`).toEqual([]);
  }
});
