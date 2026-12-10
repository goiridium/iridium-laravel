import { defineConfig, devices } from '@playwright/test';

/**
 * The admin panel in a browser. Global setup builds the demo app once, and
 * each test gets a server of its own, on a free port with a new SQLite
 * database (fixtures.ts), so the tests run in parallel and in any order.
 *
 *   cd tests/e2e
 *   npm install && npx playwright install chromium
 *   npx playwright test
 *
 * Set E2E_APP_BIN to test a binary built elsewhere.
 */
export default defineConfig({
  testDir: '.',
  testMatch: '**/*.spec.ts',
  timeout: 30_000,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  reporter: [['list'], ['html', { outputFolder: 'report', open: 'never' }]],
  outputDir: 'results',
  globalSetup: './global-setup.ts',
  use: {
    trace: 'on-first-retry',
    screenshot: 'only-on-failure',
  },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
});
