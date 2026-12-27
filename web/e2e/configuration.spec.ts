import type { Locator, Page, Request, Route } from '@playwright/test';
import type {
  Agent,
  Health,
  Integration,
  Policy,
  PolicyDocument,
  PolicyList,
  PolicyPreview,
} from '../src/api/types.ts';
import {
  agent,
  call,
  comeBack,
  expect,
  hideServerTime,
  listen,
  open,
  pressAtOnce,
  test,
  world,
} from './support.ts';

test('registers an agent and shows its token once', async ({ page, expected }) => {
  expected.refusals(409);
  await open(page, 'demo-operator', '/agents');
  await page.getByRole('button', { name: 'Register agent' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Name').fill('Triage Bot');
  await dialog.getByRole('button', { name: 'Register agent' }).click();
  await expect(dialog.getByLabel('Name')).toHaveAttribute('aria-invalid', 'true');
  await expect(dialog.getByText('Choose an owner.')).toBeVisible();

  await dialog.getByLabel('Name').fill('triage-bot');
  await dialog.getByLabel('Owner').selectOption({ label: 'ticket-team' });
  await dialog.getByRole('button', { name: 'Register agent' }).click();
  await expect(dialog.getByText('That name is in use. Choose another.')).toBeVisible();
  await expect(dialog.getByLabel('Owner').locator('option:checked')).toHaveText('ticket-team');

  await dialog.getByLabel('Name').fill('intake-bot');
  await dialog.getByLabel('Days the agent may renew it').fill('91');
  await dialog.getByRole('button', { name: 'Register agent' }).click();
  await expect(dialog.getByText('Enter a whole number from 0 to 90.')).toBeVisible();
  await dialog.getByLabel('Days the agent may renew it').fill('7');
  await dialog.getByRole('button', { name: 'Register agent' }).click();
  await expect(dialog.getByRole('heading', { name: 'Copy this token now' })).toBeVisible();
  await expect(
    dialog.getByText('The agent can renew it itself, but no token works after'),
  ).toBeVisible();
  const token = await page.getByTestId('agent-token').innerText();
  expect(token).toMatch(/^aegis_agt_/);
  // The next question is where to send a request. The example never holds the token.
  await dialog.getByText('How the agent sends a request').click();
  const example = dialog.getByLabel('Example request');
  await expect(example).toContainText('http://127.0.0.1:8080/v1/calls');
  await expect(example).toContainText('"integration_id": "lab-tickets"');
  await expect(example).not.toContainText(token);

  await dialog.getByRole('button', { name: 'I stored it, close' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'intake-bot' })).toBeVisible();
  expect(await page.content()).not.toContain(token);
  await page.goBack();
  await page.goForward();
  await expect(page.getByTestId('agent-token')).toHaveCount(0);
  expect(page.url()).not.toContain(token);
});

test('tells assistive technology inside the dialog that the token was copied', async ({
  page,
  context,
  browserName,
}) => {
  // The real clipboard belongs to the person at this computer.
  await page.addInitScript(() => {
    navigator.clipboard.writeText = () => Promise.resolve();
  });
  await open(page, 'demo-operator', agent('triage-bot'));
  await page.getByRole('button', { name: 'Rotate credential' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Rotate credential' }).click();
  await page.getByRole('button', { name: 'Copy token' }).click();
  await expect(page.getByRole('dialog').getByRole('status')).toHaveText('Copied');

  // A modal hides everything outside it. The browser's own tree shows the rest.
  // Only Chromium gives a test that tree.
  if (browserName !== 'chromium') return;
  const session = await context.newCDPSession(page);
  const { nodes } = await session.send('Accessibility.getFullAXTree');
  const exposed = nodes.filter((node) => !node.ignored);
  expect(exposed.some((node) => node.name?.value === 'Copied')).toBe(true);
  expect(exposed.some((node) => node.role?.value === 'status')).toBe(true);
});

test('does not close the token dialog by accident', async ({ page }) => {
  await open(page, 'demo-operator', agent('triage-bot'));
  await page.getByRole('button', { name: 'Rotate credential' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Rotate credential' }).click();
  await expect(page.getByTestId('agent-token')).toBeVisible();
  await page.keyboard.press('Escape');
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('agent-token')).toBeVisible();
});

test('reads the agent again after someone else changed it', async ({ page, expected }) => {
  expected.refusals(412);
  await open(page, 'demo-operator', agent('report-bot'));
  await page.getByRole('button', { name: 'Disable agent' }).click();
  await world(page, '/agent/change', { name: 'report-bot' });
  const dialog = page.getByRole('dialog');
  await dialog.getByRole('button', { name: 'Disable agent' }).click();
  await expect(dialog.getByText('This agent changed')).toBeVisible();
  await dialog.getByRole('button', { name: 'Disable agent' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Enable agent' })).toBeVisible();
});

test('shows an integration, its tools and how to connect a client', async ({ page }) => {
  await open(page, 'demo-developer', '/integrations');
  await expect(page.getByRole('heading', { name: 'Lab ticket service' })).toBeVisible();
  await expect(page.getByText('Only after a review').first()).toBeVisible();
  await expect(page.locator('.reference[data-value="missing"]')).toHaveCount(0);
  await page.getByText('Connect an MCP client').click();
  await expect(page.getByText('https://aegis.example.test/mcp')).toBeVisible();
});

test('does not call a missing credential a fault while nothing needs it', async ({ page }) => {
  await page.route('**/api/v1/integrations', async (route) => {
    const response = await route.fetch();
    const { items } = (await response.json()) as { items: Integration[] };
    const [first] = items;
    if (first) Object.assign(first, { dispatch_enabled: false, read_credential: 'missing' });
    for (const tool of first?.tools ?? []) tool.dispatch_enabled = false;
    await route.fulfill({ response, json: { items } });
  });
  await open(page, 'demo-developer', '/integrations');
  await expect(page.getByText('not used while dispatch is disabled')).toBeVisible();
  await expect(page.locator('.reference[data-value="missing"]')).toHaveCount(0);
});

test('says that the MCP endpoint offers nothing', async ({ page }) => {
  await page.route('**/api/v1/integrations', async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { items: Integration[] };
    for (const item of body.items) if (item.mcp) item.mcp.tools = [];
    await route.fulfill({ response, json: body });
  });
  await open(page, 'demo-developer', '/integrations');
  await page.getByText('Connect an MCP client').click();
  await expect(page.getByText('None. The endpoint offers no read of this integration now.')).toBeVisible();
});

test('shows a credential that an enabled integration lacks as a fault', async ({ page }) => {
  await page.route('**/api/v1/integrations', async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { items: Integration[] };
    const [first] = body.items;
    if (first) first.write_credential = 'missing';
    await route.fulfill({ response, json: body });
  });
  await open(page, 'demo-operator', '/integrations');
  const first = page.locator('.reference[data-value="missing"]');
  await expect(first).toHaveCount(1);
  await expect(first).toContainText('Missing');
  await expect(first).not.toContainText('not used');
});

test('previews a change that gives more access before it can be published', async ({ page }) => {
  await open(page, 'demo-operator', '/policies');
  await page.getByRole('link', { name: 'Draft a new revision' }).click();
  const publish = page.getByRole('button', { name: 'Publish' });
  await expect(publish).toBeDisabled();

  await page
    .getByRole('group', { name: /report-read/ })
    .getByLabel('Agent')
    .selectOption({ label: 'resolver-bot' });
  await page.getByRole('button', { name: 'Preview changes' }).click();
  const changes = page.locator('.editor-summary .decision-changes li');
  await expect(changes).toHaveCount(2);
  await expect(changes.first()).toContainText('More access: resolver-bot using incident.get');
  await expect(changes.last()).toContainText('Less access: report-bot');
  await expect(publish).toBeEnabled();

  // Any edit makes the preview useless.
  await page
    .getByRole('group', { name: /review-close/ })
    .getByLabel('Reason')
    .fill('needs_review');
  await expect(publish).toBeDisabled();
  await page.getByRole('button', { name: 'Preview changes' }).click();
  await publish.click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('Publish and give more access?');
  await dialog.getByRole('button', { name: 'Publish' }).click();
  await expect(page).toHaveURL('/policies/p5');
  await expect(page.getByText('Active now.')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Changes from p4' })).toBeVisible();
});

test('points at the field of a rejected document and keeps the draft', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  const rule = page.getByRole('group', { name: /review-close/ });
  await rule.getByLabel('Decision').selectOption('allow');
  await page.getByRole('button', { name: 'Preview changes' }).click();
  await expect(page.getByRole('alert')).toContainText('This policy cannot be published yet');
  await expect(rule.getByLabel('Decision')).toHaveAttribute('aria-invalid', 'true');
  await expect(rule).toContainText('This tool needs a review. A rule may not allow it directly.');
  await expect(rule.getByLabel('Decision')).toHaveValue('allow');
  await expect(page.getByRole('button', { name: 'Publish' })).toBeDisabled();
});

test('does not publish over a policy that someone else published', async ({ page, expected }) => {
  expected.refusals(412);
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await page
    .getByRole('group', { name: /triage-read/ })
    .getByRole('button')
    .click();
  await expect(page.getByRole('group', { name: /triage-read/ })).toHaveCount(0);
  await page.getByRole('button', { name: 'Preview changes' }).click();
  await page.getByRole('button', { name: 'Publish' }).click();
  await world(page, '/policy/publish');
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  await expect(page.getByText('Another policy was published first')).toBeVisible();
  await expect(page.getByRole('group')).toHaveCount(5);
});

test('compares and publishes against the policy that the preview names', async ({
  page,
  expected,
}) => {
  expected.refusals(412);
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await page
    .getByRole('group', { name: /triage-read/ })
    .getByRole('button')
    .click();
  // Someone publishes right after the server compared the draft with p4.
  let baseline = '';
  await page.route('**/api/v1/policies/preview', async (route) => {
    const response = await route.fetch();
    baseline = ((await response.json()) as PolicyPreview).compared_with.etag;
    await world(page, '/policy/publish');
    await route.fulfill({ response });
  });
  const reads: string[] = [];
  page.on('request', (request) => reads.push(`${request.method()} ${request.url()}`));
  await page.getByRole('button', { name: 'Preview changes' }).click();
  await expect(page.getByRole('heading', { name: 'What changes from p4' })).toBeVisible();
  await page.getByRole('button', { name: 'Publish' }).click();
  await expect(page.getByRole('dialog')).toContainText('It replaces p4');

  const publishing = page.waitForRequest(
    (request) => request.method() === 'POST' && request.url().endsWith('/policies'),
  );
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  expect(await (await publishing).headerValue('If-Match')).toBe(`"${baseline}"`);
  await expect(page.getByText('Another policy was published first')).toBeVisible();
  expect(reads.filter((read) => read.endsWith('/policies/active'))).toEqual([]);

  await page.getByRole('link', { name: 'Policies', exact: true }).click();
  await expect(page.getByRole('link', { name: 'p5' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'p6' })).toHaveCount(0);
});

for (const [name, status, answer, message] of [
  [
    'a rejected policy',
    422,
    {
      reason: 'policy_invalid',
      problems: [{ path: 'rules[0].reason', code: 'reserved_reason' }],
    },
    'This policy cannot be published yet',
  ],
  ['another active policy', 412, { reason: 'stale' }, 'Another policy was published first'],
] as const) {
  test(`moves to the message after ${name} refused the publication`, async ({ page, expected }) => {
    expected.refusals(status);
    await open(page, 'demo-operator', '/policies/p4?mode=edit');
    await page.getByLabel('Reason code').first().fill('not_this_agent');
    await page.getByRole('button', { name: 'Preview changes' }).click();
    const summary = page.locator('.editor-summary');
    await expect(summary).toContainText('What changes from p4');
    await expect(summary).toBeFocused();
    // A frame can come before React has drawn the answer. Make it always do so.
    await page.evaluate(() => {
      window.requestAnimationFrame = (callback) => {
        queueMicrotask(() => {
          callback(performance.now());
        });
        return 0;
      };
    });
    await page.route('**/api/v1/policies', (route) => route.fulfill({ status, json: answer }));
    await page.getByRole('button', { name: 'Publish' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
    await expect(summary).toContainText(message);
    await expect(page.getByRole('dialog')).toHaveCount(0);
    await expect(summary).toBeFocused();
    await expect(page.getByLabel('Reason code').first()).toHaveValue('not_this_agent');
  });
}

test('names a problem that belongs to no rule', async ({ page, expected }) => {
  expected.refusals(422);
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await page.getByLabel('Reason code').first().fill('not_this_agent');
  const summary = page.locator('.editor-summary');
  const dropRules = async (route: Route) => {
    const { document } = route.request().postDataJSON() as { document: PolicyDocument };
    const { rules: _rules, ...rest } = document;
    await route.continue({ postData: JSON.stringify({ document: rest }) });
  };

  await page.route('**/api/v1/policies/preview', dropRules);
  await page.getByRole('button', { name: 'Preview changes' }).click();
  await expect(summary.getByRole('alert')).toContainText('This policy cannot be published yet');
  await expect(summary.getByRole('alert')).toContainText('List of rules');
  await expect(page.getByRole('button', { name: 'Publish' })).toBeDisabled();
  await page.unroute('**/api/v1/policies/preview');

  await page.route('**/api/v1/policies', dropRules);
  await page.getByRole('button', { name: 'Preview changes' }).click();
  await expect(summary).toContainText('What changes from p4');
  await page.getByRole('button', { name: 'Publish' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  await expect(summary.getByRole('alert')).toContainText('List of rules');
  await expect(summary).toBeFocused();
  await expect(page.getByLabel('Reason code').first()).toHaveValue('not_this_agent');
});

test('moves the keyboard to the title when the editor opens and closes', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p4');
  const title = page.getByRole('heading', { level: 1 });
  await page.getByRole('link', { name: 'Draft a new revision' }).focus();
  await page.keyboard.press('Enter');
  await expect(title).toHaveText('Draft from p4');
  await expect(title).toBeFocused();

  await page.getByRole('link', { name: 'Back to p4' }).focus();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL('/policies/p4');
  await expect(title).toHaveText(/p4/);
  await expect(title).not.toHaveText(/Draft/);
  await expect(title).toBeFocused();

  await page.goForward();
  await expect(title).toHaveText('Draft from p4');
  await expect(title).toBeFocused();
});

test('keeps the draft when the same person signs in again in another tab', async ({
  page,
  context,
}) => {
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  const reason = page.getByLabel('Reason code').first();
  await reason.fill('not_this_agent');
  const token = (sent: Request) => sent.headerValue('X-CSRF-Token');
  const previewed = () => page.waitForRequest('**/api/v1/policies/preview');
  let request = previewed();
  await page.getByRole('button', { name: 'Preview changes' }).click();
  const first = await token(await request);

  const other = await context.newPage();
  const seen = page.waitForResponse('**/api/v1/me');
  await other.goto('/auth/login');
  await expect(other.getByRole('banner')).toContainText('demo-operator');
  await seen;
  await expect(reason).toHaveValue('not_this_agent');
  await expect(page.getByText('policy draft was cleared')).toHaveCount(0);

  // The old token is worth nothing now, so this shows that the new one is used.
  request = previewed();
  await page.getByRole('button', { name: 'Preview changes' }).click();
  expect(await token(await request)).not.toBe(first);
  await page.getByRole('button', { name: 'Publish' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  await expect(page).toHaveURL('/policies/p5');
});

test('says that a draft was cleared because the session changed', async ({ page, context }) => {
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await page.getByLabel('Reason code').first().fill('not_this_agent');
  // Someone else signs in, in a tab that tells this one nothing.
  const origin = new URL(page.url()).origin;
  await context.request.post('/api/v1/session', {
    headers: { Origin: origin },
    data: { reader_token: 'demo-lead' },
  });
  await comeBack(page);
  await expect(page.getByRole('banner')).toContainText('demo-lead');
  const notice = page
    .locator('.notice')
    .filter({ hasText: 'An unpublished policy draft was cleared' });
  await expect(notice).toContainText('The session in this tab changed');
  await expect(page.getByText('not_this_agent')).toHaveCount(0);
  await page.getByRole('link', { name: 'Health' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Health' })).toBeVisible();
  await expect(notice).toBeVisible();
  await notice.getByRole('button', { name: 'Dismiss' }).click();
  await expect(notice).toHaveCount(0);
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();
});

test('says on the sign-in page that a draft ended with the session', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await page.getByLabel('Reason code').first().fill('not_this_agent');
  await world(page, '/session/end');
  await comeBack(page);
  await expect(page.getByText('Your session ended')).toBeVisible();
  await expect(page.getByText('An unpublished policy draft was cleared too.')).toBeVisible();
});

test('keeps an unpublished draft, says so, and discards it on request', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  const reason = page.getByRole('group', { name: /block-close/ }).getByLabel('Reason code');
  await reason.fill('not_this_agent');
  await page.getByRole('link', { name: 'Health' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Health' })).toBeVisible();
  // A reload is still guarded, also away from the editor.
  const guarded = () =>
    page.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })));
  expect(await guarded()).toBe(true);

  await page.getByRole('link', { name: 'Policies', exact: true }).click();
  await expect(page.getByText('You have an unpublished draft')).toBeVisible();
  await page.getByRole('link', { name: 'Continue the draft' }).click();
  await expect(page.getByText('This is your unpublished draft')).toBeVisible();
  await expect(reason).toHaveValue('not_this_agent');

  await page.getByRole('button', { name: 'Discard the draft' }).click();
  await expect(reason).toHaveValue('close_forbidden');
  await expect(page.getByRole('heading', { name: 'Rules' })).toBeFocused();
  expect(await guarded()).toBe(false);
  await page.getByRole('link', { name: 'Policies', exact: true }).click();
  await expect(page.getByRole('link', { name: 'p4' })).toBeVisible();
  await expect(page.getByText('You have an unpublished draft')).toHaveCount(0);
});

test('forgets the draft with the session and after publishing', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  const change = async () => {
    await page.getByLabel('Reason code').first().fill('not_this_agent');
  };
  await change();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await expect(page.getByLabel('Reason code').first()).toHaveValue('close_forbidden');

  await change();
  await page.getByRole('button', { name: 'Preview changes' }).click();
  await page.getByRole('button', { name: 'Publish' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  await expect(page).toHaveURL('/policies/p5');
  await page.getByRole('link', { name: 'Policies', exact: true }).click();
  await expect(page.getByRole('link', { name: 'p5' })).toBeVisible();
  await expect(page.getByText('You have an unpublished draft')).toHaveCount(0);
});

test('publishes an old revision again as a new one', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p2');
  await page.getByRole('link', { name: 'Publish these rules again' }).click();
  await page.getByRole('button', { name: 'Preview changes' }).click();
  await page.getByRole('button', { name: 'Publish' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  await expect(page).toHaveURL('/policies/p5');
  await page.getByLabel('Compare with').selectOption('p2');
  await expect(page.getByRole('heading', { name: 'Changes from p2' })).toBeVisible();
  await expect(page.getByText(/same rules/i)).toBeVisible();
});

test('tells reachable, stale and verified apart', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/health');
  await expect(page.getByText('This page reaches Aegis')).toBeVisible();
  await expect(page.getByText('Verified through sequence')).toBeVisible();
  // Only counters above zero count as faults, so a row there always means something.
  await expect(page.getByText('3 calls got an unknown effect. 1 not settled now.')).toBeVisible();
  await expect(page.getByText('Database not reached')).toBeHidden();
  await world(page, '/verification', { status: 'mismatch' });
  await expect(page.getByText(/mismatch/i).first()).toBeVisible({ timeout: 8000 });
  await page.route('**/api/v1/health', (route) => route.abort());
  await expect(page.getByText('Unreachable')).toBeVisible({ timeout: 8000 });
});

/** Answers a health request with what a newer server might send. */
async function changeHealth(page: Page, change: (health: Health) => void) {
  await page.route('**/api/v1/health', async (route) => {
    const response = await route.fetch();
    const health = (await response.json()) as Health;
    change(health);
    await route.fulfill({ response, json: health });
  });
}

test('says when the database needs more space, and only then', async ({ page }) => {
  let full = true;
  await changeHealth(page, (health) => {
    if (full) {
      health.database = {
        size_bytes: 17 * 1024 ** 3,
        space_bytes: 20 * 1024 ** 3,
        needs_space: true,
      };
    }
  });
  await open(page, 'demo-quiet', '/overview');
  const need = page.getByRole('link', { name: /See the health/ });
  await expect(page.getByText('It takes 85 percent of its space.')).toBeVisible();
  await need.click();
  await expect(page.getByText('It takes 17.0 of 20.0 GB.')).toBeVisible();
  full = false;
  await expect(page.getByText('The database needs more space')).toBeHidden({ timeout: 8000 });
});

test('shows a dispatch status that it does not know', async ({ page }) => {
  await changeHealth(page, (health) => {
    health.outdated_integrations = [
      { id: 'lab-tickets', target_label: 'Lab ticket service', tool_set: 'unknown' },
    ];
    health.dispatch.status = 'draining';
  });
  await open(page, 'demo-operator', '/health');
  await expect(page.getByText('draining')).toBeVisible();
  await expect(page.getByText('Aegis sends nothing there until')).toBeVisible();
  await expect(page.getByText('This page does not know this status.')).toBeVisible();
  await expect(page.getByText('This page reaches Aegis')).toBeVisible();
});

test('keeps the header when a page cannot be drawn', async ({ page, expected }) => {
  expected.renderErrors();
  await changeHealth(page, (health) => {
    Object.assign(health, { latency_ms: null });
  });
  await open(page, 'demo-operator', '/health');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('This page cannot be shown');
  await expect(page.getByRole('button', { name: 'Reload the page' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();

  await page.getByRole('link', { name: 'Agents' }).click();
  await expect(page.getByRole('link', { name: 'triage-bot' })).toBeVisible();
  await page.getByRole('link', { name: 'Health' }).click();
  await page.unroute('**/api/v1/health');
  await page.getByRole('button', { name: 'Reload the page' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Health' })).toBeVisible();
});

test('explains in words what an agent may do', async ({ page }) => {
  await open(page, 'demo-developer', agent('triage-bot'));
  const rows = page.locator('.access tbody tr');
  await expect(rows.filter({ hasText: 'Denied' }).first()).toContainText(
    'A rule forbids this agent to close incidents.',
  );
  // Both tools of the other integration.
  await expect(rows.filter({ hasText: 'no_grant' })).toHaveText([
    /No rule allows this/,
    /No rule allows this/,
  ]);
  await expect(rows.filter({ hasText: 'triage-read' })).toContainText('says so.');
});

test('marks a credential that ends soon', async ({ page }) => {
  await open(page, 'demo-operator', '/agents');
  const row = page.getByRole('row').filter({ hasText: 'report-bot' });
  await expect(row).not.toContainText('Ends soon');
  const at = new Date(Date.now() + 90 * 60_000).toISOString();
  await world(page, '/agent/expire', { name: 'report-bot', at });
  await page.reload();
  await expect(row).toContainText('Ends soon');
  await row.getByRole('link').click();
  await expect(page.locator('.credentials')).toContainText('1 h left');
  await expect(page.locator('.credentials')).toContainText('Ends soon');
});

test('stops calling a token active when its time runs out on an open page', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-operator', '/policies');
  const at = new Date(Date.now() + 5 * 60_000).toISOString();
  await world(page, '/agent/expire', { name: 'report-bot', at });
  await page.goto(agent('report-bot'));
  await expect(page.locator('.credentials')).toContainText('left');
  // Both pages are read before the time passes, and shown after it.
  await page.getByRole('link', { name: 'Agents', exact: true }).click();
  const row = page.getByRole('row').filter({ hasText: 'report-bot' });
  await expect(row).toContainText('left');
  await hideServerTime(page);
  await page.route(/\/api\/v1\/agents/, () => undefined);
  await page.clock.fastForward('06:00');
  await expect(row).toContainText('None that works');
  await row.getByRole('link').click();
  await expect(page.locator('.credentials')).toContainText('Expired');
  await expect(page.locator('.credentials')).not.toContainText('Active');
  await expect(page.locator('.credentials')).not.toContainText('left');
});

test('keeps a policy with 100 rules readable', async ({ page }) => {
  await open(page, 'demo-operator', '/policies');
  await world(page, '/policy/large', { rules: 100 });
  await page.goto('/policies/p5');
  await expect(
    page.getByText('100 rules for 34 agents: 34 allow, 33 need a review, 33 deny.'),
  ).toBeVisible();
  const rows = page.locator('.rules tbody tr');
  await expect(rows).toHaveCount(100);
  // The names of the columns stay in view on the way down.
  await rows.last().scrollIntoViewIfNeeded();
  await expect(page.getByRole('columnheader', { name: 'Decision' })).toBeInViewport();

  const find = page.getByLabel('Find rules');
  await find.fill('crew-bot-07 deny');
  await expect(rows).toHaveCount(1);
  await expect(page.getByText('1 of 100 shown')).toBeVisible();
  await find.fill('nobody');
  await expect(page.getByText('No rule matches')).toBeVisible();
  await find.fill('');
  await expect(rows).toHaveCount(100);

  // Many differences are counted first and listed on request.
  await expect(page.getByText(/^106 rules differ. \d+ grant more than before.$/)).toBeVisible();
  await expect(page.locator('.rule-changes')).toBeHidden();
  await page.getByText('Show all 106 changes').click();
  await expect(page.locator('.rule-changes > li')).toHaveCount(106);
});

test('admits that it could not check a publication after a lost answer', async ({
  page,
  expected,
}) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await page.getByLabel('Reason code').first().fill('not_this_agent');
  await page.getByRole('button', { name: 'Preview changes' }).click();
  // The server compares decisions. The agent still gets another reason.
  await expect(page.getByText('Every agent gets the same decision as before.')).toBeVisible();
  await expect(page.getByText(/changed reason code may still change/)).toBeVisible();
  await page.getByRole('button', { name: 'Publish' }).click();
  await page.route('**/api/v1/policies/active', (route) => route.abort());
  await page.route('**/api/v1/policies', async (route) => {
    await route.fetch();
    await route.abort();
  });
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('No agent gets a different decision than before.');
  await dialog.getByRole('button', { name: 'Publish' }).click();
  const notice = page.getByRole('alert').filter({ hasText: 'The answer was lost' });
  await expect(notice).toContainText('may be active now, and that could not be checked');
  await expect(notice).not.toContainText('does not show');
});

test('says what it knows after the answer to a change was lost', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', agent('report-bot'));
  const dialog = page.getByRole('dialog');
  const loseAnswer = () =>
    page.route('**/api/v1/agents/*', async (route) => {
      if (route.request().method() === 'PATCH') await route.fetch();
      await route.abort();
    });
  // The change arrived, and nothing answers after it.
  await loseAnswer();
  await page.getByRole('button', { name: 'Disable agent' }).click();
  await dialog.getByRole('button', { name: 'Disable agent' }).click();
  await expect(dialog.getByRole('alert')).toContainText('that could not be checked');
  await expect(dialog).not.toContainText('The page now shows');

  // Aegis answers again. The same press finds that the change was made.
  await page.unroute('**/api/v1/agents/*');
  expected.refusals(412);
  const said = await listen(page);
  await dialog.getByRole('button', { name: 'Disable agent' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Enable agent' })).toBeVisible();
  await expect.poll(async () => (await said()).join(' ')).toContain('Agent disabled.');
});

test('finds out that a change was made although its answer was lost', async ({
  page,
  expected,
}) => {
  expected.lostRequests();
  await open(page, 'demo-operator', agent('report-bot'));
  await page.route('**/api/v1/agents/*', async (route) => {
    if (route.request().method() !== 'PATCH') return route.continue();
    await route.fetch();
    await route.abort();
  });
  await page.getByRole('button', { name: 'Change owner' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Owner').selectOption({ label: 'ticket-team' });
  await dialog.getByRole('button', { name: 'Change owner' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(page.locator('.page-note')).toContainText('owned by ticket-team');
});

test('asks the same question while the page behind it changes', async ({ page }) => {
  await open(page, 'demo-operator', agent('report-bot'));
  await page.getByRole('button', { name: 'Disable agent' }).click();
  await world(page, '/agent/status', { name: 'report-bot', status: 'disabled' });
  await expect(page.locator('.page-note')).toContainText('Disabled', { timeout: 15_000 });
  await expect(page.getByRole('dialog')).toContainText('Disable this agent?');
});

test('follows what other operators change', async ({ page }) => {
  await open(page, 'demo-analyst', '/policies/p4');
  await expect(page.getByText('Active now.')).toBeVisible();
  const visit = async (path: string) => {
    const other = await page.context().newPage();
    await other.goto(path);
    await expect(other.getByRole('main')).toBeVisible();
    await expect(other.locator('.loading')).toHaveCount(0);
    return other;
  };
  const [one, policies, agents] = await Promise.all([
    visit(agent('report-bot')),
    visit('/policies'),
    visit('/agents'),
  ]);
  await expect(one.locator('.page-note')).toContainText('Active');
  await world(page, '/policy/publish');
  await world(page, '/agent/status', { name: 'report-bot', status: 'disabled' });
  const soon = { timeout: 15_000 };
  await expect(page.getByRole('main').getByText('Replaced by a later revision.')).toBeVisible(soon);
  await expect(one.locator('.page-note')).toContainText('Disabled', soon);
  await expect(policies.getByRole('link', { name: 'p5' })).toBeVisible(soon);
  const row = agents.locator('tbody tr').filter({ hasText: 'report-bot' });
  await expect(row).toContainText('Disabled', soon);
});

test('calls only p1 the first revision', async ({ page }) => {
  await open(page, 'demo-analyst', '/policies');
  await expect(page.getByText(/^Every published revision/)).toBeVisible();
  await world(page, '/policy/publish', { count: 110 });
  await page.goto('/policies');
  await expect(page.getByText(/^The newest 100 revisions/)).toBeVisible();
  await expect(page.getByText(/^Every published revision/)).toHaveCount(0);
  // Older than the list, and the oldest one in it.
  for (const [revision, before] of [
    ['p10', 'p9'],
    ['p15', 'p14'],
  ] as const) {
    await page.goto(`/policies/${revision}`);
    await expect(page.getByRole('heading', { name: `Changes from ${before}` })).toBeVisible();
    await expect(page.getByText('This is the first revision')).toHaveCount(0);
  }
  await page.goto('/policies/p1');
  await expect(page.getByText('This is the first revision')).toBeVisible();
});

test('does not call Aegis unreachable when it answers with an error', async ({
  page,
  expected,
}) => {
  expected.refusals(503);
  // Nothing else on this page asks Aegis for something that still works.
  await open(page, 'demo-quiet', '/health');
  await page.route('**/api/v1/health', (route) =>
    route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
  );
  const fact = page.locator('.fact').filter({ hasText: /^Connection/ });
  await expect(fact).toContainText('Aegis answers, but', { timeout: 10_000 });
  await expect(fact).not.toContainText('Unreachable');
  const banner = page.getByRole('banner');
  await expect(banner).toContainText('Aegis has a fault');
  await expect(banner).not.toContainText('No connection');

  // An answer that Aegis did not write says nothing about Aegis.
  await page.route('**/api/v1/health', (route) => route.fulfill({ body: 'gateway', status: 503 }));
  await expect(fact).toContainText('No usable answer', { timeout: 10_000 });
  await expect(banner).toContainText('No connection');
});

test('does not say that a slow page reaches Aegis', async ({ page }) => {
  await page.clock.install();
  await open(page, 'demo-p2', '/health');
  const fact = page.locator('.fact').filter({ hasText: /^Connection/ });
  await expect(fact).toContainText('This page reaches Aegis');
  await page.route('**/api/v1/health', () => undefined);
  await page.clock.runFor(9000);
  await page.getByRole('link', { name: 'Policies' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Policies' })).toBeVisible();
  await page.clock.runFor(15_000);
  await page.goBack();
  await page.clock.runFor(4000);
  await expect(fact).toContainText('No answer yet');
});

test('finishes a question about an agent when the change arrives late', async ({
  page,
  expected,
}) => {
  expected.lostRequests();
  await open(page, 'demo-operator', agent('report-bot'));
  const dialog = page.getByRole('dialog');
  await page.route('**/api/v1/agents/*', async (route) => {
    if (route.request().method() === 'PATCH') await route.abort();
    else await route.continue();
  });
  await page.getByRole('button', { name: 'Disable agent' }).click();
  await dialog.getByRole('button', { name: 'Disable agent' }).click();
  await expect(dialog.getByRole('alert')).toContainText('It may still arrive.');
  const said = await listen(page);
  await world(page, '/agent/status', { name: 'report-bot', status: 'disabled' });
  await expect(dialog).toHaveCount(0, { timeout: 15_000 });
  await expect(page.getByRole('button', { name: 'Enable agent' })).toBeVisible();
  await expect.poll(async () => (await said()).join(' ')).toContain('Agent disabled.');
});

test('leads to the field that keeps an agent from being registered', async ({ page, expected }) => {
  expected.refusals(409);
  await open(page, 'demo-operator', '/agents');
  await page.getByRole('button', { name: 'Register agent' }).click();
  const dialog = page.getByRole('dialog');
  const register = dialog.getByRole('button', { name: 'Register agent' });
  await register.focus();
  await expect(register).not.toHaveAttribute('aria-disabled');
  await page.keyboard.press('Enter');
  await expect(dialog.getByLabel('Name')).toBeFocused();
  await dialog.getByLabel('Name').fill('triage-bot');
  await register.click();
  await expect(dialog.getByLabel('Owner')).toBeFocused();
  await dialog.getByLabel('Owner').selectOption({ label: 'ticket-team' });
  await dialog.getByLabel('Name').press('Enter');
  await expect(dialog.getByText('That name is in use. Choose another.')).toBeVisible();
  await expect(dialog.getByLabel('Name')).toBeFocused();
});

/** What the page says about the wall in this row. */
const wall = (row: Locator) => row.locator('.way');

test('says what the policy decides for each agent', async ({ page }) => {
  await open(page, 'demo-operator', '/agents');
  const row = (name: string) => page.locator('.agents tbody tr', { hasText: name });
  await expect(row('triage-bot')).toContainText('1 tool allowed');
  await expect(row('triage-bot')).toContainText('lab-tickets');
  await expect(wall(row('triage-bot'))).toHaveAttribute('data-track', 'open');
  await expect(row('resolver-bot')).toContainText('1 tool after review');
  await expect(wall(row('resolver-bot'))).toHaveAttribute('data-track', 'held');
  await expect(row('retired-bot')).toContainText('Disabled');
  await expect(row('retired-bot').locator('.cell-outcome')).toHaveText('None');
  await expect(wall(row('retired-bot'))).toHaveAttribute('data-track', 'stopped');
  // Without a credential that works nothing comes as far as a rule.
  await world(page, '/agent/expire', { name: 'report-bot', at: '2026-01-01T00:00:00Z' });
  await page.reload();
  await expect(row('report-bot')).toContainText('None that works');
  await expect(wall(row('report-bot'))).toHaveAttribute('data-track', 'stopped');
});

test('names a decision it does not know, and the year of an old call', async ({ page }) => {
  await open(page, 'demo-operator', '/health');
  await page.route('**/api/v1/agents', async (route) => {
    const response = await route.fetch();
    const { items } = (await response.json()) as { items: Agent[] };
    const first = items.find((each) => each.name === 'triage-bot');
    if (first) {
      first.last_call_at = `${String(new Date().getUTCFullYear() - 1)}-01-02T12:00:02Z`;
      for (const entry of first.access) entry.verdict.decision = 'allow_with_limits' as 'allow';
    }
    await route.fulfill({ response, json: { items } });
  });
  await page.goto('/agents');
  const row = page.locator('.agents tbody tr', { hasText: 'triage-bot' });
  await expect(row.locator('.cell-gate')).toContainText('with a decision this page does not know');
  await expect(wall(row)).toHaveAttribute('data-track', 'stopped');
  await expect(row.locator('.cell-last')).toContainText(
    `2 Jan ${String(new Date().getUTCFullYear() - 1)}`,
  );
});

test('keeps the wall shut for what is switched off', async ({ page }) => {
  await open(page, 'demo-operator', '/health');
  await page.route('**/api/v1/integrations', async (route) => {
    const response = await route.fetch();
    const { items } = (await response.json()) as { items: Integration[] };
    const read = items[0]?.tools.find((tool) => tool.name === 'incident.get');
    if (read) read.dispatch_enabled = false;
    await route.fulfill({ response, json: { items } });
  });
  await page.goto('/integrations');
  const entry = (name: string) => page.locator('.integration', { hasText: name });
  const lab = entry('Lab ticket service');
  await expect(lab).toContainText('ID in requests lab-tickets');
  await expect(lab).toContainText('Dispatch enabled');
  const read = lab.locator('tbody tr', { hasText: 'incident.get' });
  await expect(read).toContainText('Switched off');
  await expect(wall(read)).toHaveAttribute('data-track', 'stopped');
  await expect(wall(lab.locator('tbody tr', { hasText: 'incident.close' }))).toHaveAttribute(
    'data-track',
    'held',
  );
  const archive = entry('archive-tickets');
  await expect(archive).toContainText('Dispatch disabled on the server. Aegis sends nothing here.');
  await expect(archive.locator('tbody tr')).toHaveCount(2);
  for (const tool of ['incident.close', 'incident.get']) {
    const row = archive.locator('tbody tr', { hasText: tool });
    await expect(wall(row)).toHaveAttribute('data-track', 'stopped');
  }
});

test('shows the first rules in force and leads to all of them', async ({ page }) => {
  await open(page, 'demo-operator', '/policies');
  const rules = page.locator('.rules tbody tr');
  await expect(rules).toHaveCount(6);
  await expect(page.getByRole('link', { name: /^All \d+ rules$/ })).toHaveCount(0);
  await world(page, '/policy/large', { rules: 100 });
  // The page follows the revision that is active now.
  const all = page.getByRole('link', { name: 'All 100 rules' });
  await expect(all).toBeVisible({ timeout: 15_000 });
  await expect(rules).toHaveCount(8);
  await expect(page.locator('.rules-bar')).toContainText('100 rules for');
  await all.click();
  await expect(page).toHaveURL('/policies/p5');
  await expect(rules).toHaveCount(100);
  await page.getByLabel('Find rules').fill('review required');
  await expect(rules.first().locator('.decision')).toHaveText('Review required');
  await expect(rules).not.toHaveCount(100);
});

test('draws no way for a rule that a stricter one overrules', async ({ page }) => {
  await open(page, 'demo-operator', '/health');
  await page.route('**/api/v1/policies/p4', async (route) => {
    const response = await route.fetch();
    const policy = (await response.json()) as Policy;
    const read = policy.document.rules.find((rule) => rule.id === 'triage-read');
    if (read) policy.document.rules.push({ ...read, id: 'z-freeze', effect: 'deny' });
    await route.fulfill({ response, json: policy });
  });
  await page.goto('/policies');
  const row = page.locator('.rules tbody tr', { hasText: 'Never decides' });
  await expect(row).toHaveCount(1);
  await expect(row).toContainText('triage-read');
  await expect(row).toContainText('because z-freeze is stricter');
  await expect(row.locator('.decision')).toHaveText('Allowed');
  await expect(wall(row)).toHaveAttribute('data-track', 'stopped');
  await expect(page.getByText('A deny beats a review, and a review beats an allow.')).toBeVisible();
});

for (const { name, health, track, words } of [
  { name: 'open', health: {}, track: 'open', words: 'Aegis answers the agents.' },
  { name: 'not ready', health: { ready: false }, track: 'stopped', words: 'New calls fail.' },
  ...['frozen', 'awaiting_checkpoint', 'disabled', 'draining'].map((status) => ({
    name: status,
    health: { dispatch: { status, since: null, reason: null } },
    track: 'stopped',
    words: 'Dispatch:',
  })),
]) {
  test(`draws on the health page whether a call can leave: ${name}`, async ({ page }) => {
    await open(page, 'demo-operator', '/agents');
    await world(page, '/health', health);
    await page.goto('/health');
    const drawing = page.locator('.health > .crossing');
    await expect(drawing).toHaveAttribute('data-track', track);
    await expect(drawing).toContainText(words);
    // Requests that wait for a person never got as far as a target.
    await expect(page.locator('.health .beyond')).not.toContainText('Waiting for review');
    await expect(page.locator('.health-inside')).toContainText('nothing sent yet');
  });
}

test('does not draw an open wall from an old answer', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/health');
  const drawing = page.locator('.health > .crossing');
  const line = () =>
    drawing
      .locator('.crossing-way[data-side="inside"]')
      .evaluate((way) => getComputedStyle(way).backgroundImage);
  await expect(drawing).toHaveAttribute('data-track', 'open');
  expect(await line()).not.toContain('repeating');
  await page.route('**/api/v1/**', (route) => route.abort());
  await expect(drawing).toHaveAttribute('data-track', 'stopped', { timeout: 15_000 });
  await expect(drawing).toContainText('When last checked: Ready');
  await expect(drawing).toHaveAttribute('data-old', 'true');
  expect(await line()).toContain('repeating');
  await expect(drawing).not.toContainText('Aegis answers the agents.');
});

test('keeps a long publisher apart from the revision on a phone', async ({ page }) => {
  await open(page, 'demo-operator', '/health');
  await page.route('**/api/v1/policies', async (route) => {
    const response = await route.fetch();
    const list = (await response.json()) as PolicyList;
    for (const item of list.items) item.publisher = 'platform-security-on-call-team-of-the-lab';
    await route.fulfill({ response, json: list });
  });
  await page.goto('/policies');
  const row = page.locator('.policies tbody tr').first();
  await expect(row).toContainText('platform-security');
  for (const width of [320, 360, 390]) {
    await page.setViewportSize({ width, height: 844 });
    const together = await row.evaluate((element) => {
      const boxes = [...element.querySelectorAll('td')].flatMap((cell, index) => {
        const range = document.createRange();
        range.selectNodeContents(cell);
        return [...range.getClientRects()]
          .filter((box) => box.width > 1)
          .map((box) => ({ index, box }));
      });
      return boxes.filter((one) =>
        boxes.some(
          (other) =>
            other.index !== one.index &&
            other.box.left < one.box.right - 1 &&
            other.box.right > one.box.left + 1 &&
            other.box.top < one.box.bottom - 2 &&
            other.box.bottom > one.box.top + 2,
        ),
      ).length;
    });
    expect(together, `${String(width)} px`).toBe(0);
  }
});

test('names the agent whose call has an unknown effect', async ({ page }) => {
  await open(page, 'demo-operator', '/agents');
  const row = (name: string) => page.locator('.gates tbody tr', { hasText: name });
  await expect(row('resolver-bot')).toContainText('1 unknown effect');
  await expect(page.locator('.unknown-of')).toHaveCount(1);
  await page.goto(agent('resolver-bot'));
  await expect(page.locator('.page-head')).toContainText('1 unknown effect');
  await world(page, '/call/settle', { name: 'unknown' });
  await expect(page.locator('.unknown-of')).toHaveCount(0, { timeout: 15_000 });
});

test('confirms nothing with the second press of a double-click', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', agent('triage-bot'));
  const sent: string[] = [];
  await page.route('**/api/v1/**', async (route) => {
    if (route.request().method() === 'GET') return route.fallback();
    sent.push(route.request().url());
    await route.abort();
  });
  await pressAtOnce(page);
  const dialog = page.getByRole('dialog');
  /** The dialog is there, its button was pressed, and nothing happened. */
  const holds = async (name: string) => {
    const button = dialog.locator('.button[data-tried]');
    await expect(button, name).toHaveCount(1);
    await expect(button, name).not.toHaveAttribute('aria-disabled');
    await expect(dialog, name).toBeVisible();
    await dialog.getByRole('button', { name: 'Cancel' }).click();
    await expect(dialog, name).toHaveCount(0);
  };
  for (const name of ['Disable agent', 'Rotate credential']) {
    await page.getByRole('button', { name }).first().click();
    await holds(name);
  }
  await page.goto('/agents');
  await pressAtOnce(page);
  await page.getByRole('button', { name: 'Register agent' }).click();
  await holds('Register agent');

  await page.goto(call('unknown'));
  await pressAtOnce(page);
  await page.getByRole('radio', { name: 'It happened' }).check();
  await page.getByLabel('Receipt reference').fill('rcpt-synthetic-1');
  await page.getByRole('button', { name: 'Continue' }).click();
  await holds('Record the outcome');
  expect(sent).toEqual([]);

  await page.unroute('**/api/v1/**');
  await page.goto('/policies/p2?mode=edit');
  await pressAtOnce(page);
  await page.getByRole('button', { name: 'Preview changes' }).click();
  await page.getByRole('button', { name: 'Publish' }).click();
  await holds('Publish');
  await page.goto('/policies');
  await expect(page.getByRole('link', { name: 'p4' }).first()).toBeVisible();
  await expect(page.getByRole('link', { name: 'p5' })).toHaveCount(0);
  await page.goto(agent('triage-bot'));
  await page.route('**/api/v1/**', async (route) => {
    if (route.request().method() === 'GET') return route.fallback();
    sent.push(route.request().url());
    await route.abort();
  });
  // A moment later the same press counts.
  await page.getByRole('button', { name: 'Disable agent' }).first().click();
  await dialog.getByRole('button', { name: 'Disable agent' }).click();
  await expect.poll(() => sent.length).toBe(1);
});

test('does not close a new token with the second press of a double-click', async ({ page }) => {
  await open(page, 'demo-operator', agent('triage-bot'));
  await page.getByRole('button', { name: 'Rotate credential' }).click();
  const dialog = page.getByRole('dialog');
  const rotate = dialog.getByRole('button', { name: 'Rotate credential' });
  await expect(rotate).not.toHaveAttribute('aria-disabled');
  await pressAtOnce(page);
  await rotate.click();
  const close = dialog.getByRole('button', { name: 'I stored it, close' });
  await expect(close).toHaveAttribute('data-tried', 'true');
  await expect(close).not.toHaveAttribute('aria-disabled');
  await expect(page.getByTestId('agent-token')).toBeVisible();
  await close.click();
  await expect(dialog).toHaveCount(0);
});

test('shows at once that a button cannot be pressed yet', async ({ page }) => {
  await open(page, 'demo-operator', agent('triage-bot'));
  await page.evaluate(() => {
    new MutationObserver(() => {
      if (!document.querySelector('dialog[open] .button[data-soon]')) return;
      document.documentElement.dataset['looked'] = 'ready';
    }).observe(document, { childList: true, subtree: true, attributes: true });
  });
  // The owner is chosen already, so nothing would change.
  await page.getByRole('button', { name: 'Change owner' }).click();
  await expect(
    page.getByRole('dialog').getByRole('button', { name: 'Change owner' }),
  ).toBeDisabled();
  await expect(page.locator('html')).not.toHaveAttribute('data-looked');
});

test('says a new unknown effect inside an open dialog too', async ({
  page,
  context,
  browserName,
}) => {
  let hidden = true;
  await page.route('**/api/v1/calls?state=unknown*', async (route) => {
    const response = await route.fetch();
    const body = (await response.json()) as { items: unknown[] };
    await route.fulfill({ response, json: hidden ? { ...body, items: [] } : body });
  });
  const answered = page.waitForResponse('**/api/v1/calls?state=unknown*');
  await open(page, 'demo-operator', agent('triage-bot'));
  // What the first answer brings is not new.
  await answered;
  await expect(page.getByRole('link', { name: /^Events/ })).toHaveText('Events');
  await page.getByRole('button', { name: 'Disable agent' }).click();
  const spoken = page.getByRole('dialog').locator('[aria-live="polite"]').last();
  await expect(spoken).toHaveText('');
  hidden = false;
  const words = 'A call has an unknown effect. Do not retry it.';
  await expect(spoken).toHaveText(words, { timeout: 15_000 });
  // Only Chromium gives a test the tree that a screen reader reads.
  if (browserName !== 'chromium') return;
  const session = await context.newCDPSession(page);
  const { nodes } = await session.send('Accessibility.getFullAXTree');
  expect(nodes.some((node) => !node.ignored && node.name?.value === words)).toBe(true);
});

test('has a place for the number of found rules before it says one', async ({ page }) => {
  await open(page, 'demo-operator', '/policies');
  await world(page, '/policy/large', { rules: 100 });
  await page.goto('/policies/p5');
  // A role finds only what a screen reader finds.
  const found = page.locator('.rules-bar').getByRole('status');
  await expect(found).toHaveCount(1);
  await expect(found).toHaveText('');
  await page.getByLabel('Find rules').fill('triage');
  await expect(found).toContainText('shown');
});

test('says of the revision on the page whether a removed rule still holds', async ({ page }) => {
  await page.route('**/api/v1/policies/p4', async (route) => {
    const response = await route.fetch();
    const policy = (await response.json()) as Policy;
    const { rules } = policy.document;
    const deny = (id: string, from: string) => {
      const rule = rules.find((each) => each.id === from);
      if (rule) rules.push({ ...rule, id, effect: 'deny', reason: 'on_hold' });
    };
    deny('hold-triage', 'triage-read');
    deny('hold-report', 'report-read');
    await route.fulfill({ response, json: policy });
  });
  await open(page, 'demo-operator', '/policies/p3');
  await page.getByLabel('Compare with').selectOption('p4');
  const change = (id: string) => page.locator('.rule-changes > li', { hasText: id });
  await expect(change('hold-triage')).toContainText('Another rule decides in p3.');
  await expect(change('hold-report')).toContainText('Still denied in p3.');
});

test('does not say that nothing is open now when Aegis stopped answering', async ({
  page,
  expected,
}) => {
  expected.lostRequests();
  await changeHealth(page, (health) => {
    health.calls.unknown = 0;
    health.counters['outcome_unknown'] = 1;
  });
  await open(page, 'demo-operator', '/health');
  const beyond = page.locator('.beyond');
  await expect(beyond).toContainText('1 call got an unknown effect. None is open now.');
  await page.unroute('**/api/v1/health');
  await page.route('**/api/v1/health', (route) => route.abort());
  await expect(beyond).toContainText('None is open when last checked.', { timeout: 15_000 });
  await expect(beyond).not.toContainText('open now');
});

test('says of no unknown effect only what Aegis counted, and when', async ({ page, expected }) => {
  expected.lostRequests();
  await changeHealth(page, (health) => {
    health.calls.unknown = 0;
    health.counters['outcome_unknown'] = 0;
  });
  await open(page, 'demo-operator', '/health');
  const count = page.locator('.beyond').getByText('Aegis counted no new unknown effect');
  await expect(count).toHaveText('Aegis counted no new unknown effect.');
  await page.unroute('**/api/v1/health');
  await page.route('**/api/v1/health', (route) => route.abort());
  await expect(count).toHaveText('Aegis counted no new unknown effect when last checked.', {
    timeout: 15_000,
  });
});

test('says how many calls the times come from, and that no target was asked', async ({ page }) => {
  await changeHealth(page, (health) => {
    health.latency_ms.samples = 50_000;
    health.latency_ms.target = { p50: 0, p95: 0, p99: 0 };
  });
  await open(page, 'demo-operator', '/health');
  const times = page.locator('.latency');
  await expect(times.locator('caption')).toHaveText(
    'Milliseconds, over 50000 calls since Aegis started. Each line covers its newest 2048 at most',
  );
  const target = times.getByRole('row', { name: /^Waiting for the target/ });
  await expect(target).toContainText('No call yet');
  await expect(target).not.toContainText('0.0');
});

test('offers to register an agent only when it knows the agents', async ({ page, expected }) => {
  expected.lostRequests();
  await open(page, 'demo-operator', '/policies');
  await page.route('**/api/v1/agents*', (route) => route.abort());
  await page.goto('/agents');
  const again = page.getByRole('button', { name: 'Try again' });
  await expect(again).toHaveAttribute('data-tone', 'primary');
  const register = page.getByRole('button', { name: 'Register agent' });
  await expect(register).toHaveCount(0);
  await page.unroute('**/api/v1/agents*');
  await again.click();
  await expect(register).toBeVisible();
});

test('starts a revision with what it changed, new rights first', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p4');
  const titles = page.locator('main').getByRole('heading', { level: 2 });
  await expect(titles.first()).toHaveText('Changes from p3');
  await expect(titles.nth(1)).toHaveText('Rules');
  await expect(page.getByText('5 rules differ. 4 grant more than before.')).toBeVisible();
  const marks = await page
    .locator('.rule-changes > li')
    .evaluateAll((all) => all.map((each) => each.textContent.includes('Grants more')));
  expect(marks).toEqual([true, true, true, true, false]);
});

test('says on the health page what is unresolved, also when nothing is', async ({ page }) => {
  await open(page, 'demo-operator', '/health');
  const beyond = page.locator('.beyond');
  await expect(beyond.getByRole('heading').first()).toHaveText('1 unknown effect');
  await expect(beyond).toContainText('Besides, 1 call waits for its answer.');
  await world(page, '/call/settle', { name: 'dispatching' });
  await expect(beyond).toContainText('Every other call that Aegis sent has an outcome.', {
    timeout: 15_000,
  });
  await world(page, '/call/settle', { name: 'unknown' });
  await expect(page.getByText('Nothing unresolved', { exact: true })).toBeVisible({
    timeout: 15_000,
  });
});

/** Opens the draft of a policy that has conditions, limits and a group. */
async function openText(page: Page): Promise<{ area: Locator; text: string }> {
  await open(page, 'demo-operator', '/policies');
  await world(page, '/policy/conditions');
  await page.goto('/policies/p5?mode=edit');
  const area = page.getByLabel('Policy document');
  await expect(area).toBeVisible();
  return { area, text: await area.inputValue() };
}

const previewButton = (page: Page) => page.getByRole('button', { name: 'Preview changes' });
const publishButton = (page: Page) => page.getByRole('button', { name: 'Publish' });

test('says when a rule applies, and claims nothing that depends on the request', async ({
  page,
}) => {
  await open(page, 'demo-operator', '/policies');
  await world(page, '/policy/conditions');
  await page.goto('/policies/p5');
  await expect(
    page.getByText('6 rules for 5 agents: 1 allow, 3 need a review, 1 deny, 1 sets a limit.'),
  ).toBeVisible();
  const rows = page.locator('.rules tbody tr');
  const reads = rows.filter({ hasText: 'assigned-incidents' });
  await expect(reads).toContainText('Group triage');
  await expect(reads).toContainText('report-bot, triage-bot');
  await expect(reads).toContainText(
    'Only if the resource is INC-1042, INC-1043, INC-1044 or 1 more',
  );
  await expect(rows.filter({ hasText: 'hourly-reads' })).toContainText(
    'After 20 calls of one agent within one hour',
  );
  // The list is cut in the table, and one click shows it.
  await expect(reads.getByText('or INC-1045')).toBeHidden();
  await reads.getByText('or 1 more').click();
  await expect(reads.getByText('INC-1044 or INC-1045')).toBeVisible();
  await expect(reads.getByText('or 1 more')).toBeHidden();
  // The limit denies, but not every request, so it takes nothing from the other rule.
  await expect(page.getByText('Never decides')).toHaveCount(0);

  const changes = page.locator('.rule-changes');
  await expect(page.getByText('1 group differs. 4 rules differ.')).toBeVisible();
  await expect(page.getByText('so this list does not say it')).toBeVisible();
  await expect(changes).toContainText('Joined');
  await expect(changes).not.toContainText('Grants more');

  await page.goto('/agents');
  const triage = page.getByRole('row').filter({ hasText: 'triage-bot' });
  await expect(triage).toContainText('1 tool possibly allowed');
  await page.goto(agent('triage-bot'));
  await expect(page.getByText('At most this.')).toHaveCount(1);
});

/** Changes a stored policy on its way to the page. */
async function rewrite(page: Page, revision: string, change: (policy: Policy) => void) {
  await page.route(`**/api/v1/policies/${revision}`, async (route) => {
    const response = await route.fetch();
    const policy = (await response.json()) as Policy;
    change(policy);
    await route.fulfill({ response, json: policy });
  });
}

test('claims nothing about a policy that a later release wrote', async ({ page }) => {
  await open(page, 'demo-operator', '/policies');
  await world(page, '/policy/publish');
  const unknown = page.getByText('This console does not know this version of the policy');
  // Both list the same rules, but the older one says more, in a way that only its release knows.
  await rewrite(page, 'p4', (policy) => {
    Object.assign(policy.document, { schema: 'policy/v3', always_allow: ['triage-bot'] });
    policy.digest = 'f'.repeat(64);
  });
  await page.goto('/policies/p5');
  await expect(unknown).toHaveCount(1);
  await expect(page.getByText('Both revisions have the same rules')).toHaveCount(0);
  await page.unroute('**/api/v1/policies/p4');
  await rewrite(page, 'p5', (policy) => {
    Object.assign(policy.document, {
      schema: 'policy/v3',
      rules: [],
      groups: { crew: { members: 'all' } },
    });
    policy.digest = 'f'.repeat(64);
  });
  await page.reload();
  // The comparison and the rules both say it.
  await expect(unknown).toHaveCount(2);
  await expect(page.getByText('It lists no rules, but it can say more')).toBeVisible();
  await expect(page.getByText('Aegis denies every request while it is active')).toHaveCount(0);
});

test('opens the members of a long group in their place', async ({ page }) => {
  await open(page, 'demo-operator', '/policies');
  await world(page, '/policy/conditions');
  await rewrite(page, 'p5', ({ document, labels }) => {
    document.groups = { triage: Object.keys(labels.agents) };
  });
  await page.goto('/policies/p5');
  const row = page.locator('.rules tbody tr').filter({ hasText: 'hourly-reads' });
  const short = row.getByText(/ and \d+ more$/);
  await expect(short).toBeVisible();
  await expect(row.getByText('triage-bot')).toBeHidden();
  await short.click();
  await expect(row.getByText('triage-bot')).toBeVisible();
  await expect(short).toBeHidden();
});

test('writes the first conditions in the console and publishes them', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await page.getByRole('button', { name: 'Add conditions or limits as text' }).click();
  await expect(page.getByRole('heading', { name: 'Rules' })).toBeFocused();
  const area = page.getByLabel('Policy document');
  const document = JSON.parse(await area.inputValue()) as PolicyDocument;
  expect(document.schema).toBe('policy/v2');
  expect(document.rules).toHaveLength(6);
  const [read] = document.rules.filter((each) => each.id === 'triage-read');
  Object.assign(read ?? {}, {
    kind: 'conditional@1',
    params: { resource: { equals: 'INC-1042' } },
  });
  await area.fill(JSON.stringify(document));

  await previewButton(page).click();
  const changes = page.locator('.editor-summary .decision-changes li');
  await expect(changes).toHaveCount(1);
  await expect(changes).toContainText('Less access: triage-bot using incident.get');
  await expect(changes).toContainText('For example with any other incident_id');
  await publishButton(page).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  await expect(page).toHaveURL('/policies/p5');
  await expect(page.locator('.rules')).toContainText('Only if the resource is INC-1042');
});

test('says which rules have no effect and still lets a person publish', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await page.getByRole('button', { name: 'Add conditions or limits as text' }).click();
  await page.route('**/api/v1/policies/preview', async (route) => {
    const response = await route.fetch();
    const answer = (await response.json()) as PolicyPreview;
    const warnings = [{ path: 'rules[1].tool', code: 'other_connector' }];
    await route.fulfill({ response, json: { ...answer, warnings } });
  });
  await previewButton(page).click();
  const warning = page.locator('.editor-summary .notice', { hasText: 'Some rules have no effect' });
  await expect(warning).toContainText(/Rule 2 \(.+\), tool: This integration does not offer/i);
  await expect(publishButton(page)).toBeEnabled();
});

test('sends a document as it stands there and publishes only what was previewed', async ({
  page,
}) => {
  const { area, text } = await openText(page);
  await expect(publishButton(page)).toBeDisabled();
  // Such a spelling is lost on reading. The server must get the text that a person saw.
  const odd = text.replace('"id": "lab-default"', '"id" :   "lab\\u002ddefault"');
  expect(odd).not.toBe(text);
  await area.fill(odd);
  const bodies: (string | null)[] = [];
  page.on('request', (request) => {
    if (request.method() === 'POST') bodies.push(request.postData());
  });
  await previewButton(page).click();
  await expect(publishButton(page)).toBeEnabled();
  await area.press('End');
  await area.pressSequentially(' ');
  await expect(publishButton(page)).toBeDisabled();
  // Without that edit it is the text that was previewed.
  await area.press('Backspace');
  await publishButton(page).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  await expect(page).toHaveURL('/policies/p6');
  expect(bodies).toEqual(Array(2).fill(`{"document":${odd}}`));
});

test('does not send a document that is no JSON, and says where to look', async ({ page }) => {
  const { area, text } = await openText(page);
  const sent: string[] = [];
  page.on('request', (request) => {
    if (request.method() === 'POST') sent.push(request.url());
  });
  const summary = page.locator('.editor-summary');
  for (const broken of [text.replace('"INC-1045"', '"INC-1045",'), '[]', `${text}, "more": {}`]) {
    await area.fill(broken);
    await previewButton(page).click();
    await expect(summary.getByRole('alert')).toContainText('This document cannot be read');
    await expect(summary).toBeFocused();
    await expect(area).toHaveAttribute('aria-invalid', 'true');
    await expect(publishButton(page)).toBeDisabled();
  }
  expect(sent).toEqual([]);
  await area.fill(text);
  await expect(page.getByRole('alert')).toHaveCount(0);
  await expect(area).not.toHaveAttribute('aria-invalid', 'true');
});

test('names the rule and the part of it that has a problem', async ({ page, expected }) => {
  const { area, text } = await openText(page);
  const document = JSON.parse(text) as PolicyDocument;
  const rules = document.rules.map((each) =>
    each.kind === 'conditional@1'
      ? { ...each, agent_group: 'nobody', params: { arguments: { colour: { equals: 'red' } } } }
      : each,
  );
  await area.fill(JSON.stringify({ ...document, rules }));
  await previewButton(page).click();
  const alert = page.getByRole('alert');
  await expect(alert).toContainText('This policy cannot be published yet');
  await expect(alert).toContainText(
    'Rule 5 (assigned-incidents), group: This document has no group with this name.',
  );
  await expect(alert).toContainText('params.arguments.colour: This tool has no such argument');

  expected.refusals(400);
  await area.fill(text.replace('"tool"', '"tools"'));
  await previewButton(page).click();
  await expect(alert).toContainText('A name is unknown or occurs twice');
  await area.fill(text.replace('"id": "lab-default"', '"id": "lab-default", "id": "lab-default"'));
  await expect(alert).toHaveCount(0);
  await previewButton(page).click();
  await expect(alert).toContainText('A name is unknown or occurs twice');
  await expect(publishButton(page)).toBeDisabled();
});

test('names the place where a document has a name instead of an ID', async ({ page, expected }) => {
  const { area, text } = await openText(page);
  expected.refusals(400);
  const document = JSON.parse(text) as PolicyDocument;
  const [first] = document.rules;
  if (first) first.integration_id = 'INTEGRATION_ID';
  document.groups = { triage: ['triage-bot'] };
  await area.fill(JSON.stringify(document));
  await previewButton(page).click();
  const alert = page.getByRole('alert');
  await expect(alert.getByRole('listitem')).toHaveText([
    /^groups\.triage: This is a name, not an ID\./,
    /^Rule 1 \(.+\), integration: This is a name, not an ID\./,
  ]);
  await expect(publishButton(page)).toBeDisabled();
});

test('keeps an unpublished document and discards it on request', async ({ page }) => {
  const { area, text } = await openText(page);
  await area.fill('{ "not": "finished"');
  await page.getByRole('link', { name: 'Policies', exact: true }).click();
  await page.getByRole('link', { name: 'Continue the draft' }).click();
  await expect(area).toHaveValue('{ "not": "finished"');
  await page.getByRole('button', { name: 'Discard the draft' }).click();
  await expect(area).toHaveValue(text);

  // A draft that began in the form stays text, and goes back to the form without it.
  await page.goto('/policies/p4?mode=revert');
  await page.getByRole('button', { name: 'Add conditions or limits as text' }).click();
  await page.getByRole('link', { name: 'Policies', exact: true }).click();
  await page.getByRole('link', { name: 'Continue the draft' }).click();
  await expect(area).toHaveValue(/policy\/v2/);
  await page.getByRole('button', { name: 'Discard the draft' }).click();
  await expect(area).toHaveCount(0);
  await expect(page.getByLabel('Reason code').first()).toBeVisible();
});

test('tries recent calls under a draft and changes nothing', async ({ page }) => {
  const { area, text } = await openText(page);
  await expect(page.getByRole('button', { name: 'Try recent calls' })).toHaveCount(0);
  const draft = text.replace('"INC-1042"', '"INC-1999"');
  await area.fill(draft);
  await previewButton(page).click();
  const sent = page.waitForRequest('**/api/v1/policies/dry-run');
  await page.getByRole('button', { name: 'Try recent calls' }).click();
  expect((await sent).postData()).toBe(`{"document":${draft}}`);
  const title = page.getByRole('heading', { name: 'How recent calls would be decided' });
  await expect(title).toBeFocused();
  const summary = page.locator('.editor-summary');
  await expect(summary).toContainText(
    /triage-bot using incident\.get on lab-tickets: all \d+ calls/,
  );
  await expect(summary).toContainText(/report-bot using incident\.get on lab-tickets: /);
  await expect(summary).toContainText('0 get more, 1 gets less');
  const entry = page.locator('.decision-changes li').last();
  await expect(entry).toContainText('triage-bot using incident.get on INC-1042');
  await expect(entry).toContainText('Then:');
  await expect(entry).toContainText(/from Allowed\s*to\s*Denied/);
  await expect(publishButton(page)).toBeEnabled();

  // Any edit makes the result useless, as it does with the preview.
  await area.fill(text);
  await expect(title).toHaveCount(0);
  await page.goto('/policies');
  await expect(page.getByRole('heading', { name: 'Rules in force: p5' })).toBeVisible();
});

test('says for each agent which calls it tried, and that older ones were not', async ({ page }) => {
  const { area, text } = await openText(page);
  await area.fill(text.replace('"INC-1042"', '"INC-1999"'));
  await previewButton(page).click();
  const place = { integration: 'lab-tickets', tool: 'incident.get' };
  const examined = [
    { agent: 'triage-bot', ...place, calls: 200, since: '2026-12-25T11:50:00Z', older: true },
    { agent: 'report-bot', ...place, calls: 3, since: '2026-12-01T00:00:00Z', older: false },
    { agent: 'intake-bot', ...place, calls: 0, since: null, older: true },
    { agent: 'resolver-bot', ...place, calls: 0, since: null, older: false },
  ];
  const answer = { same: 203, stricter: 0, wider: 0, calls: [], omitted: 0, examined };
  await page.route('**/api/v1/policies/dry-run', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ json: { ...((await response.json()) as object), ...answer } });
  });
  await page.getByRole('button', { name: 'Try recent calls' }).click();
  const lines = page.locator('.dry-run-examined li');
  await expect(lines).toHaveText([
    /^triage-bot .*: the newest 200 calls, since 25 Dec 2026, 11:50/,
    /^report-bot .*: all 3 calls, since 1 Dec 2026/,
    /^intake-bot .*: none of its newest calls, older ones were not tried$/,
    /^resolver-bot .*: no call yet$/,
  ]);
  const summary = page.locator('.editor-summary');
  await expect(summary).toContainText(
    '203 calls under p5 and under this draft: no decision differs.',
  );
  await expect(summary).toContainText('Older calls, and those that no agent has made yet, are not');

  // A draft can become invalid between the preview and the trial.
  await page.unroute('**/api/v1/policies/dry-run');
  await page.route('**/api/v1/policies/dry-run', async (route) => {
    const response = await route.fetch();
    const none = { ...answer, valid: false, same: 0, examined: [] };
    await route.fulfill({ json: { ...((await response.json()) as object), ...none } });
  });
  await area.fill(text.replace('"INC-1042"', '"INC-1998"'));
  await previewButton(page).click();
  await page.getByRole('button', { name: 'Try recent calls' }).click();
  await expect(summary).toContainText('This draft cannot be tried any more');
});

test('shows which value of a long list changed, and finds each value', async ({ page }) => {
  const { area, text } = await openText(page);
  await area.fill(text.replace('"INC-1045"', '"INC-9999"').replaceAll('triage"', 'constructor"'));
  await previewButton(page).click();
  await publishButton(page).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  await expect(page).toHaveURL('/policies/p6');
  const changes = page.locator('.rule-changes');
  await expect(changes).toContainText('INC-1044 or INC-1045');
  await expect(changes).toContainText('INC-1044 or INC-9999');
  await expect(changes).toContainText(/Removed\s*INC-1045\s*Added\s*INC-9999/);
  await expect(changes).toContainText('Group constructor');
});

test('says that a new permission ends at its limit', async ({ page }) => {
  await open(page, 'demo-operator', '/policies/p4?mode=edit');
  await page.getByRole('button', { name: 'Add conditions or limits as text' }).click();
  const area = page.getByLabel('Policy document');
  const document = JSON.parse(await area.inputValue()) as PolicyDocument;
  const [read] = document.rules.filter((each) => each.id === 'triage-read');
  const rules = document.rules.filter((each) => each !== read);
  await area.fill(JSON.stringify({ ...document, rules }));
  await previewButton(page).click();
  await publishButton(page).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Publish' }).click();
  await expect(page).toHaveURL('/policies/p5');

  await page.goto('/policies/p5?mode=edit');
  const limit = { ...read, id: 'hourly', kind: 'limit@1', effect: 'deny' };
  const limited = [...rules, read, { ...limit, params: { calls: 20, per: 'hour' } }];
  await area.fill(JSON.stringify({ ...document, rules: limited }));
  await previewButton(page).click();
  const change = page.locator('.editor-summary .decision-changes li');
  await expect(change).toHaveCount(1);
  await expect(change).toContainText('More access: triage-bot using incident.get');
  await expect(change).toContainText('Until the limit for one hour is reached');
});

test('says so when a dry run fails, and lets the person try again', async ({ page, expected }) => {
  expected.refusals(503);
  const { area, text } = await openText(page);
  await area.fill(text.replace('"calls": 20', '"calls": 5'));
  await previewButton(page).click();
  const answer = { status: 503, json: { reason: 'storage_unavailable' } };
  await page.route('**/api/v1/policies/dry-run', (route) => route.fulfill(answer));
  const again = page.getByRole('button', { name: 'Try recent calls' });
  await again.click();
  await expect(page.getByText('Aegis cannot reach its database')).toBeVisible();
  await page.unroute('**/api/v1/policies/dry-run');
  await again.click();
  await expect(page.getByText('How recent calls would be decided')).toBeVisible();
  await expect(page.getByText('Aegis cannot reach its database')).toHaveCount(0);
});

test('treats what could not be compared as more access', async ({ page }) => {
  const { area, text } = await openText(page);
  await area.fill(text.replace('"calls": 20', '"calls": 5'));
  await page.route('**/api/v1/policies/preview', async (route) => {
    const answer = (await (await route.fetch()).json()) as PolicyPreview;
    const [change] = answer.changes;
    const unknown = { ...change, example: null, widens: true, after: change?.before };
    await route.fulfill({ json: { ...answer, changes: [unknown] } });
  });
  await previewButton(page).click();
  await expect(page.locator('.decision-changes')).toContainText('Possibly more access: ');
  await expect(page.getByText('too many conditions to compare every request')).toBeVisible();
  await publishButton(page).click();
  await expect(page.getByRole('dialog')).toContainText('Publish and give more access?');
});
