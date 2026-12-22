import { defineConfig, devices } from '@playwright/test';

const port = 4273;

// The tests run against the production build, served with the real page policy
// and the mock API. Each sign-in gets its own data, so tests can run together.
export default defineConfig({
  testDir: 'e2e',
  fullyParallel: true,
  forbidOnly: Boolean(process.env['CI']),
  retries: 0,
  // More browsers than this starve each other on a busy machine.
  workers: 4,
  reporter: [['list']],
  use: {
    ...devices['Desktop Chrome'],
    baseURL: `http://127.0.0.1:${String(port)}`,
    viewport: { width: 1280, height: 800 },
    contextOptions: { reducedMotion: 'reduce' },
  },
  webServer: {
    command: 'node dev/serve-build.ts',
    env: { PORT: String(port) },
    url: `http://127.0.0.1:${String(port)}/`,
    reuseExistingServer: false,
    timeout: 15_000,
  },
});
