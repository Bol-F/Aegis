import { agent, call, expect, listen, open, resize, test, world } from './support.ts';

const items = '.open-items > li';
const later = (minutes: number) => new Date(Date.now() + minutes * 60_000).toISOString();

test('lists what needs a person, the most urgent first, with a way to each', async ({ page }) => {
  await open(page, 'demo-operator', '/');
  await expect(page).toHaveURL('/overview');
  await world(page, '/agent/expire', { name: 'report-bot', at: later(110) });
  await world(page, '/health', {
    outdated_integrations: [
      { id: 'lab-tickets', target_label: 'Lab ticket service', tool_set: 'older' },
    ],
  });
  await page.reload();
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('4 things need a person');
  await expect(page.locator(items).getByRole('heading')).toHaveText([
    'Did resolver-bot close INC-1987?',
    '4 requests wait for a reviewer',
    'Replace the token of report-bot',
    'Apply the newer tools for Lab ticket service',
  ]);
  for (const [index, path] of [
    call('unknown'),
    '/approvals',
    agent('report-bot'),
    '/integrations',
  ].entries()) {
    await page.locator(items).nth(index).getByRole('link').click();
    await expect(page).toHaveURL(path);
    await page.goBack();
    // Back on the list, the keyboard is where it was.
    await expect(page.locator(items).nth(index).getByRole('link')).toBeFocused();
  }
});

test('says to an analyst who has to act', async ({ page }) => {
  await open(page, 'demo-analyst', '/');
  await expect(page.locator(items).nth(0)).toContainText('Needs an operator');
  await expect(page.locator(items).nth(1)).toContainText('Needs a reviewer');
  await expect(page.locator(items).getByRole('link')).toHaveText(['See the call', 'See the queue']);
});

test('puts a mismatch and closed dispatch above everything else', async ({ page }) => {
  await open(page, 'demo-operator', '/overview');
  const said = await listen(page);
  await world(page, '/verification', { status: 'mismatch' });
  await world(page, '/health', { dispatch: { status: 'frozen', since: later(-3), reason: null } });
  const first = page.locator(items).first();
  await expect(first).toContainText('Find out why the ledger does not match its evidence', {
    timeout: 15_000,
  });
  await expect(first).toContainText('No call leaves Aegis until then.');
  await expect(first).toContainText('Needs the person who runs the server');
  expect(await said()).toEqual(['3 things need a person']);
});

test('says that nothing needs a person, and what it looked at', async ({ page }) => {
  await open(page, 'demo-operator', '/overview');
  await world(page, '/call/settle', { name: 'unknown' });
  for (const name of ['pending', 'pending-soon', 'pending-own', 'pending-hostile']) {
    await world(page, '/approval/decide', { name, vote: 'reject' });
  }
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Nothing needs a person', {
    timeout: 15_000,
  });
  await expect(
    page.getByText(/^Checked at \d\d:\d\d:\d\d UTC, and again every 10 seconds\.$/),
  ).toBeVisible();
  await expect(page.getByText('No call has an unknown effect.')).toBeVisible();
  await expect(page.getByText('No request waits for a reviewer.')).toBeVisible();
});

test('never says "nothing" about something it could not check', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-p2', '/overview');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Nothing needs a person', {
    timeout: 15_000,
  });
  // The installation of this person has no reviews, so nothing is said of them.
  await expect(page.getByText('No request waits for a reviewer.')).toHaveCount(0);

  await page.route('**/api/v1/calls?*', (route) => route.abort());
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(
    'Not everything could be checked',
    { timeout: 15_000 },
  );
  await expect(
    page.getByText(/^Unknown effects: Aegis did not answer\. Last checked at/),
  ).toBeVisible();
  await expect(page.getByText('No call has an unknown effect.')).toHaveCount(0);

  await page.reload();
  await expect(
    page.getByText('Unknown effects: Aegis did not answer. Not checked yet.'),
  ).toBeVisible();
  await page.unroute('**/api/v1/calls?*');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Nothing needs a person', {
    timeout: 15_000,
  });
});

test('keeps an old line but admits that there may be more', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/overview');
  await expect(page.locator(items)).toHaveCount(2);
  await page.route('**/api/v1/health', (route) => route.abort());
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(
    'At least 2 things need a person',
    { timeout: 15_000 },
  );
  await expect(page.getByText('Something that needs a person may be missing here')).toBeVisible();
  // What was fine before is not claimed to be fine now.
  await expect(page.getByText(/^No mismatch/)).toHaveCount(0);
});

test('does not pass old checks off as the present while Aegis is slow', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-p2', '/overview');
  const heading = page.getByRole('heading', { level: 1 });
  await expect(heading).toHaveText('Nothing needs a person');
  await page.getByRole('link', { name: 'Policies' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Policies' })).toBeVisible();
  // Every page asks for the unknown effects, so that answer is younger. It has to
  // be there, because a clock that runs on without it lets the question time out.
  await Promise.all([page.waitForResponse('**/api/v1/calls?*'), page.clock.fastForward(30_000)]);
  for (const source of ['health', 'calls?*', 'agents']) {
    await page.route(`**/api/v1/${source}`, () => undefined);
  }
  await page.getByRole('link', { name: 'Overview' }).click();
  // Two seconds are enough to see that these answers are old.
  await page.clock.runFor(4_000);
  await expect(heading).toHaveText('Not everything could be checked');
  const missing = page.locator('.notice');
  await expect(missing).toContainText('credentials: Aegis has not answered yet.');
  await expect(missing).toContainText('Last checked at');
  await page.clock.runFor(9_000);
  await expect(missing).toContainText('Unknown effects: Aegis has not answered yet.');
  await expect(page.getByText('Checked, and nothing to do')).toHaveCount(0);
  await expect(page.getByText('and again every')).toHaveCount(0);
});

test('counts no line that may be settled by now', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/overview');
  await expect(page.locator(items)).toHaveCount(2);
  await page.route('**/api/v1/calls?*', (route) => route.abort());
  await world(page, '/call/settle', { name: 'unknown' });
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(
    'At least 1 thing needs a person',
    { timeout: 15_000 },
  );
  await expect(page.locator(items).first()).toContainText('INC-1987');
  await expect(page.locator(items).first()).toContainText('It may be settled by now.');
  await expect(page.locator(items).last()).not.toContainText('It may be settled by now.');
});

for (const [what, address, persona] of [
  ['Dispatch, evidence and integrations', '**/api/v1/health', 'demo-p2'],
  ['Unknown effects', '**/api/v1/calls?*', 'demo-p2'],
  ['Credentials', '**/api/v1/agents', 'demo-p2'],
  ['Open reviews', '**/api/v1/approvals?*', 'demo-operator'],
] as const) {
  test(`names what is missing when only this fails: ${what}`, async ({ page, expected }) => {
    expected.lostRequests();
    await open(page, persona, '/policies');
    if (persona === 'demo-operator') await world(page, '/call/settle', { name: 'unknown' });
    await page.route(address, (route) => route.abort());
    await page.goto('/overview');
    await expect(page.getByText(`${what}: Aegis did not answer. Not checked yet.`)).toBeVisible();
    await expect(page.getByRole('heading', { level: 1 })).toHaveText(
      'Not everything could be checked',
    );
    await expect(page.getByText('Nothing needs a person')).toHaveCount(0);
  });
}

test('asks for a verifier that never reported', async ({ page }) => {
  await open(page, 'demo-p2', '/overview');
  await world(page, '/verification', { status: 'none', verified_seq: null, reported_at: null });
  await expect(page.locator(items)).toContainText('Start the independent verifier', {
    timeout: 15_000,
  });
  await expect(page.locator(items).getByRole('link')).toHaveText('See the evidence');
});

test('keeps the keyboard near its place when a line is settled', async ({ page }) => {
  await open(page, 'demo-operator', '/overview');
  const links = page.locator(items).getByRole('link');
  await links.first().focus();
  await world(page, '/call/settle', { name: 'unknown' });
  await expect(page.locator(items)).toHaveCount(1, { timeout: 15_000 });
  await expect(links.first()).toBeFocused();
  await expect(links.first()).toHaveText('See the queue');
});

test('reports one failure when nothing answers', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/policies');
  await page.route('**/api/v1/**', (route) =>
    route.request().url().endsWith('/me') ? route.continue() : route.abort(),
  );
  await page.goto('/overview');
  await expect(page.getByText('Aegis did not answer')).toBeVisible();
  await expect(page.locator(items)).toHaveCount(0);
  await expect(page.getByText(/Nothing needs|nothing to do/)).toHaveCount(0);
  await page.unroute('**/api/v1/**');
  await page.getByRole('button', { name: 'Try again' }).focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('2 things need a person');
  // The button is gone, so the keyboard continues at the title.
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
});

test('explains the way to the first governed call', async ({ page }) => {
  await open(page, 'demo-empty', '/');
  await expect(page).toHaveURL('/overview');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('No agent has called yet');
  const steps = page.locator('.first-steps > li');
  await expect(steps.getByRole('heading')).toHaveText([
    'Connect a target',
    'Register an agent',
    'Publish a rule for it',
    'Let the agent ask',
  ]);
  await expect(steps.getByText('Done')).toHaveCount(0);
  await steps.getByRole('link', { name: 'Go to Agents' }).click();
  await page.getByRole('button', { name: 'Register agent' }).click();
  await page.getByLabel('Name').fill('first-bot');
  await page.getByLabel('Owner').selectOption({ index: 1 });
  await page.getByRole('dialog').getByRole('button', { name: 'Register agent' }).click();
  await page.getByTestId('agent-token').waitFor();
  await page.getByRole('dialog').getByRole('button').last().click();
  await page.getByRole('link', { name: 'Overview', exact: true }).click();
  await expect(steps.nth(1)).toContainText('Done');
  await expect(steps.nth(2)).not.toContainText('Done');
});

test('says of an unknown effect only what Aegis knows', async ({ page }) => {
  await open(page, 'demo-operator', '/overview');
  const drawing = page.locator(items).first().locator('.crossing');
  await expect(drawing).toContainText('May have been sent after');
  await expect(drawing).toContainText('no reliable answer');
  await expect(drawing).not.toContainText('Left Aegis');
});

test('does not call dispatch open while Aegis is not ready', async ({ page }) => {
  await open(page, 'demo-operator', '/overview');
  const clear = page.locator('.all-clear');
  await expect(clear).toContainText('Aegis sends what it permits, except to Ticket archive.');
  await world(page, '/health', { ready: false });
  await page.reload();
  await expect(page.locator(items).first()).toContainText('Find out why Aegis is not ready');
  await expect(clear).toContainText('Evidence');
  await expect(clear).not.toContainText('Dispatch');
});

test('moves no call under the pointer, and shows the new ones on request', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-operator', '/overview');
  const latest = page.locator('.latest');
  await expect(latest.getByRole('heading', { name: 'Latest calls' })).toBeVisible();
  const second = latest.locator('tbody tr').nth(1);
  await second.hover();
  const [before, text] = [await second.boundingBox(), await second.textContent()];
  await world(page, '/events', { count: 3 });
  await page.clock.runFor(5000);
  const fresh = latest.getByRole('button', { name: 'Show 3 new calls' });
  // Another ten seconds without a sign of use would let the rows go.
  for (let more = 0; more < 4 && !(await fresh.isVisible()); more += 1) {
    await page.mouse.move(700 + more, (before?.y ?? 0) + 20);
    await page.clock.runFor(4000);
  }
  await expect(fresh).toBeVisible();
  expect(await second.boundingBox()).toEqual(before);
  expect(await second.textContent()).toBe(text);
  await fresh.press('Enter');
  await expect(fresh).toHaveCount(0);
  await expect(latest.locator('tbody tr').first().getByRole('link')).toBeFocused();
  expect(await second.textContent()).not.toBe(text);
});

test('shows a failed read of the latest calls as failed', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-operator', '/health');
  await page.route('**/api/v1/events?*', (route) =>
    route.fulfill({ status: 503, json: { reason: 'storage_unavailable' } }),
  );
  await page.goto('/overview');
  const latest = page.locator('.latest');
  await expect(latest.getByRole('button', { name: 'Try again' })).toBeVisible();
  await page.unroute('**/api/v1/events?*');
  await latest.getByRole('button', { name: 'Try again' }).click();
  await expect(latest.locator('tbody tr').first()).toBeVisible();
});

test('keeps a name of one long word inside its box', async ({ page }) => {
  const long = 'customersupportticketresolverforthewesterneuropeanregionofficeab';
  expect(long.length).toBeGreaterThanOrEqual(63);
  await page.route('**/api/v1/**', async (route) => {
    const response = await route.fetch();
    const body = (await response.text()).replaceAll('resolver-bot', long.slice(0, 63));
    await route.fulfill({ response, body });
  });
  await open(page, 'demo-operator', '/overview');
  await expect(page.locator('.open-items h2').first()).toContainText('customersupport');
  for (const width of [320, 390, 768, 1024, 1440, 1920]) {
    await resize(page, width, 900);
    const out = await page.evaluate(() => {
      const boxes = [...document.querySelectorAll('.open-items > li')];
      const over = boxes.filter((box) => box.scrollWidth > box.clientWidth + 1).length;
      const { scrollWidth, clientWidth } = document.documentElement;
      return { over, page: scrollWidth - clientWidth };
    });
    expect(out, `${String(width)} px`).toEqual({ over: 0, page: 0 });
    // The name under the drawing leaves room for when the call was sent.
    const together = await page.locator('.open-items .crossing').evaluate((drawing) => {
      const [name, sent] = [...drawing.querySelectorAll(':scope > p')].map((caption) => {
        const lines: DOMRect[] = [];
        const walker = document.createTreeWalker(caption, NodeFilter.SHOW_TEXT);
        for (let node = walker.nextNode(); node; node = walker.nextNode()) {
          const range = document.createRange();
          range.selectNodeContents(node);
          lines.push(...range.getClientRects());
        }
        return lines;
      });
      return (name ?? []).some((a) =>
        (sent ?? []).some(
          (b) =>
            a.right > b.left && a.left < b.right && a.bottom > b.top + 1 && a.top < b.bottom - 1,
        ),
      );
    });
    expect(together, `${String(width)} px`).toBe(false);
  }
});
