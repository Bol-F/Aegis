import type { Page } from '@playwright/test';
import {
  agent,
  call,
  comeBack,
  expect,
  idOf,
  listen,
  open,
  openFromList,
  test,
} from './support.ts';

// A call that is open beside its list, and what the frame around both does.

const panel = (page: Page) => page.getByRole('region', { name: 'Open call' });
const scrolled = (page: Page) => page.evaluate(() => window.scrollY);

test('leads from call to call, and starts each one at its title', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await openFromList(page, 'denied');
  await expect(panel(page).locator('.passage')).toBeVisible();
  const said = await listen(page);
  const next = page.getByRole('button', { name: 'Next call' });
  await next.click();
  await expect(page).toHaveURL(call('pending'));
  await expect(panel(page).locator('.passage')).toBeVisible();
  await expect(next).toBeFocused();
  await expect
    .poll(said)
    .toEqual([expect.stringContaining(`${idOf('call:pending').slice(-4)} is open.`)]);

  // Someone who read the last one to its end sees the verdict of the next one.
  const down = () => panel(page).evaluate((view) => view.scrollTop);
  await panel(page).evaluate((view) => {
    view.scrollTo(0, view.scrollHeight);
  });
  expect(await down()).toBeGreaterThan(100);
  await page.getByRole('button', { name: 'Previous call' }).click();
  await expect(page).toHaveURL(call('denied'));
  await expect(panel(page).getByRole('heading', { name: /INC-1042/ })).toBeVisible();
  expect(await down()).toBe(0);

  // The calls took each other's place, so one step leads back to the list.
  await page.goBack();
  await expect(page).toHaveURL('/events');
  await expect(panel(page)).toHaveCount(0);
});

test('gives an open call the whole page, from its title on', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 620 });
  await open(page, 'demo-operator', '/events');
  await page.locator(`.feed a[href="${call('unknown')}"]`).scrollIntoViewIfNeeded();
  await openFromList(page, 'unknown');
  await expect.poll(() => scrolled(page)).toBeGreaterThan(0);
  const said = await listen(page);
  await page.getByRole('button', { name: 'Open as a whole page' }).click();
  await expect(panel(page)).toHaveCount(0);
  await expect(page.getByRole('table')).toHaveCount(0);
  await expect(page.getByRole('heading', { level: 1, name: /INC-1987/ })).toBeFocused();
  expect(await scrolled(page)).toBe(0);
  // Nothing was old, so nothing is current again.
  expect((await said()).join(' ')).not.toContain('current again');
  await page.getByRole('link', { name: 'Back to events' }).click();
  await expect(page).toHaveURL('/events');
  await expect(page.getByRole('table')).toBeVisible();
});

test('keeps what someone typed about an open call', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await openFromList(page, 'unknown');
  await panel(page).getByRole('radio', { name: 'It happened' }).check();
  const receipt = page.getByLabel('Receipt reference');
  await receipt.fill('rcpt-half');
  // Escape closes the call, but never a form that someone fills in.
  await receipt.press('Escape');
  await expect(receipt).toHaveValue('rcpt-half');
  for (const width of [800, 1280]) {
    await page.setViewportSize({ width, height: 800 });
    await expect(panel(page)).toHaveCount(width === 800 ? 0 : 1);
    await expect(receipt).toHaveValue('rcpt-half');
    await expect(page.getByRole('radio', { name: 'It happened' })).toBeChecked();
  }
});

test('stops asking about a call once its outcome is recorded', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const line = page.locator('.pin');
  await expect(line).toContainText('Did resolver-bot close INC-1987?');
  await expect(line).toContainText('Do not retry.');
  await line.getByRole('link', { name: 'Open the call' }).click();
  await expect(page).toHaveURL(call('unknown'));
  await expect(line).toContainText('Shown on the right');
  const form = panel(page);
  await form.getByRole('radio', { name: 'It happened' }).check();
  await form.getByLabel('Receipt reference').fill('rcpt-synthetic-1');
  await form.getByRole('button', { name: 'Continue' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Record that it happened' }).click();
  // The form is gone. The title of the call answers, not that of the list.
  await expect(form.getByRole('heading', { name: /Happened, by receipt/ })).toBeFocused();
  await expect(line).toHaveCount(0, { timeout: 3000 });
  await expect(page.getByRole('link', { name: /^Events/ })).toHaveText('Events');
  await expect(page.getByRole('link', { name: /^Effect unknown/ })).toHaveText('Effect unknown');
});

test('says that the unknown effects could not be checked', async ({ page, expected }) => {
  expected.refusals(503);
  await page.route('**/api/v1/calls?*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await open(page, 'demo-developer', '/events');
  const line = page.locator('.pin');
  await expect(line).toContainText('Unknown effects are not checked.');
  await page.unroute('**/api/v1/calls?*');
  // This person owns no agent with an unknown effect, so now nothing is to say.
  await expect(line).toHaveCount(0, { timeout: 15_000 });
});

test('says an unknown effect that came with a late first answer', async ({ page, expected }) => {
  expected.refusals(503);
  await page.route('**/api/v1/calls?*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await open(page, 'demo-operator', '/policies');
  await expect(page.getByRole('link', { name: /^Events/ })).toContainText('?');
  const said = await listen(page);
  // The events page says in words that nobody checks, and says it aloud.
  await page.getByRole('link', { name: /^Events/ }).click();
  await expect.poll(said).toContain('Unknown effects are not checked.');
  await page.unroute('**/api/v1/calls?*');
  await expect(page.locator('.pin')).toContainText('INC-1987', { timeout: 15_000 });
  await expect.poll(said).toContain('A call has an unknown effect. Do not retry it.');
});

test('says that the last answer about an unknown effect is old', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-operator', '/events');
  const line = page.locator('.pin');
  await expect(line).toContainText(/^Effect unknown\. Do not retry\..*without an answer\./);
  await page.route('**/api/v1/calls?*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await expect(line).toContainText('This may be old.', { timeout: 15_000 });
  await expect(line).toContainText('Do not retry.');
  // The number stays, because an unknown effect does not go away by itself.
  const view = page.locator('.views a[href="/calls?state=unknown"]');
  await expect(view).toHaveText('Effect unknown 1? when last checked');
  await expect(view).toHaveAttribute('data-alarm', 'true');
  const badge = page.getByRole('link', { name: /^Events/ }).locator('.count');
  await expect(badge).toHaveText('1? unknown with an unknown effect when last checked');
  await expect(badge).toHaveAttribute('data-alarm', 'true');
});

test('does not take a history that was read in part for one without unknown effects', async ({
  page,
}) => {
  await page.route('**/api/v1/calls?state=unknown*', async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as object;
    await route.fulfill({ response, json: { ...body, items: [], has_more: true } });
  });
  await open(page, 'demo-developer', '/events');
  await expect(page.locator('.pin')).toContainText('only the oldest part of a long history');
  await expect(page.getByRole('link', { name: /^Events/ })).toContainText('?');
});

test('counts the waiting calls also for people without the reviews', async ({ page }) => {
  await page.route('**/api/v1/calls?state=pending*', async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as object;
    const calls = await page.request.get('/api/v1/calls?state=denied&limit=2');
    const { items } = (await calls.json()) as { items: { state: string }[] };
    const waiting = items.map((each) => ({ ...each, state: 'pending' }));
    await route.fulfill({ response, json: { ...body, items: waiting, has_more: false } });
  });
  await open(page, 'demo-developer', '/calls?state=pending');
  await expect(page.locator('.feed-count')).toContainText('2 calls');
  await expect(page.getByRole('link', { name: 'Waiting for a reviewer' })).toContainText('2');
});

test('counts several unknown effects, and leads to all of them', async ({ page }) => {
  await page.route('**/api/v1/calls?state=unknown*', async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { items: { call_id: string }[] };
    const [first] = body.items;
    const items = ['unknown', 'read', 'abandoned'].map((name) => ({
      ...first,
      call_id: idOf(`call:${name}`),
    }));
    await route.fulfill({ response, json: { ...body, items, has_more: true } });
  });
  await open(page, 'demo-operator', '/events');
  const line = page.locator('.pin');
  await expect(line).toContainText('3+ calls have an unknown effect.');
  await expect(page.getByRole('link', { name: /^Effect unknown/ })).toHaveText('Effect unknown 3+');
  await line.getByRole('link', { name: 'Show these calls' }).click();
  await expect(page).toHaveURL('/calls?state=unknown');
});

test('says a new unknown effect wherever someone is', async ({ page }) => {
  let hidden = true;
  await page.route('**/api/v1/calls?state=unknown*', async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { items: unknown[] };
    await route.fulfill({ response, json: hidden ? { ...body, items: [] } : body });
  });
  const answered = page.waitForResponse('**/api/v1/calls?state=unknown*');
  await open(page, 'demo-operator', '/policies');
  // What the first answer brings is not new.
  await answered;
  await expect(page.getByRole('link', { name: /^Events/ })).toHaveText('Events');
  const said = await listen(page);
  hidden = false;
  await expect
    .poll(said, { timeout: 15_000 })
    .toEqual(['A call has an unknown effect. Do not retry it.']);
});

test('marks the list that is open, and counts what waits in the others', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const views = page.getByRole('navigation', { name: 'Lists of calls' });
  await expect(views.getByRole('link')).toHaveText([
    'All events',
    'Effect unknown 1',
    'Waiting for a reviewer 4',
    'Denied',
  ]);
  for (const [name, address] of [
    ['Effect unknown', '/calls?state=unknown'],
    ['Waiting for a reviewer', '/calls?state=pending'],
    ['Denied', '/events?decision=deny'],
    ['All events', '/events'],
  ] as const) {
    await views.getByRole('link', { name }).click();
    await expect(page).toHaveURL(address);
    await expect(views.locator('[aria-current="page"]')).toHaveText(new RegExp(`^${name}`));
  }
  // A filter narrows a list and does not make it another one.
  for (const [address, name] of [
    ['/events?agent=triage-bot', 'All events'],
    ['/events?agent=triage-bot&decision=deny', 'Denied'],
  ] as const) {
    await page.goto(address);
    await expect(views.locator('[aria-current]')).toHaveText([name]);
    await expect(views.locator('[aria-current]')).toHaveAttribute('aria-current', 'true');
  }
});

for (const width of [1024, 1280, 1440, 1920]) {
  test(`keeps an unknown effect in view beside another call at ${String(width)} px`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await open(page, 'demo-operator', '/events');
    await page.locator(`.feed a[href="${call('closed')}"]`).scrollIntoViewIfNeeded();
    await openFromList(page, 'closed');
    await page.evaluate(() => {
      window.scrollTo(0, 600);
    });
    const line = page.locator('.pin');
    await expect(line).toBeInViewport({ ratio: 1 });
    await expect(line.getByRole('link', { name: 'Open the call' })).toBeInViewport({ ratio: 1 });
    // The names of the two sides stand right below it, and it covers none of them.
    const { free, seen } = await page.evaluate(() => {
      const below = document.querySelector('.pin')?.getBoundingClientRect().bottom ?? 0;
      const names = [
        ...document.querySelectorAll('.feed thead :is(.cell-decision, .cell-outcome)'),
      ];
      return {
        free: names.map((name) => Math.round(name.getBoundingClientRect().top - below)),
        seen: names.map((name) => {
          const box = name.getBoundingClientRect();
          return document.elementFromPoint(box.left + 30, box.top + box.height / 2) === name;
        }),
      };
    });
    expect(free.every((gap) => gap >= -1 && gap <= 1)).toBe(true);
    expect(seen).toEqual([true, true]);
  });
}

test('names the two sides on a phone, and leads to the call from the whole line', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-operator', '/events');
  const head = page.locator('.feed thead');
  await expect(head.getByText('Inside Aegis')).toBeInViewport({ ratio: 1 });
  await expect(head.getByText('At the target')).toBeInViewport({ ratio: 1 });
  await page.locator('.pin').click({ position: { x: 300, y: 20 } });
  await expect(page).toHaveURL(call('unknown'));
});

test('gives one decision one sign, in the row and above the call', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const sign = (part: string) =>
    page
      .locator(part)
      .first()
      .evaluate((icon) => ({
        drawing: icon.querySelector('path')?.getAttribute('d'),
        color: getComputedStyle(icon).color,
      }));
  for (const name of ['denied', 'pending']) {
    await openFromList(page, name);
    expect(await sign('.verdict > svg')).toEqual(
      await sign('.feed tr[data-open="true"] .decision > svg'),
    );
    await page.keyboard.press('Escape');
    await expect(panel(page)).toHaveCount(0);
  }
});

test('leaves the keyboard with a filter that closes the open call', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await openFromList(page, 'denied');
  const decision = page.getByRole('search').getByLabel('Decision');
  await decision.focus();
  await decision.selectOption('allow');
  await expect(page).toHaveURL('/events?decision=allow');
  await expect(panel(page)).toHaveCount(0);
  await expect(decision).toBeFocused();
});

test('says of the list what is old, and of the call what is not', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-operator', '/calls?state=unknown');
  const said = await listen(page);
  await openFromList(page, 'unknown');
  await expect(panel(page).locator('.passage')).toBeVisible();
  expect(await said()).toEqual([]);
  await page.route('**/api/v1/calls?*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  const notices = page.locator('.notice');
  await expect(notices.getByText(/This list is not current/)).toBeVisible({ timeout: 10_000 });
  await expect(notices.getByText(/This (page|call) is not current/)).toHaveCount(0);
  await page.unroute('**/api/v1/calls?*');
  await expect
    .poll(async () => (await said()).join(' '), { timeout: 15_000 })
    .toContain('This list is current again.');
  expect((await said()).join(' ')).not.toContain('This page');

  // And the other way round.
  await page.route('**/api/v1/calls/*', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  await expect(notices.getByText(/This call is not current/)).toBeVisible({ timeout: 10_000 });
  await expect(notices.getByText(/This (page|list) is not current/)).toHaveCount(0);
});

test('gives the next person nothing of the list that the last one had open', async ({ page }) => {
  await open(page, 'demo-operator', '/events?agent=triage-bot');
  await openFromList(page, 'denied');
  await page.getByRole('button', { name: 'Sign out' }).click();
  await page.getByLabel('Reader token').fill('demo-analyst');
  await page.getByRole('button', { name: 'Sign in with the token' }).click();
  await expect(page.locator('.passage')).toBeVisible();
  await expect(panel(page)).toHaveCount(0);
  await expect(page.locator('a[href*="agent="]')).toHaveCount(0);
  await expect(page.locator('.page-back')).toHaveText('Back to events');
  expect(await page.evaluate(() => JSON.stringify(history.state))).not.toContain('triage-bot');
});

test('keeps the list of the last person closed after the page was loaded again', async ({
  page,
  expected,
}) => {
  expected.refusals(401);
  await open(page, 'demo-operator', '/events?agent=triage-bot');
  await openFromList(page, 'denied');
  // The same person gets it back.
  await page.reload();
  await expect(panel(page)).toBeVisible();
  await expect(page.locator('.page-back, .call-bar a').first()).toHaveAttribute(
    'href',
    '/events?agent=triage-bot',
  );
  await page.getByRole('link', { name: 'Policies' }).click();
  await expect(page.getByRole('heading', { name: 'Policies', level: 1 })).toBeVisible();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await page.reload();
  await page.getByLabel('Reader token').fill('demo-analyst');
  await page.getByRole('button', { name: 'Sign in with the token' }).click();
  await expect(page.getByRole('heading', { name: 'Policies', level: 1 })).toBeVisible();
  await page.goBack();
  await expect(page.locator('.passage')).toBeVisible();
  await expect(panel(page)).toHaveCount(0);
  await page.reload();
  await expect(page.locator('.passage')).toBeVisible();
  await expect(panel(page)).toHaveCount(0);
  await expect(page.locator('a[href*="agent="]')).toHaveCount(0);
});

test('keeps the keyboard when the window has no more room for the list', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await open(page, 'demo-operator', '/events');
  await openFromList(page, 'pending');
  await panel(page).getByRole('button', { name: 'Next call' }).press('Enter');
  await page.setViewportSize({ width: 900, height: 800 });
  await expect(panel(page)).toHaveCount(0);
  await expect(page.locator('h1')).toBeFocused();
  // Whoever had no focus gets none.
  await page.setViewportSize({ width: 1280, height: 800 });
  await expect(panel(page)).toBeVisible();
  await page.evaluate(() => {
    (document.activeElement as HTMLElement).blur();
  });
  await page.setViewportSize({ width: 900, height: 800 });
  await expect(panel(page)).toHaveCount(0);
  await expect(page.locator('body')).toBeFocused();
});

test('offers a reviewer no way back to a list of an operator', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await openFromList(page, 'pending');
  await page.context().request.post('/api/v1/session', {
    headers: { Origin: new URL(page.url()).origin },
    data: { reader_token: 'demo-reviewer' },
  });
  await comeBack(page);
  await expect(page.locator('.account-name')).toContainText('demo-reviewer');
  await expect(page.locator('.page-back')).toHaveText('Back to reviews');
});

test('keeps the frame in its place while a dialog is open', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 620 });
  await open(page, 'demo-operator', '/events');
  await page.locator(`.feed a[href="${call('unknown')}"]`).scrollIntoViewIfNeeded();
  await openFromList(page, 'unknown');
  await panel(page).getByRole('radio', { name: 'It happened' }).check();
  await panel(page).getByLabel('Receipt reference').fill('rcpt-synthetic-1');
  await expect.poll(() => scrolled(page)).toBeGreaterThan(0);
  const places = () =>
    page.evaluate(() =>
      ['.rail', '.page-head', '.call-view'].map((part) => {
        const box = document.querySelector(part)?.getBoundingClientRect();
        return [part, box?.top, box?.left, box?.width];
      }),
    );
  const before = await places();
  await panel(page).getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  expect(await places()).toEqual(before);
});

test('closes the menu of a phone when the keyboard goes on to the page', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-operator', '/events');
  const menu = page.getByRole('button', { name: 'Menu' });
  await menu.click();
  await page.getByRole('button', { name: 'Sign out' }).focus();
  await page.keyboard.press('Tab');
  await expect(menu).toHaveAttribute('aria-expanded', 'false');
  await expect(page.locator('main :focus')).toHaveCount(1);
});

test('covers no title with the buttons beside it', async ({ page }) => {
  await open(page, 'demo-operator', agent('triage-bot'));
  await expect(page.getByRole('button', { name: 'Disable agent' })).toBeVisible();
  for (const width of [900, 960, 1024, 1100]) {
    await page.setViewportSize({ width, height: 800 });
    const free = await page.evaluate(() => {
      const range = document.createRange();
      range.selectNodeContents(document.querySelector('.page-heading') ?? document.body);
      const title = range.getBoundingClientRect();
      const lines = new Set([...range.getClientRects()].map((box) => Math.round(box.top))).size;
      const actions = document.querySelector('.page-actions')?.getBoundingClientRect();
      return actions && lines === 1 && (title.right <= actions.left || title.bottom <= actions.top);
    });
    expect(free, `${String(width)} px`).toBe(true);
  }
});

test('lets nothing float over the rows in a low window', async ({ page }) => {
  for (const [width, height] of [
    [910, 430],
    [1280, 430],
    [812, 375],
    [720, 450],
    [390, 300],
  ] as const) {
    await page.setViewportSize({ width, height });
    if (width === 910) await open(page, 'demo-operator', '/events');
    await page.evaluate(() => {
      window.scrollTo(0, 700);
    });
    const inside = await page.evaluate(() =>
      [
        '.feed thead',
        '.feed thead th',
        '.page-head',
        '.status',
        '.pin',
        '.list-bar .page-actions',
      ].filter((part) => {
        const box = document.querySelector(part)?.getBoundingClientRect();
        return box !== undefined && box.height > 1 && box.bottom > 0;
      }),
    );
    expect(inside, `${String(width)} by ${String(height)}`).toEqual([]);
  }
});

test('keeps the words of a busy button readable under the pointer', async ({ page }) => {
  await open(page, 'demo-operator', call('unknown'));
  await page.route('**/reconcile', () => undefined);
  await page.getByRole('radio', { name: 'It happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-synthetic-1');
  await page.getByRole('button', { name: 'Continue' }).click();
  const button = page.getByRole('dialog').locator('.button[data-tone="primary"]');
  await button.click();
  await expect(button).toHaveAttribute('aria-busy', 'true');
  await button.hover({ force: true });
  await expect(button).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  const { words, ground } = await button.evaluate((element) => ({
    words: getComputedStyle(element).color,
    ground: getComputedStyle(element.closest('dialog') ?? element).backgroundColor,
  }));
  expect(words).not.toBe(ground);
});

test('keeps the mark of the open page under the pointer', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const link = page.getByRole('link', { name: /^Events/ });
  const look = () =>
    link.evaluate((element) => {
      const { color, backgroundColor } = getComputedStyle(element);
      return { color, backgroundColor };
    });
  await page.mouse.move(700, 700);
  const before = await look();
  await link.hover();
  expect(await look()).toEqual(before);
});

test('gives a frame to no arrow that leads nowhere', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await page.locator('.feed tbody [data-kind="call"] a').first().click();
  const none = page.getByRole('button', { name: 'Previous call' });
  await expect(none).toHaveAttribute('aria-disabled', 'true');
  await expect(none).toHaveCSS('border-top-color', 'rgba(0, 0, 0, 0)');
});
