import type { Locator, Page } from '@playwright/test';
import {
  agent,
  brokenRows,
  call,
  expect,
  open,
  openFromList,
  resize,
  review,
  test,
  world,
  type Expected,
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

test('cuts off no name of a column', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await openFromList(page, 'closed');
  for (const path of [null, '/events', '/calls?state=unknown', '/agents', '/policies']) {
    if (path !== null) await page.goto(path);
    await page.locator('.feed tbody tr').first().waitFor();
    for (const width of [1920, 1440, 1280, 1024, 768]) {
      // Below that, the open call takes the place of the list.
      if (path === null && width < 1024) continue;
      await page.setViewportSize({ width, height: 900 });
      const cut = await page.locator('.feed thead').evaluate((head) =>
        [...head.querySelectorAll('th')]
          .filter((name) => {
            const words = document.createRange();
            words.selectNodeContents(name.firstChild ?? name);
            const [box, text] = [name.getBoundingClientRect(), words.getBoundingClientRect()];
            return box.width > 1 && text.right > box.right + 0.5;
          })
          .map((name) => name.textContent),
      );
      expect(cut, `${path ?? 'beside a call'} at ${String(width)} px`).toEqual([]);
    }
  }
});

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
      const boxes = [...document.querySelectorAll('.rail-menu a, .menu-button, .go-to')]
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
  // Two fields stand side by side from 384 pixels.
  for (const width of [320, 360, 375, 385, 390, 412]) {
    await page.setViewportSize({ width, height: 844 });
    const cut = await page.locator('.filters select').evaluateAll((selects) => {
      const pen = document.createElement('canvas').getContext('2d');
      return (selects as HTMLSelectElement[]).flatMap((select) => {
        const style = getComputedStyle(select);
        const text = select.selectedOptions[0]?.text ?? '';
        if (!pen) return ['No canvas'];
        // Linux rounds each letter to a whole pixel, which adds up to half of one. A
        // hundred times as large, the rounding no longer counts on any system.
        const size = parseFloat(style.fontSize) * 100;
        pen.font = `${style.fontWeight} ${String(size)}px ${style.fontFamily}`;
        const widest = pen.measureText(text).width / 100 + text.length / 2;
        const room =
          select.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight);
        return widest > room ? [`${text}: ${widest.toFixed(1)} of ${room.toFixed(1)}`] : [];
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
  await open(page, 'demo-reviewer', review('pending'));
  await page.getByRole('button', { name: 'Decide', exact: true }).click();
  await page.getByRole('radio', { name: 'Reject request' }).check();
  await page.getByLabel('Review reason').selectOption({ index: 1 });
  await page.evaluate(() => {
    window.scrollTo(0, 200);
  });
  const scrolled = () => page.evaluate(() => window.scrollY);
  const before = await scrolled();
  expect(before).toBeGreaterThan(100);
  const button = page.getByRole('button', { name: 'Continue' });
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
    // WebKit has no such mode, and says so.
    test.skip(!(await page.evaluate(() => CSS.supports('forced-color-adjust', 'none'))));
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

/** How far the middle of a dialog is from the middle of the window, and its top from the edge. */
const aside = (page: Page) =>
  page.getByRole('dialog').evaluate((dialog) => {
    const { left, right, top, bottom } = dialog.getBoundingClientRect();
    return {
      across: Math.abs(left + right - document.documentElement.clientWidth) / 2,
      down: Math.abs(top + bottom - window.innerHeight) / 2,
      top,
    };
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
      const { across, down, top } = await aside(page);
      expect(across, `${String(width)} px`).toBeLessThanOrEqual(1);
      // The list below its field gets shorter, so this one hangs from the top.
      if (name === 'Go to') expect(top, `${String(width)} px`).toBeCloseTo(96, 0);
      else expect(down, `${String(width)} px`).toBeLessThanOrEqual(1);
    }
  });
}

test('fills an empty page to its edges, with two sides on a large screen', async ({ page }) => {
  await open(page, 'demo-empty', '/agents');
  for (const path of ['/agents', '/approvals', '/integrations', '/nowhere']) {
    await page.goto(path);
    const state = page.locator('.page-state');
    await expect(state).toBeVisible();
    // The page that loads has the same frame, and the empty one replaces it.
    await expect(state.locator('.loading')).toHaveCount(0);
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      const gaps = await state.evaluate((element) => {
        const box = element.getBoundingClientRect();
        const main = document.querySelector('main')?.getBoundingClientRect();
        return [box.left - (main?.left ?? 0), (main?.right ?? 0) - box.right];
      });
      expect(gaps, `${path} at ${String(width)} px`).toEqual([0, 0]);
      const ground = await state.evaluate((element) => getComputedStyle(element).backgroundImage);
      if (width === 1440) expect(ground, path).toContain('linear-gradient');
      else expect(ground, path).toBe('none');
    }
  }
});

/** Everything that draws a line, and whether the line is dashed. */
const lines = (page: Page) =>
  page.locator('.way, .journey, .crossing-way, .crossing-wall, .station-track').evaluateAll((all) =>
    all.flatMap((part) =>
      [null, '::before', '::after']
        .map((piece) => getComputedStyle(part, piece).backgroundImage)
        .filter((image) => image !== 'none')
        .map((image) => ({
          dashed: image.includes('repeating'),
          unsure:
            part.closest(
              '[data-track="unconfirmed"], [data-onward="unconfirmed"], [data-arrival="unconfirmed"], [data-old="true"]',
            ) !== null,
        })),
    ),
  );

test('dashes a line only where nobody knows what became of a call', async ({ page }) => {
  await open(page, 'demo-lead', '/events');
  for (const path of [
    '/events',
    call('unknown'),
    call('denied'),
    '/approvals',
    review('pending'),
    '/agents',
    agent('triage-bot'),
    '/integrations',
    '/policies',
    '/health',
  ]) {
    await page.goto(path);
    await page.locator('.way, .crossing, .passage').first().waitFor();
    const found = await lines(page);
    expect(found.length, path).toBeGreaterThan(0);
    expect(
      found.filter(({ dashed, unsure }) => dashed && !unsure),
      path,
    ).toEqual([]);
    // Before the wall Aegis knows what happened.
    const before = await page
      .locator('.way, .crossing-way[data-side="inside"]')
      .evaluateAll((all) => all.map((way) => getComputedStyle(way).backgroundImage));
    expect(
      before.filter((image) => image.includes('repeating')),
      path,
    ).toEqual([]);
  }
  await page.goto('/events');
  await page.locator('.way[data-track="unconfirmed"]').first().waitFor();
  expect((await lines(page)).filter(({ dashed }) => dashed).length).toBeGreaterThan(1);
});

for (const [width, height] of [
  [1920, 1080],
  [1440, 900],
  [1024, 768],
] as const) {
  test(`ends the buttons of a page with the page at ${String(width)}`, async ({ page }) => {
    await page.setViewportSize({ width, height });
    await open(page, 'demo-operator', '/agents');
    for (const path of ['/agents', agent('triage-bot'), '/policies', '/policies/p4']) {
      await page.goto(path);
      const last = page.locator('.page-actions > :last-child');
      await last.waitFor();
      const [button, state] = [
        await last.boundingBox(),
        await page.locator('.tenant').boundingBox(),
      ];
      const end = (box: typeof button) => Math.round((box?.x ?? 0) + (box?.width ?? 0));
      expect(end(button), path).toBe(end(state));
      expect(button?.y ?? 0, path).toBeGreaterThan((state?.y ?? 0) + (state?.height ?? 0));
    }
  });
}

/** Where the wall begins, read from the picture, because no element is the wall. */
async function wallAt(page: Page, expected: Expected): Promise<number> {
  expected.picture();
  const picture = (await page.screenshot()).toString('base64');
  return page.evaluate(async (data) => {
    const image = new Image();
    image.src = `data:image/png;base64,${data}`;
    await image.decode();
    const canvas = document.createElement('canvas');
    [canvas.width, canvas.height] = [image.width, image.height];
    const paint = canvas.getContext('2d', { willReadFrequently: true });
    if (!paint) throw new Error('no canvas');
    paint.fillStyle = getComputedStyle(document.documentElement).getPropertyValue('--wall');
    paint.fillRect(0, 0, 1, 1);
    const wall = [...paint.getImageData(0, 0, 1, 1).data];
    paint.drawImage(image, 0, 0);
    const main = document.querySelector('main')?.getBoundingClientRect().left ?? 0;
    for (let x = Math.ceil(main) + 1; x < image.width; x += 1) {
      const { data: column } = paint.getImageData(x, 0, 1, image.height);
      let found = 0;
      for (let at = 0; at < column.length; at += 4) {
        if (wall.every((part, index) => Math.abs(part - (column[at + index] ?? 0)) < 6)) found += 1;
      }
      if (found > image.height / 5) return x;
    }
    return -1;
  }, picture);
}

test('keeps the wall in one place on every page of rules and reviews', async ({
  page,
  expected,
}) => {
  await open(page, 'demo-lead', '/health');
  for (const width of [1920, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    const places: number[] = [];
    for (const path of [
      '/agents',
      agent('triage-bot'),
      '/integrations',
      '/policies',
      '/health',
      '/approvals',
      review('pending'),
    ]) {
      await page.goto(path);
      await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
      await expect(page.locator('.loading')).toHaveCount(0);
      places.push(await wallAt(page, expected));
    }
    expect(places[0]).toBeGreaterThan(width / 2);
    expect(new Set(places).size, `${String(width)}: ${places.join(', ')}`).toBe(1);
  }
});

test('breaks no name of the demo in the middle, and draws no wall without a target', async ({
  page,
}) => {
  await open(page, 'demo-lead', '/policies');
  for (const path of ['/events', '/approvals', '/policies', '/policies/p4', '/integrations']) {
    await page.goto(path);
    const names = page.locator('.rules td .untrusted, .rules td .code, .rule-changes .untrusted');
    if (path.startsWith('/policies')) await expect(names.first()).toBeVisible();
    await expect(page.locator('.feed tbody tr').first()).toBeVisible();
    // The rows of a list that loads have no names.
    await expect(page.locator('.placeholder')).toHaveCount(0);
    if (path === '/events' || path === '/approvals')
      await expect(page.locator('.feed td .untrusted[data-short]').first()).toBeVisible();
    for (const width of [390, 700, 832, 844, 900, 932, 1000, 1100, 1280, 1440]) {
      await resize(page, width, 800);
      // Also a long name with wide letters ends before the next text.
      const over = await page.locator('.feed td .untrusted[data-short]').evaluateAll((all) => {
        const before = all.map((name) => name.textContent);
        for (const name of all) name.textContent = 'commerce-admin';
        const far = all.map((name) => {
          const cell = name.closest('td');
          const next = cell?.nextElementSibling;
          const [here, there] = [cell, next].map((each) => each?.getBoundingClientRect());
          const beside = here && there && Math.abs(here.top - there.top) < 1;
          const gap = next ? parseFloat(getComputedStyle(next).paddingInlineStart) : 0;
          const end = beside ? there.left + gap - 2 : innerWidth;
          return name.getBoundingClientRect().right - end;
        });
        all.forEach((name, at) => {
          name.textContent = before[at] ?? '';
        });
        return far.flatMap((by, at) => (by > 0 ? [`${String(before[at])} by ${String(by)}`] : []));
      });
      expect(over, `${path} at ${String(width)} px`).toEqual([]);
      const broken = await names.evaluateAll((all) =>
        all.flatMap((name) => {
          const range = document.createRange();
          range.selectNodeContents(name);
          const lines = new Set([...range.getClientRects()].map((box) => Math.round(box.bottom)));
          return lines.size > 1 ? [name.textContent] : [];
        }),
      );
      expect(broken, `${path} at ${String(width)} px`).toEqual([]);
      // Below the last fact, a narrow page would show a piece of the wall.
      const stubs = await page.locator('.integration > .gate-page').evaluateAll((pages) =>
        pages.map((each) => {
          const facts = each.querySelector('.gate-facts');
          const whole = facts?.getBoundingClientRect().width === each.getBoundingClientRect().width;
          return whole
            ? each.getBoundingClientRect().bottom - facts.getBoundingClientRect().bottom
            : 0;
        }),
      );
      expect(
        stubs.filter((height) => height > 1),
        `${path} at ${String(width)} px`,
      ).toEqual([]);
    }
  }
});

test('says what a value is either above its column or beside it', async ({ page }) => {
  await open(page, 'demo-lead', '/approvals');
  for (const path of ['/approvals', '/agents', '/policies']) {
    await page.goto(path);
    await expect(page.locator('.narrow-only').first()).toBeAttached();
    await expect(page.locator('.loading')).toHaveCount(0);
    for (const width of [390, 700, 844, 880, 920, 960, 1024, 1280]) {
      await resize(page, width, 800);
      const wrong = await page.locator('.narrow-only').evaluateAll((words) =>
        words.flatMap((word) => {
          const cell = word.closest('td');
          const title = word.closest('table')?.querySelectorAll('thead th')[cell?.cellIndex ?? -1];
          // On a phone the whole head is clipped, and on a tablet each title.
          const above = [title, title?.closest('thead')].every(
            (part) => part && getComputedStyle(part).clipPath === 'none',
          );
          const beside = getComputedStyle(word).display !== 'none';
          return above === beside ? [cell?.textContent] : [];
        }),
      );
      expect(wrong, `${path} at ${String(width)} px`).toEqual([]);
    }
  }
});

test('names the target in words where a phone has no room for the wall', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-operator', '/health');
  for (const path of ['/agents', agent('triage-bot'), '/policies']) {
    await page.goto(path);
    const row = page.locator('.gates tbody tr').first();
    await expect(row.locator('.cell-outcome'), path).toHaveText('at lab-tickets');
    await expect(row.locator('.way').first(), path).toBeHidden();
    // Nothing is squeezed into a strip beside the rest.
    const [line, cell] = [await row.boundingBox(), await row.locator('td').first().boundingBox()];
    expect((cell?.width ?? 0) / (line?.width ?? 1), path).toBeGreaterThan(0.6);
  }
});

test('marks a row that opens something, where there is room', async ({ page }) => {
  await open(page, 'demo-operator', '/agents');
  const sign = () =>
    page
      .locator('.grid tbody tr')
      .first()
      .locator('td')
      .last()
      .evaluate((cell) => getComputedStyle(cell, '::after').content);
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect.poll(sign).not.toBe('none');
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(sign).toBe('none');
});

test('keeps the wall of a call where it is from call to call', async ({ page }) => {
  await open(page, 'demo-operator', call('denied'));
  const wall = async () =>
    (await page.locator('.passage-side[data-side="outside"]').boundingBox())?.x ?? Number.NaN;
  const place = await wall();
  for (const name of ['unknown', 'pending', 'closed']) {
    await page.goto(call(name));
    await page.locator('.passage').waitFor();
    expect(await wall(), name).toBeCloseTo(place, 0);
  }
});

test('shows the way out at every height of a laptop', async ({ page }) => {
  // This person has the most pages.
  await open(page, 'demo-lead', '/overview');
  const button = page.getByRole('button', { name: 'Sign out' });
  for (const height of [900, 800, 768, 720, 650, 600]) {
    await page.setViewportSize({ width: 1280, height });
    await expect(button, `${String(height)} px`).toBeInViewport({ ratio: 1 });
  }
});

test('keeps the words of the sign-in clear of its drawing', async ({ page }) => {
  await page.goto('/');
  await expect(page.locator('.poster-calls')).toBeVisible();
  for (const [width, height] of [
    [900, 700],
    [912, 1368],
    [1024, 768],
    [1024, 1366],
    [1280, 400],
    [1280, 720],
    [1440, 900],
    [1920, 750],
    [1920, 1080],
    [2560, 1300],
    [390, 844],
    [320, 640],
  ] as const) {
    await page.setViewportSize({ width, height });
    const covered = await page.evaluate(() => {
      const shown = (selector: string) =>
        [...document.querySelectorAll(selector)].filter((each) => each.checkVisibility());
      const lines = shown('.poster-calls path').flatMap((path) => {
        // Each stroke of a drawing without its ends, which lie far outside.
        const matrix = (path as SVGPathElement).getScreenCTM();
        const strokes = (path.getAttribute('d') ?? '').matchAll(
          /M(-?\d+)[ ]?(-?\d+)([HVhv])(-?\d+)/g,
        );
        return [...strokes].map(([, x = '', y = '', way = '', to = '']) => {
          const end = {
            H: [Number(to), Number(y)],
            V: [Number(x), Number(to)],
            h: [Number(x) + Number(to), Number(y)],
            v: [Number(x), Number(y) + Number(to)],
          }[way] ?? [0, 0];
          const at = (px: number, py: number) => new DOMPoint(px, py).matrixTransform(matrix ?? {});
          const [one, two] = [at(Number(x), Number(y)), at(end[0] ?? 0, end[1] ?? 0)];
          return [
            Math.min(one.x, two.x) - 4,
            Math.max(one.x, two.x) + 4,
            Math.min(one.y, two.y) - 4,
            Math.max(one.y, two.y) + 4,
          ] as const;
        });
      });
      return shown('.poster > p').flatMap((words) => {
        const range = document.createRange();
        range.selectNodeContents(words);
        return [...range.getClientRects()].flatMap((box) =>
          lines
            .filter(
              ([left, right, top, bottom]) =>
                box.left < right && box.right > left && box.top < bottom && box.bottom > top,
            )
            .map(() => words.textContent),
        );
      });
    });
    expect(covered, `${String(width)} by ${String(height)}`).toEqual([]);
  }
});

test('meets the wall of the rows with the wall above them', async ({ page }) => {
  await open(page, 'demo-operator', '/overview');
  for (const width of [320, 390, 768, 900, 1024, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    const [above, below] = await page.locator('.latest table').evaluate((table) => {
      const left = (selector: string) =>
        table.querySelector(selector)?.getBoundingClientRect().left ?? -1;
      return [left('thead .cell-outcome'), left('tbody .cell-outcome')];
    });
    expect(Math.abs(above - below), `${String(width)} px`).toBeLessThanOrEqual(1);
  }
});

test('lets no row show above the names of the columns', async ({ page }) => {
  for (const [persona, path] of [
    ['demo-operator', '/policies/p4'],
    ['demo-operator', agent('triage-bot')],
  ] as const) {
    await open(page, persona, path);
    await page.setViewportSize({ width: 390, height: 500 });
    const head = page.locator('.gates thead');
    await head.evaluate((element) => {
      window.scrollTo(0, element.getBoundingClientRect().bottom + 60);
    });
    await expect(head).not.toBeInViewport();
    await page.context().clearCookies();
    await page.setViewportSize({ width: 1280, height: 800 });
  }
});
