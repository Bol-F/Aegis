import { expect, test as base, type Page } from '@playwright/test';
import { idOf } from '../dev/world.ts';

export { expect, idOf };

/** What Firefox calls a request that opening another page ended. */
const FIREFOX_ABORTED = 'status=2152398850';

interface Expected {
  /** Chrome reports each refused request as an error. A test must name them. */
  refusals: (status: number) => void;
  lostRequests: () => void;
  /** React reports what an error boundary caught as a console error. */
  renderErrors: () => void;
}

export const test = base.extend<{ expected: Expected }>({
  // Any script error, policy violation or unexpected refusal fails the test.
  expected: [
    async ({ context }, use) => {
      const statuses = new Set<number>();
      let lost = false;
      let broken = false;
      const problems: string[] = [];
      // The context hears every page, also one that a test opens itself.
      context.on('weberror', (error) => problems.push(`Script error: ${error.error().message}`));
      context.on('dialog', (dialog) => {
        problems.push(`A script opened a dialog: ${dialog.message()}`);
        void dialog.dismiss();
      });
      context.on('console', (message) => {
        if (message.type() !== 'error' && message.type() !== 'warning') return;
        const text = message.text();
        const status = /server responded with a status of (\d+)/.exec(text)?.[1];
        // Asking who is signed in answers 401 until someone is.
        if (status === '401' && message.location().url.endsWith('/api/v1/me')) return;
        if (status !== undefined && statuses.has(Number(status))) return;
        if (lost && text.includes('net::ERR_')) return;
        // Firefox reports a font that the next page did not wait for.
        if (text.includes('downloadable font') && text.includes(FIREFOX_ABORTED)) return;
        // Firefox does not say in the console which error it was.
        if (broken && /^(TypeError|JSHandle@object)/.test(text)) return;
        problems.push(text);
      });
      await use({
        refusals: (status) => {
          statuses.add(status);
        },
        lostRequests: () => {
          lost = true;
        },
        renderErrors: () => {
          broken = true;
        },
      });
      expect(problems).toEqual([]);
    },
    { auto: true },
  ],
});

/** Opens an address, and signs in there as the person the token stands for. */
export async function open(page: Page, persona: string, path: string): Promise<void> {
  await page.goto(path);
  await page.getByLabel('Reader token').fill(persona);
  await page.getByRole('button', { name: 'Sign in with the token' }).click();
  await expect(page.getByRole('banner')).toBeVisible();
  await expect(page.locator('.loading')).toHaveCount(0);
}

/** Lets another person act, or lets time pass, in the data of this session. */
export async function world(page: Page, path: string, data: object = {}): Promise<void> {
  const response = await page.request.post(`/__mock${path}`, { data });
  expect(response.status()).toBe(204);
}

/** Collects what the shared live region says from now on. */
export async function listen(page: Page): Promise<() => Promise<string[]>> {
  const said = await page.evaluateHandle(() => {
    const texts: string[] = [];
    const region = document.querySelector('[aria-live="polite"]');
    if (!region) throw new Error('No live region');
    new MutationObserver(() => texts.push(region.textContent)).observe(region, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    return texts;
  });
  return () => said.evaluate((texts) => texts);
}

/**
 * Removes the server's time from its answers. A test that moves the page's clock
 * needs this, because the mock's clock stays and would set the page right again.
 */
export async function hideServerTime(page: Page): Promise<void> {
  await page.route('**/api/v1/**', async (route) => {
    const response = await route.fetch();
    const { date: _date, ...headers } = response.headers();
    await route.fulfill({ response, headers });
  });
}

interface Sent {
  path: string;
  /** True if the page said that only a timer caused the request. */
  background: boolean;
}

/** Collects the requests that the page sends to Aegis from now on. */
export function record(page: Page): Sent[] {
  const sent: Sent[] = [];
  page.on('request', (request) => {
    const { pathname, search } = new URL(request.url());
    if (!pathname.startsWith('/api/')) return;
    const background = request.headers()['aegis-background'] === '1';
    sent.push({ path: pathname.replace('/api/v1', '') + search, background });
  });
  return sent;
}

/** Moves the pointer. Playwright reports no position on the screen for WebKit, so a key stands in. */
export async function movePointer(page: Page): Promise<void> {
  await page.mouse.move(300, 300);
  await page.mouse.move(340, 320);
  const webkit = page.context().browser()?.browserType().name() === 'webkit';
  if (webkit) await page.keyboard.press('Shift');
}

/** What a person does by switching back to this window. */
export async function comeBack(page: Page): Promise<void> {
  await page.evaluate(() => window.dispatchEvent(new Event('focus')));
}

export const call = (name: string) => `/calls/${idOf(`call:${name}`)}`;
export const review = (name: string) => `/approvals/${idOf(`approval:${name}`)}`;
export const agent = (name: string) => `/agents/${idOf(`agent:${name}`)}`;
