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
