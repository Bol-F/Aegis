import { readdir, readFile } from 'node:fs/promises';
import AxeBuilder from '@axe-core/playwright';
import type { Page, Route } from '@playwright/test';
import {
  agent,
  call,
  comeBack,
  expect,
  open,
  openFromList,
  record,
  resize,
  review,
  test,
  world,
} from './support.ts';

interface Screen {
  name: string;
  persona: string;
  path: string;
  /** What the browser reports as an error, because the test asked for it. */
  refusal?: number;
  act?: (page: Page) => Promise<void>;
}

const screens: Screen[] = [
  { name: 'overview', persona: 'demo-operator', path: '/overview' },
  {
    name: 'overview with everything',
    persona: 'demo-analyst',
    path: '/overview',
    act: async (page) => {
      await world(page, '/verification', { status: 'mismatch' });
      await world(page, '/health', {
        ready: false,
        dispatch: { status: 'awaiting_checkpoint', since: new Date().toISOString(), reason: null },
        outdated_integrations: [
          { id: 'lab-tickets', target_label: 'Lab ticket service', tool_set: 'older' },
        ],
      });
      const at = new Date(Date.now() + 3_600_000).toISOString();
      await world(page, '/agent/expire', { name: 'report-bot', at });
      await page.reload();
      await page.getByRole('heading', { name: '7 things need a person' }).waitFor();
    },
  },
  {
    name: 'overview that is not complete',
    persona: 'demo-p2',
    path: '/overview',
    refusal: 503,
    act: async (page) => {
      await page.route('**/api/v1/health', (route) =>
        route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
      );
      await page.reload();
      await page.getByText('Something that needs a person may be missing here').waitFor();
    },
  },
  { name: 'first steps', persona: 'demo-empty', path: '/overview' },
  {
    name: 'every place to go to',
    persona: 'demo-operator',
    path: '/overview',
    act: async (page) => {
      await page.getByRole('button', { name: 'Go to' }).click();
      await page.getByRole('option').last().waitFor();
    },
  },
  {
    name: 'agents to go to',
    persona: 'demo-operator-hostile',
    path: '/overview',
    act: async (page) => {
      await page.getByRole('button', { name: 'Go to' }).click();
      await page.getByRole('combobox').fill('o');
      await page.getByRole('group', { name: 'Agents' }).waitFor();
    },
  },
  {
    name: 'agents that cannot be read',
    persona: 'demo-operator',
    path: '/overview',
    refusal: 503,
    act: async (page) => {
      await page.route('**/api/v1/agents', (route) =>
        route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
      );
      await page.goto('/agents');
      await page.getByRole('main').getByRole('alert').waitFor();
    },
  },
  {
    name: 'disable dialog',
    persona: 'demo-operator',
    path: agent('triage-bot'),
    act: async (page) => {
      await page.getByRole('button', { name: 'Disable agent' }).click();
      await page.getByRole('dialog').waitFor();
    },
  },
  {
    name: 'policy with 100 rules',
    persona: 'demo-operator',
    path: '/policies',
    act: async (page) => {
      await world(page, '/policy/large', { rules: 100 });
      await page.goto('/policies/p5');
      await page.getByText('Show all 106 changes').click();
    },
  },
  {
    name: 'request example',
    persona: 'demo-developer',
    path: agent('triage-bot'),
    act: (page) => page.getByText('How the agent sends a request').click(),
  },
  { name: 'calls by state', persona: 'demo-operator', path: '/calls?state=unknown' },
  { name: 'calls that ended', persona: 'demo-operator', path: '/calls?state=denied' },
  { name: 'no call in a state', persona: 'demo-empty', path: '/calls' },
  { name: 'events', persona: 'demo-operator', path: '/events' },
  {
    name: 'events with a time range',
    persona: 'demo-operator',
    path: '/events?range=custom',
    act: (page) => page.getByRole('button', { name: 'Filter', exact: true }).click(),
  },
  { name: 'no events', persona: 'demo-empty', path: '/events' },
  {
    name: 'no match so far',
    persona: 'demo-operator',
    path: '/events',
    act: async (page) => {
      await world(page, '/feed/window', { size: 5 });
      await page.goto('/events?decision=require_approval&tool=nothing.here');
      await page.getByText('Nothing matched so far in the newest events').waitFor();
    },
  },
  {
    name: 'a gap below the matches',
    persona: 'demo-operator',
    path: '/events',
    act: async (page) => {
      await world(page, '/events', { count: 1 });
      await world(page, '/feed/window', { size: 3 });
      await page.goto('/events?decision=deny');
      await page
        .locator('.feed-end')
        .getByText(/^Nothing more matched/)
        .waitFor();
    },
  },
  { name: 'denied call', persona: 'demo-operator', path: call('denied') },
  {
    name: 'unknown call',
    persona: 'demo-operator',
    path: call('unknown'),
    act: (page) => page.getByRole('button', { name: 'Show safe event fields' }).click(),
  },
  {
    name: 'settle dialog',
    persona: 'demo-operator',
    path: call('unknown'),
    act: async (page) => {
      await page.getByRole('radio', { name: 'Nothing happened' }).check();
      await page.getByLabel('Receipt reference').fill('rcpt-synthetic-1');
      await page.getByRole('button', { name: 'Continue' }).click();
      await page.getByRole('dialog').waitFor();
    },
  },
  {
    name: 'call with changed evidence',
    persona: 'demo-operator',
    path: call('unknown'),
    act: async (page) => {
      await world(page, '/event/tamper', { call: 'unknown', kind: 'call.permitted' });
      await page.reload();
      await page.getByText('This record and its signed evidence do not agree').waitFor();
    },
  },
  { name: 'hostile overview', persona: 'demo-operator-hostile', path: '/overview' },
  { name: 'hostile call', persona: 'demo-operator-hostile', path: call('hostile') },
  { name: 'hostile events', persona: 'demo-operator-hostile', path: '/events' },
  {
    name: 'hostile calls by state',
    persona: 'demo-operator-hostile',
    path: '/calls?state=pending',
  },
  {
    name: 'hostile calls that ended',
    persona: 'demo-operator-hostile',
    path: '/calls?state=denied',
  },
  { name: 'hostile reviews', persona: 'demo-reviewer-hostile', path: '/approvals' },
  { name: 'hostile agents', persona: 'demo-operator-hostile', path: '/agents' },
  { name: 'hostile integrations', persona: 'demo-operator-hostile', path: '/integrations' },
  { name: 'hostile policy', persona: 'demo-operator-hostile', path: '/policies/p4' },
  {
    name: 'hostile policy editor',
    persona: 'demo-operator-hostile',
    path: '/policies/p4?mode=edit',
  },
  {
    name: 'hostile rejected policy draft',
    persona: 'demo-operator-hostile',
    path: '/policies/p4?mode=edit',
    act: async (page) => {
      const rule = page.getByRole('group', { name: /review-close/ });
      await rule.getByLabel('Decision').selectOption('allow');
      await page.getByRole('button', { name: 'Preview changes' }).click();
      await page.getByRole('alert').waitFor();
    },
  },
  {
    name: 'hostile registration',
    persona: 'demo-operator-hostile',
    path: '/agents',
    act: async (page) => {
      await page.getByRole('button', { name: 'Register agent' }).click();
      await page.getByRole('dialog').waitFor();
    },
  },
  {
    name: 'hostile call beside its list',
    persona: 'demo-operator-hostile',
    path: '/events',
    act: (page) => openFromList(page, 'hostile'),
  },
  {
    name: 'unknown call beside its list',
    persona: 'demo-operator',
    path: '/events',
    act: async (page) => {
      await openFromList(page, 'unknown');
      await page.getByRole('button', { name: 'Show safe event fields' }).click();
    },
  },
  {
    name: 'denied call beside calls by state',
    persona: 'demo-analyst',
    path: '/calls?state=denied',
    act: (page) => openFromList(page, 'denied'),
  },
  {
    name: 'settle dialog beside the list',
    persona: 'demo-operator',
    path: '/calls?state=unknown',
    act: async (page) => {
      await openFromList(page, 'unknown');
      await page.getByRole('radio', { name: 'Nothing happened' }).check();
      await page.getByLabel('Receipt reference').fill('rcpt-synthetic-1');
      await page.getByRole('button', { name: 'Continue' }).click();
      await page.getByRole('dialog').waitFor();
    },
  },
  {
    name: 'events without a check for unknown effects',
    persona: 'demo-operator',
    path: '/events',
    refusal: 503,
    act: async (page) => {
      await page.route('**/api/v1/calls?*', (route) =>
        route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
      );
      await page.reload();
      await page.locator('.pin').getByText('Unknown effects are not checked.').waitFor();
    },
  },
  { name: 'running call', persona: 'demo-operator', path: call('dispatching') },
  { name: 'reconciled call', persona: 'demo-operator', path: call('reconciled') },
  { name: 'reviews', persona: 'demo-reviewer', path: '/approvals' },
  { name: 'open review', persona: 'demo-reviewer', path: review('pending') },
  { name: 'hostile review', persona: 'demo-reviewer-hostile', path: review('pending-hostile') },
  { name: 'used review', persona: 'demo-reviewer', path: review('closed') },
  {
    name: 'vote dialog',
    persona: 'demo-reviewer',
    path: review('pending'),
    act: async (page) => {
      await page.getByRole('radio', { name: 'Approve this exact change' }).check();
      await page.getByLabel('Review reason').selectOption('matches_ticket');
      await page.getByRole('button', { name: 'Continue' }).click();
      await page.getByRole('dialog').waitFor();
    },
  },
  {
    name: 'vote dialog of an ended review',
    persona: 'demo-reviewer',
    path: review('pending'),
    act: async (page) => {
      await page.getByRole('radio', { name: 'Reject request' }).check();
      await page.getByLabel('Review reason').selectOption('wrong_target');
      await page.getByRole('button', { name: 'Continue' }).click();
      await page.getByRole('dialog').waitFor();
      await world(page, '/approval/decide', { name: 'pending', vote: 'approve' });
      await page.getByRole('dialog').getByRole('alert').waitFor();
    },
  },
  {
    name: 'incomplete vote',
    persona: 'demo-reviewer',
    path: review('pending'),
    act: (page) => page.getByRole('button', { name: 'Continue' }).click(),
  },
  { name: 'approved review', persona: 'demo-reviewer', path: review('approved') },
  { name: 'agents', persona: 'demo-operator', path: '/agents' },
  { name: 'agent', persona: 'demo-operator', path: agent('triage-bot') },
  {
    name: 'registration',
    persona: 'demo-operator',
    path: '/agents',
    act: async (page) => {
      await page.getByRole('button', { name: 'Register agent' }).click();
      await page.getByRole('dialog').getByRole('button', { name: 'Register agent' }).click();
    },
  },
  {
    name: 'agent token',
    persona: 'demo-operator',
    path: agent('triage-bot'),
    act: async (page) => {
      await page.getByRole('button', { name: 'Rotate credential' }).click();
      await page.getByRole('dialog').getByRole('button', { name: 'Rotate credential' }).click();
      await page.getByTestId('agent-token').waitFor();
    },
  },
  {
    name: 'integrations',
    persona: 'demo-operator',
    path: '/integrations',
    act: (page) => page.getByText('Connect an MCP client').click(),
  },
  { name: 'policies', persona: 'demo-operator', path: '/policies' },
  {
    name: 'policy',
    persona: 'demo-operator',
    path: '/policies/p4',
    act: (page) => page.getByText('Show the document').click(),
  },
  {
    name: 'rejected policy draft',
    persona: 'demo-operator',
    path: '/policies/p4?mode=edit',
    act: async (page) => {
      const rule = page.getByRole('group', { name: /review-close/ });
      await rule.getByLabel('Decision').selectOption('allow');
      await page.getByRole('button', { name: 'Preview changes' }).click();
      await page.getByRole('alert').waitFor();
    },
  },
  {
    name: 'policies with a draft',
    persona: 'demo-operator',
    path: '/policies/p4?mode=edit',
    act: async (page) => {
      await page.getByLabel('Reason code').first().fill('still_a_draft');
      await page.getByRole('link', { name: 'Policies', exact: true }).click();
      await page.getByText('You have an unpublished draft').waitFor();
    },
  },
  {
    name: 'policy draft that was left',
    persona: 'demo-operator',
    path: '/policies/p4?mode=edit',
    act: async (page) => {
      await page.getByLabel('Reason code').first().fill('still_a_draft');
      await page.getByRole('link', { name: 'Policies', exact: true }).click();
      await page.getByRole('link', { name: 'Continue the draft' }).click();
      await page.getByText('This is your unpublished draft').waitFor();
    },
  },
  {
    name: 'cleared policy draft',
    persona: 'demo-operator',
    path: '/policies/p4?mode=edit',
    act: async (page) => {
      await page.getByLabel('Reason code').first().fill('still_a_draft');
      await page.context().request.post('/api/v1/session', {
        headers: { Origin: new URL(page.url()).origin },
        data: { reader_token: 'demo-lead' },
      });
      await comeBack(page);
      await page.getByText('An unpublished policy draft was cleared', { exact: true }).waitFor();
    },
  },
  {
    name: 'policy with conditions',
    persona: 'demo-operator',
    path: '/policies',
    act: async (page) => {
      await world(page, '/policy/conditions');
      await page.goto('/policies/p5');
      await page.getByText('Show the document').click();
    },
  },
  {
    name: 'agents with conditions',
    persona: 'demo-operator',
    path: '/policies',
    act: async (page) => {
      await world(page, '/policy/conditions');
      await page.goto('/agents');
      await page.getByText('sometimes allowed').first().waitFor();
    },
  },
  {
    name: 'agent with conditions',
    persona: 'demo-operator',
    path: '/policies',
    act: async (page) => {
      await world(page, '/policy/conditions');
      await page.goto(agent('triage-bot'));
      await page.getByText('Only for some requests').waitFor();
    },
  },
  {
    name: 'policy draft as text that cannot be read',
    persona: 'demo-operator',
    path: '/policies',
    act: async (page) => {
      await world(page, '/policy/conditions');
      await page.goto('/policies/p5?mode=edit');
      await page.getByLabel('Policy document').fill('{ "schema": ');
      await page.getByRole('button', { name: 'Preview changes' }).click();
      await page.getByRole('alert').waitFor();
      for (const more of ['an example', 'the IDs']) await page.getByText(`Show ${more}`).click();
    },
  },
  {
    name: 'dry run',
    persona: 'demo-operator',
    path: '/policies',
    act: async (page) => {
      await world(page, '/policy/conditions');
      await page.goto('/policies/p5?mode=edit');
      const text = page.getByLabel('Policy document');
      await text.fill((await text.inputValue()).replace('"INC-1042"', '"INC-1999"'));
      await page.getByRole('button', { name: 'Preview changes' }).click();
      await page.getByRole('button', { name: 'Try recent calls' }).click();
      await page.getByText('How recent calls would be decided').waitFor();
    },
  },
  { name: 'health', persona: 'demo-operator', path: '/health' },
  { name: 'unavailable page', persona: 'demo-reviewer', path: '/health' },
  { name: 'unknown address', persona: 'demo-operator', path: '/nothing' },
  { name: 'missing call', persona: 'demo-operator', path: call('none'), refusal: 404 },
  { name: 'no reviews', persona: 'demo-empty', path: '/approvals' },
  { name: 'no agents', persona: 'demo-empty', path: '/agents' },
  { name: 'no integrations', persona: 'demo-empty', path: '/integrations' },
  { name: 'health without an event', persona: 'demo-empty', path: '/health' },
  {
    name: 'ended session',
    persona: 'demo-operator',
    path: '/agents',
    act: async (page) => {
      await world(page, '/session/end');
      await comeBack(page);
      await page.getByText('Your session ended').waitFor();
    },
  },
];

/** Every page that shows data, for the states before and without an answer. */
const dataPages = [
  '/overview',
  '/events',
  '/calls?state=unknown',
  call('unknown'),
  '/approvals',
  review('pending'),
  '/agents',
  agent('triage-bot'),
  '/integrations',
  '/policies',
  '/policies/p4',
  '/health',
];

/** Of these, the ones that ask again by themselves. */
const livePages = [
  '/overview',
  '/events',
  '/calls?state=unknown',
  call('unknown'),
  '/approvals',
  review('pending'),
  '/health',
  // Something about these can still change, so they ask less often.
  call('denied'),
  '/agents',
  agent('triage-bot'),
  '/integrations',
  '/policies',
  '/policies/p4',
];

const isData = (url: URL) =>
  url.pathname.startsWith('/api/v1/') && !/\/(me|session)$/.test(url.pathname);

async function expectToFit(page: Page) {
  for (const width of [360, 768, 1440]) {
    await resize(page, width, 900);
    const wide = await page.evaluate(
      () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
    );
    expect(wide, `${page.url()} at ${String(width)} px`).toBe(0);
  }
}

async function expectNoViolations(page: Page) {
  const { violations } = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
    .analyze();
  const found = violations.map((violation) => ({
    rule: violation.id,
    nodes: violation.nodes.map((node) => node.failureSummary),
  }));
  expect(found).toEqual([]);
}

for (const colorScheme of ['light', 'dark'] as const) {
  test.describe(`in the ${colorScheme} theme`, () => {
    test.use({ colorScheme });

    test('axe finds nothing on sign-in', async ({ page }) => {
      await page.goto('/');
      await page.getByLabel('Reader token').waitFor();
      await expectNoViolations(page);
    });

    for (const { name, persona, path, refusal, act } of screens) {
      test(`axe finds nothing on ${name}`, async ({ page, expected }) => {
        if (refusal !== undefined) expected.refusals(refusal);
        await open(page, persona, path);
        await act?.(page);
        await expectNoViolations(page);
      });
    }

    test('axe finds nothing on pages that load', async ({ page }) => {
      // It opens every page, and axe needs a while for each.
      test.slow();
      await open(page, 'demo-lead-hostile', '/events');
      await page.route(isData, () => undefined);
      for (const path of dataPages) {
        await page.goto(path);
        await page.getByRole('banner').waitFor();
        await page.locator('main .loading').first().waitFor();
        await expectNoViolations(page);
        await expectToFit(page);
      }
    });

    test('axe finds nothing on pages that failed', async ({ page, expected }) => {
      // It opens every page, and axe needs a while for each.
      test.slow();
      expected.refusals(503);
      await open(page, 'demo-lead-hostile', '/events');
      await page.route(isData, (route) =>
        route.fulfill({ json: { reason: 'storage_unavailable' }, status: 503 }),
      );
      for (const path of dataPages) {
        await page.goto(path);
        const main = page.getByRole('main');
        await expect(main.getByRole('alert').first()).toBeVisible();
        await expect(main.getByRole('button', { name: 'Try again' }).first()).toBeVisible();
        await expectNoViolations(page);
        await expectToFit(page);
      }
    });

    for (const [fate, end] of [
      ['loads', () => undefined],
      ['failed', (route: Route) => route.fulfill({ json: {}, status: 503 })],
      ['lost the connection', (route: Route) => route.abort()],
    ] as const) {
      test(`axe finds nothing on a call that ${fate} beside its list`, async ({
        page,
        expected,
      }) => {
        expected.refusals(503);
        expected.lostRequests();
        await open(page, 'demo-operator', '/events');
        await page.route(isData, end);
        await openFromList(page, 'denied');
        const shown = page.getByRole('region', { name: 'Open call' });
        await expect(
          fate === 'loads' ? shown.locator('.loading') : shown.getByRole('alert'),
        ).toBeVisible();
        await expectNoViolations(page);
        await expectToFit(page);
      });
    }

    test('axe finds nothing on pages that lost the connection', async ({ page, expected }) => {
      // It opens every page, and axe needs a while for each.
      test.slow();
      expected.lostRequests();
      await open(page, 'demo-lead-hostile', '/events');
      // All at once, because each page notices the loss only with its next request.
      const pages = await Promise.all(
        livePages.map(async (path) => {
          const live = await page.context().newPage();
          await live.goto(path);
          await expect(live.locator('.loading')).toHaveCount(0);
          await live.route(isData, (route) => route.abort());
          return live;
        }),
      );
      for (const live of pages) {
        await expect(live.getByRole('banner')).toContainText('No connection', { timeout: 20_000 });
        await expect(live.getByRole('main')).toContainText('Aegis did not answer');
        await expectNoViolations(live);
        await expectToFit(live);
      }
    });
  });
}

test('counts no timer of any page as a person', async ({ page }) => {
  // It opens every page and then waits for the slowest timer.
  test.slow();
  await open(page, 'demo-lead', '/events');
  await Promise.all(
    livePages.map(async (path) => {
      const live = await page.context().newPage();
      await live.goto(path);
      await expect(live.getByRole('heading', { level: 1 })).toBeVisible();
      await expect(live.locator('.loading')).toHaveCount(0);
      await live.waitForLoadState('networkidle');
      const sent = record(live);
      // Longer than the slowest of these timers.
      await live.waitForTimeout(11_000);
      // Two numbers are asked for on every page. The rest is the page's own.
      const own = sent.filter(
        (each) =>
          !each.path.startsWith('/approvals?') &&
          each.path !== '/calls?state=unknown&order=oldest&limit=100',
      );
      if (path !== '/approvals') expect(own.length, path).toBeGreaterThan(0);
      expect(
        sent.filter((each) => !each.background),
        path,
      ).toEqual([]);
    }),
  );
});

test('axe finds nothing on a narrow screen with the menu open', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Menu' }).click();
  await expectNoViolations(page);
  await page.getByRole('link', { name: 'Health' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Health' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Health' })).toBeHidden();
});

test('keeps every page readable with wider letters, words and lines', async ({ page }) => {
  await open(page, 'demo-lead-hostile', '/events');
  for (const [path, beside] of [
    ...[...dataPages, '/calls?state=failed'].map((each) => [each, null] as const),
    ['/events', 'unknown'],
    ['/events', 'closed'],
  ] as const) {
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto(path);
    if (beside !== null) await openFromList(page, beside);
    await expect(page.locator('.loading')).toHaveCount(0);
    // The distances of WCAG 1.4.12. A sheet made by a script passes the page policy.
    await page.evaluate(() => {
      const sheet = new CSSStyleSheet();
      sheet.replaceSync(
        '* { line-height: 1.5 !important; letter-spacing: 0.12em !important; word-spacing: 0.16em !important }',
      );
      document.adoptedStyleSheets = [sheet];
    });
    for (const width of [320, 390, 768, 1024, 1280]) {
      await resize(page, width, 900);
      const wide = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      );
      expect.soft(wide, `${path} at ${String(width)} px`).toBe(0);
      // Text that runs over its neighbour does not make the page wider.
      const over = await page.evaluate(() =>
        [...document.querySelectorAll('.ledger-entry')].filter((entry) => {
          // What stands beside and below the time: the text of the event and its check.
          const around = [
            ...[...entry.querySelectorAll('.ledger-body > *')].flatMap((part) => {
              const range = document.createRange();
              range.selectNodeContents(part);
              return [...range.getClientRects()];
            }),
            ...[...entry.querySelectorAll('.ledger-check')].map((part) =>
              part.getBoundingClientRect(),
            ),
          ];
          return [...entry.querySelectorAll('.ledger-time > *')].some((part) => {
            const box = part.getBoundingClientRect();
            return around.some((other) => {
              const beside = box.right <= other.left + 1 || box.left >= other.right - 1;
              return !beside && box.top < other.bottom - 1 && box.bottom > other.top + 1;
            });
          });
        }),
      );
      expect.soft(over, `the evidence of ${path} at ${String(width)} px`).toHaveLength(0);
      // The rail clips what does not fit, and nobody can scroll it sideways.
      const cut = await page.evaluate(() => {
        const rail = document.querySelector('.rail')?.getBoundingClientRect();
        if (rail === undefined || rail.width === 0) return [];
        return [...document.querySelectorAll('.rail nav a, .account-name, .account .button')]
          .filter((part) => {
            const walker = document.createTreeWalker(part, NodeFilter.SHOW_TEXT);
            const boxes: DOMRect[] = [];
            for (let node = walker.nextNode(); node; node = walker.nextNode()) {
              if (node.parentElement?.closest('.visually-hidden')) continue;
              const range = document.createRange();
              range.selectNodeContents(node);
              boxes.push(...range.getClientRects());
            }
            return boxes.some((box) => box.right > rail.right || box.left < rail.left);
          })
          .map((part) => part.textContent);
      });
      expect.soft(cut, `the rail of ${path} at ${String(width)} px`).toEqual([]);
    }
  }
});

for (const { name, persona, path, refusal, act } of screens) {
  test(`${name} fits every width`, async ({ page, expected }) => {
    if (refusal !== undefined) expected.refusals(refusal);
    await open(page, persona, path);
    await act?.(page);
    // At 320 a page of 1280 pixels is read at 400 percent.
    for (const width of [320, 360, 390, 768, 1024, 1440, 1920]) {
      await resize(page, width, 900);
      const wide = await page.evaluate(() => {
        const limit = document.documentElement.clientWidth;
        return {
          page: document.documentElement.scrollWidth - limit,
          // Clipped or overlapping text does not make the page scroll.
          parts: [...document.querySelectorAll('main *, dialog *')]
            .filter((element) => element.getBoundingClientRect().right > limit + 1)
            .filter((element) => !element.closest('pre'))
            // A drawing is cut at its own edge, and Firefox adds the ends of its lines.
            .filter((element) => !element.parentElement?.closest('svg'))
            .map((element) => element.className || element.tagName),
        };
      });
      expect(wide, `${String(width)} px`).toEqual({ page: 0, parts: [] });
    }
  });
}

for (const colorScheme of ['light', 'dark'] as const) {
  test(`colors only a confirmed effect as confirmed in the ${colorScheme} theme`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme });
    await open(page, 'demo-reviewer', '/approvals');
    const colorOf = (form: string) =>
      page
        .locator(`.decided .glyph[data-form="${form}"]`)
        .first()
        .evaluate((glyph) => {
          const { color, borderColor, backgroundColor, fill, stroke } = getComputedStyle(glyph);
          return { color, borderColor, backgroundColor, fill, stroke };
        });
    const done = await colorOf('done');
    const undone = await colorOf('undone');
    expect(Object.values(undone)).not.toContain(done.color);
    expect(undone.color).not.toBe(done.color);
  });
}

test('renders hostile labels as text everywhere', async ({ page }) => {
  await open(page, 'demo-lead-hostile', '/events');
  const literal = '<img src=x onerror=alert(1)>';
  for (const path of [
    '/events',
    '/calls?state=pending',
    call('hostile'),
    '/approvals',
    review('pending-hostile'),
    '/agents',
    agent(literal),
    '/integrations',
  ]) {
    await page.goto(path);
    await expect(
      page.getByRole('main').getByText(literal).filter({ visible: true }).first(),
    ).toBeVisible();
    await expect(page.locator('img, script:not([src]), [onerror]')).toHaveCount(0);
  }
  // The overview names the request that expires first, so make it the hostile one.
  for (const name of ['pending', 'pending-soon', 'pending-own']) {
    await world(page, '/approval/decide', { name, vote: 'reject' });
  }
  await page.goto('/overview');
  await expect(page.locator('.open-items').getByText(literal).first()).toBeVisible();
  await expect(page.locator('img, script:not([src]), [onerror]')).toHaveCount(0);
  await page.goto('/events');
  await expect(
    page.getByRole('main').getByText('ops\\u{202E}txt.exe').filter({ visible: true }).first(),
  ).toBeVisible();
  expect(await page.locator('body').innerText()).not.toContain('\u202E');
});

test('shows where the keyboard is', async ({ page, browserName }) => {
  await open(page, 'demo-operator', '/events');
  await page.keyboard.press('Shift+Tab');
  await page.goto('/events');
  await expect(page.getByRole('table')).toBeVisible();
  const skip = page.getByRole('link', { name: 'Skip to content' });
  // Tab stops at no link in WebKit. In Safari that is a setting of the person.
  if (browserName === 'webkit') await skip.focus();
  else await page.keyboard.press('Tab');
  await expect(skip).toBeFocused();
  await expect(skip).toBeInViewport();
  await page.keyboard.press('Enter');
  await expect(page.locator('#main')).toBeFocused();
  // Without links, only the three buttons of the page are left.
  const stops = browserName === 'webkit' ? 3 : 9;
  for (let count = 0; count < stops; count += 1) {
    await page.keyboard.press('Tab');
    const visible = await page.evaluate(() => {
      const element = document.activeElement;
      if (!element) return false;
      const own = getComputedStyle(element);
      const cover = getComputedStyle(element, '::after');
      return [own, cover].some(
        (style) => style.outlineStyle !== 'none' && style.outlineWidth !== '0px',
      );
    });
    expect(visible).toBe(true);
  }
});

test('ships nothing that the page policy forbids, and no mock', async ({ page }) => {
  const response = await page.goto('/');
  expect(response?.headers()['content-security-policy']).toContain("default-src 'none'");
  const html = (await response?.text()) ?? '';
  expect(html).not.toMatch(/<style|style=|<script(?![^>]*\bsrc=)|https?:/);

  const assets = new URL('../../cmd/aegis/assets/dist/assets/', import.meta.url);
  const files = await readdir(assets);
  expect(files.some((file) => file.endsWith('.map'))).toBe(false);
  for (const file of files.filter((each) => /\.(js|css)$/.test(each))) {
    const text = await readFile(new URL(file, assets), 'utf8');
    expect(text).not.toMatch(/__mock|demo-operator|sourceMappingURL|url\(["']?(data|https?):/);
  }
});
