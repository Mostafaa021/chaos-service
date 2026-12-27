import { defineConfig } from '@playwright/test';

/**
 * Browser tests against a real server and the demo mesh. The Go suite starts
 * both and runs this as scenario S15 (test/e2e/server_test.go).
 */
export default defineConfig({
  testDir: 'e2e',
  workers: 1, // the runs share one mesh
  retries: 0,
  timeout: 180_000,
  expect: { timeout: 15_000 },
  forbidOnly: true,
  reporter: 'list',
  use: {
    actionTimeout: 15_000,
    baseURL: process.env['CHAOS_WEB_URL'] ?? 'http://localhost:8088',
    // Edge is part of Windows; elsewhere: npx playwright install chromium.
    channel: process.env['CHAOS_BROWSER'] ?? (process.platform === 'win32' ? 'msedge' : undefined),
    screenshot: 'only-on-failure',
    trace: 'retain-on-failure',
  },
});
