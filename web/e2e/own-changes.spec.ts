import { call, expect, open, test } from './support.ts';

test('shows a call that this person settled as settled, also while the rows are held', async ({
  page,
}) => {
  await open(page, 'demo-operator', '/events');
  await page.getByRole('button', { name: 'Pause updates' }).click();
  const row = page.getByRole('row').filter({ hasText: 'INC-1987' });
  await row.getByRole('link').click();
  await expect(page).toHaveURL(call('unknown'));
  await page.getByLabel('Nothing happened').check();
  await page.getByLabel('Receipt reference').fill('rcpt-42');
  await page.getByRole('button', { name: /^Record (the )?outcome$/ }).click();
  await page
    .getByRole('dialog')
    .getByRole('button', { name: 'Record that nothing happened' })
    .click();
  await expect(page.locator('.answer')).toContainText('It did not happen.');
  await page.goBack();
  await expect(row).toContainText('Did not happen', { timeout: 6000 });
  await expect(row).not.toContainText('Effect unknown');
});
