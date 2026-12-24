import type { Locator, Page } from '@playwright/test';
import {
  agent,
  brokenRows,
  call,
  expect,
  open,
  openFromList,
  review,
  test,
  world,
} from './support.ts';

// What stands where, at sizes between the usual ones and with the settings of a
// reader. A page can pass every other check and still cover its own text.

/** The distances of WCAG 1.4.12. A sheet made by a script passes the page policy. */
async function widenText(page: Page): Promise<void> {
  await page.evaluate(() => {
    const sheet = new CSSStyleSheet();
    sheet.replaceSync(
      '* { line-height: 1.5 !important; letter-spacing: 0.12em !important; word-spacing: 0.16em !important }',
    );
    document.adoptedStyleSheets = [sheet];
  });
}

/** The lines of text in `one` that lie over a line of text in `other`. */
async function meetings(page: Page, one: string, other: string): Promise<string[]> {
  return page.evaluate(
    ([first, second]) => {
      const lines = (query: string) =>
        [...document.querySelectorAll(query)].flatMap((element) => {
          const range = document.createRange();
          range.selectNodeContents(element);
          const boxes = [...range.getClientRects()].filter((box) => box.width > 1);
          return boxes.map((box) => ({ box, text: element.textContent }));
        });
      const others = lines(second);
      return lines(first)
        .filter(({ box }) =>
          others.some(
            ({ box: next }) =>
              box.right > next.left + 1 &&
              box.left < next.right - 1 &&
              box.bottom > next.top + 3 &&
              box.top < next.bottom - 3,
          ),
        )
        .map(({ text }) => text);
    },
    [one, other] as const,
  );
}

const top = async (part: Locator) => (await part.boundingBox())?.y ?? Number.NaN;

for (const beside of [null, 'denied']) {
  test(`breaks no word of a row at any width${beside === null ? '' : ' beside a call'}`, async ({
    page,
  }) => {
    await open(page, 'demo-operator', '/events');
    if (beside !== null) await openFromList(page, beside);
    for (let width = beside === null ? 320 : 1000; width <= 1960; width += 40) {
      await page.setViewportSize({ width, height: 900 });
      expect.soft(await brokenRows(page), `${String(width)} px`).toEqual({ broken: [], over: [] });
    }
  });
}

test('keeps the names of the pages apart at 400 percent', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  for (const [width, height] of [
    [320, 256],
    [390, 300],
    [450, 360],
  ] as const) {
    await page.setViewportSize({ width, height });
    const size = `${String(width)} by ${String(height)}`;
    const { over, together } = await page.evaluate(() => {
      const boxes = [...document.querySelectorAll('.rail-menu a, .menu-button')]
        .map((each) => each.getBoundingClientRect())
        .filter((box) => box.width > 1)
        .sort((one, other) => one.left - other.left);
      return {
        over: document.documentElement.scrollWidth - document.documentElement.clientWidth,
        together: boxes.filter((box, at) => box.left < (boxes[at - 1]?.right ?? 0) - 1).length,
      };
    });
    expect(over, size).toBe(0);
    expect(together, size).toBe(0);
  }
});

test('covers no text beside the title with the buttons of a phone', async ({ page }) => {
  const check = async (name: string) => {
    for (const width of [320, 360, 390, 480, 768]) {
      await page.setViewportSize({ width, height: 844 });
      const covered = await page.evaluate(() => {
        const range = document.createRange();
        const note = document.querySelector('.page-note');
        if (note) range.selectNodeContents(note);
        const texts = [...range.getClientRects()].filter((box) => box.width > 1);
        return [...document.querySelectorAll('.list-bar .page-actions button')].filter((button) => {
          const box = button.getBoundingClientRect();
          return texts.some(
            (text) =>
              text.right > box.left &&
              text.left < box.right &&
              text.bottom > box.top &&
              text.top < box.bottom,
          );
        }).length;
      });
      expect.soft(covered, `${name} at ${String(width)} px`).toBe(0);
    }
  };
  await open(page, 'demo-operator', '/events?range=24h');
  await expect(page.locator('.feed-count')).toContainText('since');
  await check('the range');
  await page.goto('/events');
  await page.getByRole('button', { name: 'Pause updates' }).click();
  await world(page, '/events', { count: 12 });
  await expect(page.locator('.feed-paused')).toHaveText('Paused. 12 newer events wait.');
  await check('the pause');
});

test('moves no row when something new waits', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Pause updates' }).click();
  const row = page.locator('.feed tbody tr').first();
  const before = await top(row);
  await world(page, '/events', { count: 1 });
  await expect(page.getByRole('button', { name: 'Show 1 new event' })).toBeVisible();
  expect(Math.abs((await top(row)) - before)).toBeLessThan(1);
});

test('keeps wide letters inside their boxes', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await openFromList(page, 'unknown');
  await expect(page.locator('.choices')).toBeVisible();
  await widenText(page);
  for (const width of [1000, 1280, 1536, 1920]) {
    await page.setViewportSize({ width, height: 900 });
    const over = await page.locator('.choice').evaluateAll((choices) =>
      choices
        .filter((choice) => {
          const range = document.createRange();
          range.selectNodeContents(choice);
          return range.getBoundingClientRect().right > choice.getBoundingClientRect().right;
        })
        .map((choice) => choice.textContent),
    );
    expect(over, `${String(width)} px`).toEqual([]);
  }
  await page.setViewportSize({ width: 320, height: 900 });
  // That the data is synthetic stands last in its line, and nothing may cut it off.
  const tenant = page.locator('.tenant');
  await expect(tenant).toContainText('synthetic data');
  expect(await tenant.evaluate((line) => line.scrollWidth - line.clientWidth)).toBe(0);
});

for (const persona of ['demo-operator', 'demo-reviewer', 'demo-developer']) {
  test(`shows the whole name of ${persona} in the rail with wide letters`, async ({ page }) => {
    await open(page, persona, '/');
    await expect(page.locator('.account-name')).toContainText(persona);
    await widenText(page);
    const cut = await page.locator('.account-name').evaluate((name) => {
      const range = document.createRange();
      range.selectNodeContents(name);
      const rail = name.closest('.rail')?.getBoundingClientRect();
      return [...range.getClientRects()].some(
        (box) => !rail || box.left < rail.left || box.right > rail.right,
      );
    });
    expect(cut).toBe(false);
  });
}

test('prints no time over a name on a small phone', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 900 });
  await open(page, 'demo-operator', '/events');
  await expect(page.locator('.feed tbody')).toContainText('demo-operator');
  expect(await meetings(page, '.feed tbody .cell-agent', '.feed tbody .cell-time')).toEqual([]);
  await widenText(page);
  expect(await meetings(page, '.feed tbody .cell-agent', '.feed tbody .cell-time')).toEqual([]);
});

test('shows the whole value of each filter on a phone', async ({ page }) => {
  await open(
    page,
    'demo-operator',
    '/events?agent=resolver-bot&tool=incident.close&decision=require_approval&range=24h',
  );
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  for (const width of [320, 360, 375, 390, 412]) {
    await page.setViewportSize({ width, height: 844 });
    const cut = await page.locator('.filters select').evaluateAll((selects) => {
      const pen = document.createElement('canvas').getContext('2d');
      return (selects as HTMLSelectElement[]).flatMap((select) => {
        const style = getComputedStyle(select);
        const text = select.selectedOptions[0]?.text ?? '';
        if (!pen) return ['No canvas'];
        pen.font = `${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
        const room =
          select.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
        return pen.measureText(text).width > room ? [text] : [];
      });
    });
    expect(cut, `${String(width)} px`).toEqual([]);
  }
});

test('puts each label beside the first line of its value', async ({ page }) => {
  await open(page, 'demo-operator', '/health');
  for (const path of ['/health', call('unknown'), call('pending'), call('denied')]) {
    await page.goto(path);
    await expect(page.locator('.fact').first()).toBeVisible();
    const off = await page.locator('.fact').evaluateAll((facts) => {
      const middle = (element: Element | null) => {
        if (!element) return Number.NaN;
        const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
        for (let node = walker.nextNode(); node; node = walker.nextNode()) {
          if (!node.textContent?.trim() || node.parentElement?.closest('.visually-hidden'))
            continue;
          const range = document.createRange();
          range.selectNodeContents(node);
          const [line] = range.getClientRects();
          if (line) return line.top + line.height / 2;
        }
        return Number.NaN;
      };
      return facts
        .filter(
          (fact) =>
            Math.abs(middle(fact.querySelector('dt')) - middle(fact.querySelector('dd'))) > 1.5,
        )
        .map((fact) => fact.textContent);
    });
    expect(off, path).toEqual([]);
  }
});

test('stays where it was when a dialog closes', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 700 });
  await open(page, 'demo-operator', '/agents');
  await expect(page.locator('main table')).toBeVisible();
  await page.evaluate(() => {
    window.scrollTo(0, 200);
  });
  const scrolled = () => page.evaluate(() => window.scrollY);
  const before = await scrolled();
  expect(before).toBeGreaterThan(100);
  const button = page.getByRole('button', { name: 'Register agent' });
  const box = await button.boundingBox();
  await page.mouse.click((box?.x ?? 0) + 10, (box?.y ?? 0) + 10);
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(button).toBeFocused();
  expect(await scrolled()).toBe(before);
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`keeps signs and marks in forced colors on ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ forcedColors: 'active', colorScheme });
    await open(page, 'demo-operator', '/events');
    await openFromList(page, 'unknown');
    const shapes = page.locator('.feed .glyph:has(.glyph-cut)');
    expect(await shapes.count()).toBeGreaterThan(3);
    // The browser paints both parts in one color unless the page asks it not to,
    // and that leaves a blank diamond, disc or square.
    const blank = await shapes.evaluateAll(
      (all) =>
        all.filter((shape) => {
          const own = getComputedStyle(shape);
          const cut = shape.querySelector('.glyph-cut');
          const sign = cut === null ? own.color : getComputedStyle(cut).stroke;
          return own.getPropertyValue('forced-color-adjust') !== 'none' || sign === own.color;
        }).length,
    );
    expect(blank).toBe(0);
    const { mark, ground } = await page
      .locator('.feed tr[data-open="true"] .cell-time')
      .evaluate((cell) => ({
        mark: getComputedStyle(cell, '::before').backgroundColor,
        ground: getComputedStyle(document.body).backgroundColor,
      }));
    expect(mark).not.toBe(ground);
    for (const current of ['.rail nav a[aria-current]', '.view[aria-current]']) {
      await expect(page.locator(current)).toHaveCSS('text-decoration-line', 'underline');
    }
  });
}

/** How far the middle of a dialog is from the middle of the window. */
const aside = (page: Page) =>
  page.getByRole('dialog').evaluate((dialog) => {
    const { left, right } = dialog.getBoundingClientRect();
    return Math.abs(left + right - document.documentElement.clientWidth) / 2;
  });

for (const { name, persona, path, opener } of [
  { name: 'Register agent', persona: 'demo-operator', path: '/agents', opener: 'Register agent' },
  {
    name: 'Disable agent',
    persona: 'demo-operator',
    path: agent('triage-bot'),
    opener: 'Disable agent',
  },
  { name: 'Go to', persona: 'demo-reviewer', path: review('pending'), opener: 'Go to' },
]) {
  test(`puts the dialog of ${name} in the middle`, async ({ page }) => {
    await open(page, persona, path);
    await page.getByRole('button', { name: opener }).click();
    await expect(page.getByRole('dialog')).toBeVisible();
    for (const width of [360, 1024, 1920]) {
      await page.setViewportSize({ width, height: 800 });
      expect(await aside(page), `${String(width)} px`).toBeLessThanOrEqual(1);
    }
  });
}

test('keeps the two sides of a page that is empty, up to its edges', async ({ page }) => {
  await open(page, 'demo-empty', '/agents');
  for (const path of ['/agents', '/approvals', '/integrations', '/nowhere']) {
    await page.goto(path);
    const state = page.locator('.page-state');
    await expect(state).toBeVisible();
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      const gaps = await state.evaluate((element) => {
        const box = element.getBoundingClientRect();
        const main = document.querySelector('main')?.getBoundingClientRect();
        return [box.left - (main?.left ?? 0), (main?.right ?? 0) - box.right];
      });
      expect(gaps, `${path} at ${String(width)} px`).toEqual([0, 0]);
    }
  }
});
