import type { Page } from '@playwright/test';
import { agent, call, expect, idOf, open, record, review, test } from './support.ts';

// The quick way to a page, an agent or a call from the keyboard.

const box = (page: Page) => page.getByRole('combobox', { name: /call ID$/ });
const options = (page: Page) => page.getByRole('dialog').getByRole('option');
const chosen = (page: Page) => page.getByRole('dialog').getByRole('option', { selected: true });
/** The place is ready once the keyboard is in it. */
async function press(page: Page, keys = 'Control+k'): Promise<void> {
  await page.keyboard.press(keys);
  await expect(box(page)).toBeFocused();
}

test('goes to a page with the keyboard alone', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await press(page);
  await expect(options(page)).toHaveCount(9);
  // Nothing is chosen yet, so Enter goes nowhere.
  await expect(chosen(page)).toHaveCount(0);
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL('/events');
  await page.keyboard.type('hea');
  await expect(chosen(page)).toHaveText('Health');
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL('/health');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.getByRole('heading', { level: 1, name: 'Health' })).toBeFocused();
  await page.goBack();
  await expect(page).toHaveURL('/events');
});

test('moves through the places with the arrows, and around the end', async ({ page }) => {
  await open(page, 'demo-operator', '/overview');
  await press(page);
  await page.keyboard.press('ArrowUp');
  await expect(chosen(page)).toHaveText('Calls waiting for a reviewer');
  await page.keyboard.press('ArrowDown');
  await expect(chosen(page)).toHaveText('Overview');
  await page.keyboard.press('ArrowDown');
  await expect(chosen(page)).toHaveText('Events');
  const active = await box(page).getAttribute('aria-activedescendant');
  await expect(chosen(page)).toHaveAttribute('id', active ?? '');
  await expect(box(page)).toBeFocused();
});

test('goes to an agent by a part of its name', async ({ page }) => {
  await open(page, 'demo-operator', '/health');
  await press(page);
  await page.keyboard.type('TRIAGE');
  await expect(chosen(page)).toContainText('triage-bot');
  await expect(chosen(page)).toContainText('Owned by demo-developer');
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(agent('triage-bot'));
});

test('opens a call by its whole ID, and says so for a part of one', async ({ page }) => {
  await open(page, 'demo-operator', '/health');
  await press(page);
  const id = idOf('call:unknown');
  await box(page).fill(id.slice(0, 8));
  await expect(options(page)).toHaveCount(0);
  await expect(page.getByRole('dialog').getByRole('status')).toContainText('Paste all 36');
  await box(page).fill(`  ${id} `);
  await expect(chosen(page)).toHaveText(id);
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(call('unknown'));
  await expect(page.getByText('Effect unknown').first()).toBeVisible();
});

test('gives the focus back when it is closed, also after a press on its button', async ({
  page,
}) => {
  await open(page, 'demo-operator', '/events');
  const filter = page.getByRole('button', { name: 'Filter', exact: true });
  await filter.focus();
  await press(page);
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(filter).toBeFocused();
  const button = page.getByRole('button', { name: 'Go to' });
  await button.click();
  await expect(box(page)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(button).toBeFocused();
});

test('never opens over another dialog', async ({ page }) => {
  await open(page, 'demo-operator', agent('triage-bot'));
  await page.getByRole('button', { name: 'Disable agent' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(1);
  await page.keyboard.press('Control+k');
  await expect(page.getByRole('dialog')).toHaveCount(1);
  await expect(page.getByRole('dialog')).toHaveAccessibleName('Disable this agent?');
});

test('asks for the names of agents only when it is open', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  const sent = record(page);
  const asked = () => sent.filter(({ path }) => path === '/agents').length;
  await page.waitForTimeout(500);
  expect(asked()).toBe(0);
  await press(page);
  await expect.poll(asked).toBe(1);
});

test('offers a reviewer only what a reviewer can open', async ({ page }) => {
  await open(page, 'demo-reviewer', review('pending'));
  const sent = record(page);
  await press(page);
  await expect(options(page)).toHaveText(['Reviews']);
  await box(page).fill('bot');
  await expect(options(page)).toHaveCount(0);
  await expect(page.getByText('Nothing you can open has this name.')).toBeVisible();
  expect(sent.filter(({ path }) => path === '/agents')).toEqual([]);
});

test('still goes to pages and calls when the agents cannot be read', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-operator', '/events');
  await page.route('**/api/v1/agents', (route) =>
    route.fulfill({ status: 503, json: { reason: 'storage_unavailable' } }),
  );
  await press(page);
  await box(page).fill('po');
  await expect(chosen(page)).toHaveText('Policies');
  await expect(page.getByText('Aegis could not list the agents.')).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL('/policies');
});

test('shows a hostile name as text', async ({ page }) => {
  await open(page, 'demo-operator-hostile', '/events');
  await press(page);
  await box(page).fill('img');
  await expect(chosen(page)).toContainText('<img src=x onerror=alert(1)>');
  await expect(page.locator('main img, dialog img')).toHaveCount(0);
});

test('is in reach on a phone, beside the pages', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Go to' }).click();
  await expect(box(page)).toBeFocused();
  await box(page).fill('pol');
  await options(page).first().click();
  await expect(page).toHaveURL('/policies');
});

/** Answers with the agents of this session, and with others in front of them. */
const others = (page: Page, names: () => string[], wait = 0) =>
  page.route('**/api/v1/agents', async (route) => {
    const response = await route.fetch();
    const { items } = (await response.json()) as { items: { id: string; name: string }[] };
    const extra = names().map((name) => ({ ...items[0], id: `agent-${name}`, name }));
    if (wait > 0) await page.waitForTimeout(wait);
    await route.fulfill({ response, json: { items: [...extra, ...items] } });
  });

test('can be closed without a keyboard, and keeps the page', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-operator', '/events?decision=deny');
  const dialog = page.getByRole('dialog');
  const button = page.getByRole('button', { name: 'Go to' });
  await button.click();
  await expect(box(page)).toBeFocused();
  await dialog.getByRole('button', { name: 'Close' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(button).toBeFocused();
  await button.click();
  await expect(box(page)).toBeFocused();
  // A press that only ends beside it marked some text.
  const field = await box(page).boundingBox();
  await page.mouse.move((field?.x ?? 0) + 60, (field?.y ?? 0) + 20);
  await page.mouse.down();
  await page.mouse.move(5, 5);
  await page.mouse.up();
  await expect(dialog).toBeVisible();
  await page.mouse.click(5, 5);
  await expect(dialog).toHaveCount(0);
  await expect(page).toHaveURL('/events?decision=deny');
});

test('says that a name is missing only after a current answer', async ({ page, expected }) => {
  expected.refusals(503);
  await open(page, 'demo-operator', '/agents');
  await page.getByRole('link', { name: 'Health' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Health' })).toBeVisible();
  const status = page.getByRole('dialog').getByRole('status');
  await others(page, () => ['new-bot'], 1000);
  await press(page);
  await box(page).fill('new-bot');
  await expect(status).toHaveText('Loading the agents');
  await expect(chosen(page)).toContainText('new-bot');
  await box(page).fill('no-such-bot');
  await expect(status).toHaveText('Nothing you can open has this name.');
  await page.keyboard.press('Escape');
  await page.unroute('**/api/v1/agents');
  await page.route('**/api/v1/agents', (route) =>
    route.fulfill({ status: 503, json: { reason: 'storage_unavailable' } }),
  );
  await press(page);
  await box(page).fill('newer-bot');
  await expect(status).toHaveText(
    'Aegis could not list the agents again. A new one may be missing here.',
  );
});

test('keeps the chosen agent when a new name arrives above it', async ({ page, expected }) => {
  expected.refusals(404);
  let names = ['deploy-bot', 'mail-bot'];
  await others(page, () => names, 700);
  await open(page, 'demo-operator', '/agents');
  await page.getByRole('link', { name: 'Health' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Health' })).toBeVisible();
  names = ['deploy-bot', 'evil-bot', 'mail-bot'];
  await press(page);
  await box(page).fill('l-bot');
  await expect(chosen(page)).toContainText('mail-bot');
  const before = await box(page).getAttribute('aria-activedescendant');
  await expect(options(page).first()).toContainText('evil-bot');
  await expect(chosen(page)).toContainText('mail-bot');
  expect(await box(page).getAttribute('aria-activedescendant')).toBe(before);
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL('/agents/agent-mail-bot');
});

test('shows the chosen place after more is typed in a scrolled list', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 600 });
  await others(page, () => Array.from({ length: 12 }, (_, at) => `prevent-${String(at)}`));
  await open(page, 'demo-operator', '/health');
  await press(page);
  await page.keyboard.type('e');
  await expect(options(page).filter({ hasText: 'prevent-0' })).toBeVisible();
  await page.keyboard.press('ArrowUp');
  await page.keyboard.type('n');
  await expect(chosen(page)).toHaveText('Events');
  await expect(chosen(page)).toBeInViewport({ ratio: 1 });
});

test('keeps its keys from the browser, on every keyboard', async ({ page }) => {
  await open(page, 'demo-operator', '/events');
  await page.evaluate(() => {
    const seen: boolean[] = [];
    Object.assign(window, { seen });
    window.addEventListener('keydown', (event) => {
      if (event.code === 'KeyK') seen.push(event.defaultPrevented);
    });
  });
  await press(page);
  // Pressed again, the browser would open a search of its own.
  await page.keyboard.press('Control+k');
  await expect(box(page)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page.evaluate(() => {
    document.body.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: 'л',
        code: 'KeyK',
        ctrlKey: true,
        bubbles: true,
        cancelable: true,
      }),
    );
  });
  await expect(box(page)).toBeFocused();
  expect(await page.evaluate(() => (window as unknown as { seen: boolean[] }).seen)).toEqual([
    true,
    true,
    true,
  ]);
});

test('leaves the keyboard on the page when what had it is gone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Menu' }).click();
  await page.getByRole('link', { name: 'Health' }).focus();
  await press(page);
  await page.keyboard.press('Escape');
  await expect(page.getByRole('heading', { level: 1 })).toBeFocused();

  // Going back is an answer too, and it closes the dialog.
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.getByRole('link', { name: 'Agents' }).click();
  await page.getByRole('link', { name: 'triage-bot' }).focus();
  await press(page);
  await page.goBack();
  await expect(page).toHaveURL('/events');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.locator('main :focus, main:focus')).toHaveCount(1);
  await page.goForward();
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('keeps the keyboard in the field', async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 600 });
  await open(page, 'demo-operator', '/events');
  await press(page);
  await page.getByRole('dialog').getByText('Pages', { exact: true }).click();
  await expect(box(page)).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(page.getByRole('listbox')).not.toBeFocused();
});

test('promises no call where calls cannot be opened', async ({ page }) => {
  await open(page, 'demo-quiet', '/agents');
  await page.keyboard.press('Control+k');
  const field = page.getByRole('combobox', { name: 'Page or agent', exact: true });
  await expect(field).toBeFocused();
  await field.fill(idOf('call:unknown').slice(0, 8));
  await expect(page.getByRole('dialog').getByRole('status')).toHaveText(
    'Nothing you can open has this name.',
  );
});
