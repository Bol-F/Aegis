import {
  agent,
  call,
  comeBack,
  expect,
  hideServerTime,
  movePointer,
  open,
  record,
  review,
  test,
  world,
} from './support.ts';

test('signs in with a reader token and keeps the address that was opened', async ({
  page,
  expected,
}) => {
  expected.refusals(401);
  await page.goto('/health');
  const token = page.getByLabel('Reader token');

  await page.getByRole('button', { name: 'Sign in with the token' }).click();
  await expect(page.getByText('Enter the reader token.')).toBeVisible();

  await token.fill('wrong');
  await page.getByRole('button', { name: 'Sign in with the token' }).click();
  await expect(page.getByText('Aegis does not accept this token.')).toBeVisible();
  await expect(token).toHaveValue('wrong');
  await expect(token).toBeFocused();

  await token.fill('demo-operator');
  await token.press('Enter');
  await expect(page.getByRole('heading', { level: 1, name: 'Health' })).toBeVisible();
  await expect(page).toHaveURL('/health');
  const stored = await page.evaluate(() => [localStorage.length, sessionStorage.length]);
  expect(stored).toEqual([0, 0]);
});

test('signs in through the identity provider', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('link', { name: 'Sign in with your organization' }).click();
  // The provider of the mock signs in an operator.
  await expect(page).toHaveURL('/overview');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('2 things need a person');
});

test('returns to the page that was asked for after a provider sign-in', async ({ page }) => {
  await page.goto(call('denied'));
  await page.getByRole('link', { name: 'Sign in with your organization' }).click();
  await expect(page).toHaveURL(call('denied'));
  await expect(page.getByRole('heading', { level: 1 })).toContainText('INC-1042');
  // It is used once. The start page is the start page again.
  expect(await page.evaluate(() => sessionStorage.length)).toBe(0);
  await page.goto('/');
  await expect(page).toHaveURL('/overview');
});

for (const [name, from, to, heading] of [
  [
    'the filters of the feed',
    '/events?agent=triage-bot&decision=deny&note=free+text',
    '/events?agent=triage-bot&decision=deny',
    'Events',
  ],
  [
    'the state of the call list',
    '/calls?state=denied&note=free+text',
    '/calls?state=denied',
    'Events',
  ],
  ['the policy editor', '/policies/p4?mode=edit', '/policies/p4?mode=edit', 'Draft from p4'],
] as const) {
  test(`keeps ${name} through a provider sign-in`, async ({ page }) => {
    await page.goto(from);
    await page.getByRole('link', { name: 'Sign in with your organization' }).click();
    await expect(page.getByRole('heading', { level: 1, name: heading })).toBeVisible();
    await expect(page).toHaveURL(to);
    expect(await page.evaluate(() => sessionStorage.length)).toBe(0);
  });
}

test('returns only to a page of this app', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(() => {
    sessionStorage.setItem('aegis-return-path', '//evil.example/events');
  });
  await page.getByRole('link', { name: 'Sign in with your organization' }).click();
  await expect(page).toHaveURL('/overview');
  expect(await page.evaluate(() => sessionStorage.length)).toBe(0);
});

test('explains a refused provider sign-in and clears its code', async ({ page }) => {
  await page.goto('/?signin_error=mfa_required');
  await expect(page.getByText(/second sign-in factor/)).toBeVisible();
  await page.goto('/?signin_error=unknown_subject');
  await expect(page.getByRole('alert')).toContainText('Your account is not set up in Aegis.');
  await expect(page).toHaveURL('/');
});

test('clears everything when the session ends', async ({ page, expected }) => {
  expected.refusals(401);
  await open(page, 'demo-operator', '/events');
  await page.getByRole('link', { name: 'Close INC-1042' }).first().click();
  const call = page.getByRole('region', { name: 'Open call' });
  await expect(call.locator('.page-heading')).toContainText('INC-1042');
  await page.goBack();
  await expect(page.getByRole('table')).toBeVisible();

  await world(page, '/session/end');
  await expect(page.getByText('Your session ended')).toBeVisible();
  await expect(page.getByText('INC-1042')).toHaveCount(0);

  // The previous page is in the history, but none of its data is.
  await page.goForward();
  await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible();
  await expect(page.getByText('INC-1042')).toHaveCount(0);
});

// The first two do not poll, and the others ask only every ten seconds, so nothing
// else would notice at once that the session ended. Where the navigation has a number,
// its question gets no answer here.
for (const [name, persona, path, text] of [
  ['a list of ended calls', 'demo-p2', '/calls?state=denied', 'INC-1042'],
  ['the policy editor', 'demo-quiet', '/policies/p4?mode=edit', 'Draft from'],
  ['a finished call', 'demo-p2', call('denied'), 'INC-1042'],
  ['an agent', 'demo-quiet', agent('triage-bot'), 'triage-bot'],
  ['the policies', 'demo-quiet', '/policies', 'demo-operator'],
  ['the integrations', 'demo-quiet', '/integrations', 'lab-tickets'],
] as const) {
  test(`clears ${name} when the person comes back after the session ended`, async ({ page }) => {
    await page.route('**/api/v1/calls?state=unknown*', () => undefined);
    await open(page, persona, path);
    await expect(page.getByText(text).first()).toBeVisible();
    await world(page, '/session/end');
    await comeBack(page);
    await expect(page.getByText('Your session ended')).toBeVisible();
    await expect(page.getByText(text)).toHaveCount(0);
  });
}

test('tells the server which requests only a timer caused', async ({ page }) => {
  const sent = record(page);
  await open(page, 'demo-p2', '/events');
  const isPoll = (path: string) => path.includes('after_seq=');
  const polls = () => sent.filter((each) => isPoll(each.path));
  await expect.poll(() => polls().length, { timeout: 10_000 }).toBeGreaterThan(0);
  expect(polls().every((each) => each.background)).toBe(true);
  expect(sent.filter((each) => !isPoll(each.path) && each.background)).toEqual([]);

  // Someone who reads and moves the pointer uses the session. One poll says so.
  const counted = () => polls().filter((each) => !each.background).length;
  await movePointer(page);
  await expect.poll(counted, { timeout: 10_000 }).toBe(1);
  await expect.poll(() => polls().at(-1)?.background, { timeout: 10_000 }).toBe(true);
  await page.keyboard.press('Shift');
  await expect.poll(counted, { timeout: 10_000 }).toBe(2);
});

test('counts opening a page as use, and what its timer asks as none', async ({ page }) => {
  await open(page, 'demo-operator', '/agents');
  const sent = record(page);
  const health = () =>
    sent.filter((each) => each.path === '/health').map((each) => each.background);
  await page.getByRole('link', { name: 'Health' }).click();
  await expect.poll(health, { timeout: 15_000 }).toEqual([false, true]);
});

test('clears a page that does not poll soon after the session ended', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-quiet', '/policies/p4?mode=edit');
  const sent = record(page);
  await page.clock.fastForward('01:01');
  await expect.poll(() => sent).toEqual([{ path: '/me', background: true }]);
  await expect(page.getByText('Draft from').first()).toBeVisible();

  await world(page, '/session/end');
  await page.clock.fastForward('01:01');
  await expect(page.getByText('Your session ended')).toBeVisible();
  await expect(page.getByText('Draft from')).toHaveCount(0);
  expect(sent.every((each) => each.path === '/session' || each.background)).toBe(true);
});

test('counts nothing that an unattended page asks because something changed', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-reviewer', review('pending'));
  await page.clock.runFor(15_000);
  const sent = record(page);
  await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
  await page.clock.runFor(5000);
  await expect(page.locator('.review-status')).toContainText('Approved');
  await world(page, '/approval/use', { name: 'pending' });
  await page.clock.runFor(5000);
  await expect(page.locator('.review-status')).toContainText('Approval used');
  await page.clock.runFor(5000);
  expect(sent.length).toBeGreaterThan(0);
  expect(sent.filter((each) => !each.background)).toEqual([]);
});

test('counts nothing when an unattended call needs a new part of its page', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-operator', '/events');
  const later = page.waitForResponse(`**/api/v1${call('unknown')}`);
  let running = true;
  await page.route(`**/api/v1${call('unknown')}`, async (route) => {
    if (!running) return route.continue();
    const response = await route.fetch();
    const body = (await response.json()) as object;
    await route.fulfill({
      response,
      json: { ...body, state: 'dispatching', can_reconcile: false },
    });
  });
  await page.goto(call('unknown'));
  await later;
  await page.clock.runFor(15_000);
  const sent = record(page);
  running = false;
  await page.clock.runFor(5000);
  await expect(page.getByRole('heading', { name: 'Record the outcome' })).toBeVisible();
  await page.clock.runFor(3000);
  expect(sent.filter((each) => !each.background)).toEqual([]);
});

test('asks who is signed in on a page that polls, too', async ({ page }) => {
  await page.clock.install();
  // The number of open reviews is asked for on every page of this person.
  await open(page, 'demo-operator', '/policies');
  const sent = record(page);
  await page.clock.runFor(61_000);
  await expect
    .poll(() => sent.filter((each) => each.path === '/me'))
    .toEqual([{ path: '/me', background: true }]);
  await expect(page.getByRole('link', { name: 'Health' })).toBeVisible();

  // An administrator takes a role away, and the page follows within a minute.
  await page.route('**/api/v1/me', async (route) => {
    const response = await route.fetch();
    const me = (await response.json()) as object;
    await route.fulfill({ response, json: { ...me, roles: ['developer'] } });
  });
  await page.clock.runFor(61_000);
  await expect(page.getByRole('link', { name: 'Health' })).toHaveCount(0);
});

test('keeps someone signed in who works on a page that does not poll', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-quiet', '/policies/p4?mode=edit');
  await expect(page.getByLabel('Reason code').first()).toBeVisible();
  const sent = record(page);
  const counted = () => sent.filter((each) => !each.background).map((each) => each.path);
  await page.getByLabel('Reason code').first().press('End');
  expect(counted()).toEqual([]);

  // Input alone is told at most once a minute. The minute check may add one more.
  await page.clock.fastForward('01:01');
  await expect.poll(counted).toEqual(['/me']);
  await page.keyboard.type('abc');
  await page.mouse.move(200, 200);
  await page.mouse.move(400, 300);
  expect(counted()).toEqual(['/me']);
  await page.clock.fastForward('01:01');
  await expect.poll(counted).toEqual(['/me', '/me']);

  // Then the person leaves, and nothing counts any more.
  await page.clock.fastForward('01:01');
  await page.clock.fastForward('01:01');
  await expect.poll(() => sent.at(-1)).toEqual({ path: '/me', background: true });
  expect(counted()).toEqual(['/me', '/me']);
});

test('clears the evidence once the session time is over, without a request', async ({ page }) => {
  await page.clock.install();
  await hideServerTime(page);
  await open(page, 'demo-p2', '/calls?state=denied');
  await page.clock.fastForward('07:55:00');
  await expect(page.getByText('INC-1042').first()).toBeVisible();
  let asked = 0;
  page.on('request', (request) => (asked += request.url().endsWith('/api/v1/me') ? 1 : 0));
  await page.clock.fastForward('00:06:00');
  await expect(page.getByText('Your session ended')).toBeVisible();
  await expect(page.getByText('INC-1042')).toHaveCount(0);
  expect(asked).toBe(0);
});

test('clears every tab as soon as one of them signs out', async ({ page, context }) => {
  await open(page, 'demo-operator', call('denied'));
  const other = await context.newPage();
  await other.goto('/health');
  await other.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByText('You signed out in another tab')).toBeVisible();
  await expect(page.getByText('INC-1042')).toHaveCount(0);
});

test('tells a tab that opened during a sign-out when the server has answered', async ({
  page,
  context,
}) => {
  await open(page, 'demo-operator', call('denied'));
  const leaving = await context.newPage();
  await leaving.goto('/health');
  const answer = Promise.withResolvers<undefined>();
  await leaving.route('**/api/v1/session', async (route) => {
    if (route.request().method() === 'DELETE') await answer.promise;
    await route.continue();
  });
  await leaving.getByRole('button', { name: 'Sign out' }).click();
  await expect(leaving.getByText('Signing out.')).toBeVisible();
  await expect(page.getByText('INC-1042')).toHaveCount(0);

  // The session is still open, so a new tab shows its page for now. It asks the
  // other tabs to look again, and that must not bring their evidence back.
  const answered = page.waitForResponse('**/api/v1/me');
  const late = await context.newPage();
  await late.goto(call('denied'));
  await expect(late.getByRole('heading', { level: 1 })).toContainText('INC-1042');
  await (await answered).finished();
  await comeBack(late);
  await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible();
  await expect(page.getByText('INC-1042')).toHaveCount(0);

  answer.resolve(undefined);
  await expect(late.getByText('You signed out in another tab')).toBeVisible();
  await expect(late.getByText('INC-1042')).toHaveCount(0);
  await expect(page.getByText('You signed out in another tab')).toBeVisible();
  await expect(leaving.getByText('You are signed out.')).toBeVisible();
});

test('claims no sign-out in another tab that the server did not confirm', async ({
  page,
  context,
  expected,
}) => {
  expected.lostRequests();
  await open(page, 'demo-operator', call('denied'));
  const leaving = await context.newPage();
  await leaving.goto('/health');
  let lose = true;
  await leaving.route('**/api/v1/session', (route) =>
    lose && route.request().method() === 'DELETE' ? route.abort() : route.continue(),
  );
  await leaving.getByRole('button', { name: 'Sign out' }).click();
  await expect(leaving.getByText('Aegis did not confirm the sign-out')).toBeVisible();
  await expect(page.getByText('You asked to sign out in another tab')).toBeVisible();
  await expect(page.getByText('You signed out')).toHaveCount(0);
  await expect(page.getByText('INC-1042')).toHaveCount(0);

  lose = false;
  await leaving.getByRole('button', { name: 'Sign out again' }).click();
  await expect(page.getByText('You signed out in another tab')).toBeVisible();

  // Both tabs follow the next session.
  await leaving.getByLabel('Reader token').fill('demo-analyst');
  await leaving.getByRole('button', { name: 'Sign in with the token' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('INC-1042');
});

test('clears every tab when one of them learns that the session ended', async ({
  page,
  context,
  expected,
}) => {
  expected.refusals(401);
  await open(page, 'demo-p2', call('denied'));
  const other = await context.newPage();
  await other.goto('/events');
  await expect(other.getByRole('table')).toBeVisible();
  await world(page, '/session/end');
  await expect(other.getByText('Your session ended')).toBeVisible();
  await expect(page.getByText('Your session ended')).toBeVisible();
  await expect(page.getByText('INC-1042')).toHaveCount(0);
});

test('follows another person who signs in from a second tab', async ({
  page,
  context,
  expected,
}) => {
  expected.refusals(404);
  await open(page, 'demo-operator', agent('retired-bot'));
  const other = await context.newPage();
  await other.goto('/health');
  await other.getByRole('button', { name: 'Sign out' }).click();
  await other.getByLabel('Reader token').fill('demo-developer');
  await other.getByRole('button', { name: 'Sign in with the token' }).click();
  await expect(other.getByRole('banner')).toContainText('demo-developer');

  const header = page.getByRole('banner');
  await expect(header).toContainText('demo-developer');
  await expect(header).not.toContainText('demo-operator');
  // The developer does not own this agent, and nothing of it is left over.
  await expect(page.getByText('It does not exist, or you may not see it.')).toBeVisible();
  await expect(page.getByText('retired-bot')).toHaveCount(0);
});

test('follows a provider sign-in that replaces the session', async ({ page, context }) => {
  await open(page, 'demo-analyst', '/agents');
  await expect(page.getByRole('button', { name: 'Register agent' })).toHaveCount(0);
  const other = await context.newPage();
  await other.goto('/auth/login');
  await expect(other.getByRole('banner')).toContainText('demo-operator');
  await expect(page.getByRole('banner')).toContainText('demo-operator');
  await expect(page.getByRole('button', { name: 'Register agent' })).toBeVisible();
});

test('says "Connected" only while the last answer is recent', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-p2', '/agents');
  const connection = page.locator('.connection');
  await expect(connection).toContainText(/^Connected\d\d:\d\d:\d\d UTC$/);
  // The check of the session gets no answer either, as after a long sleep.
  await page.route('**/api/v1/**', () => undefined);
  await page.clock.fastForward('20:00');
  await expect(connection).toContainText(/^Last answer (19|20) min ago/);
  await expect(connection).not.toContainText('Connected');
});

test('signs out', async ({ page }) => {
  await open(page, 'demo-analyst', '/events');
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByText('You are signed out.')).toBeVisible();
  await page.reload();
  await expect(page.getByLabel('Reader token')).toBeVisible();
});

test('says "signed out" only after the server confirmed it', async ({ page }) => {
  await open(page, 'demo-analyst', '/events');
  const answer = Promise.withResolvers<undefined>();
  await page.route('**/api/v1/session', async (route) => {
    if (route.request().method() === 'DELETE') await answer.promise;
    await route.continue();
  });
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByText('Signing out.')).toBeVisible();
  await expect(page.getByRole('table')).toHaveCount(0);
  await expect(page.getByText('You are signed out.')).toBeHidden();
  await expect(page.getByLabel('Reader token')).toBeHidden();
  answer.resolve(undefined);
  await expect(page.getByText('You are signed out.')).toBeVisible();
  await expect(page.getByLabel('Reader token')).toBeVisible();
});

test('repeats a sign-out that the server did not confirm', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-analyst', '/events');
  let lose = true;
  await page.route('**/api/v1/session', (route) =>
    lose && route.request().method() === 'DELETE' ? route.abort() : route.continue(),
  );
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByText('Aegis did not confirm the sign-out')).toBeVisible();
  await expect(page.getByRole('table')).toHaveCount(0);
  lose = false;
  await page.getByRole('button', { name: 'Sign out again' }).click();
  await expect(page.getByText('You are signed out.')).toBeVisible();
  await page.reload();
  await expect(page.getByLabel('Reader token')).toBeVisible();
});

test('signs out again after another tab opened a new session', async ({
  page,
  context,
  expected,
}) => {
  expected.lostRequests();
  expected.refusals(403);
  await open(page, 'demo-analyst', '/events');
  let lose = true;
  await page.route('**/api/v1/session', (route) =>
    lose && route.request().method() === 'DELETE' ? route.abort() : route.continue(),
  );
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByText('Aegis did not confirm the sign-out')).toBeVisible();
  const other = await context.newPage();
  await other.goto('/auth/login');
  await expect(other.getByRole('banner')).toContainText('demo-operator');

  lose = false;
  await page.getByRole('button', { name: 'Sign out again' }).click();
  await expect(page.getByText('You are signed out.')).toBeVisible();
  await expect(other.getByText('You signed out in another tab')).toBeVisible();
  expect((await context.request.get('/api/v1/me')).status()).toBe(401);
});

// The mock starts with four open reviews and one unknown effect.
const reviews = 'Reviews 4 open';
const events = 'Events 1 with an unknown effect';
const everything = ['Overview', events, reviews, 'Agents', 'Integrations', 'Policies', 'Health'];

for (const [persona, links] of [
  ['demo-analyst', everything],
  ['demo-operator', everything],
  ['demo-reviewer', [reviews]],
  ['demo-developer', ['Events', 'Agents', 'Integrations']],
  // Without reviews, the mock has no call with an unknown effect.
  ['demo-p1', ['Events']],
  ['demo-p2', ['Overview', 'Events', 'Agents', 'Integrations', 'Policies', 'Health']],
] as const) {
  test(`shows ${persona} only the pages of that role`, async ({ page }) => {
    // Before this answer "Events" has no number either.
    const answered =
      persona === 'demo-reviewer'
        ? undefined
        : page.waitForResponse('**/api/v1/calls?state=unknown&order=oldest&limit=100');
    await open(page, persona, '/');
    await answered;
    const navigation = page.getByRole('navigation', { name: 'Main' }).getByRole('link');
    await expect(navigation).toHaveCount(links.length);
    for (const [place, name] of links.entries()) {
      await expect(navigation.nth(place)).toHaveAccessibleName(name);
    }
    await expect(navigation.first()).toHaveAttribute('aria-current', 'page');
  });
}

test('does not open a page outside the role', async ({ page }) => {
  await open(page, 'demo-reviewer', '/policies/p4?mode=edit');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(
    'This page is not available to you',
  );
  await page.getByRole('link', { name: 'Go to your first page' }).click();
  await expect(page).toHaveURL('/approvals');
});

test('says nothing more about a record outside the scope than about a missing one', async ({
  page,
  expected,
}) => {
  expected.refusals(404);
  await open(page, 'demo-developer', call('unknown'));
  await expect(page.getByText('It does not exist, or you may not see it.')).toBeVisible();
});

test('offers changes only to operators', async ({ page }) => {
  await open(page, 'demo-analyst', '/agents');
  await expect(page.getByRole('button', { name: 'Register agent' })).toHaveCount(0);
  await page.getByRole('link', { name: 'triage-bot' }).click();
  // Until the agent is loaded, nobody is offered anything.
  await expect(page.getByRole('heading', { name: 'What the active policy decides' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Rotate credential' })).toHaveCount(0);
  await page.getByRole('link', { name: 'Policies' }).click();
  await expect(page.getByRole('link', { name: 'p4' })).toBeVisible();
  await expect(page.getByText('Draft a new revision')).toHaveCount(0);
});

test('keeps the keyboard when the menu of a phone leads to the same page', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Menu' }).click();
  await page.getByRole('link', { name: /^Events/ }).focus();
  await page.keyboard.press('Enter');
  // Events keeps its tab, so the page that only the menu names tells whether it closed.
  await expect(page.getByRole('link', { name: 'Health' })).toBeHidden();
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
});
