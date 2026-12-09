import { defineConfig, devices } from '@playwright/test'

// Runs against a stack that is already up (.\matchpoint.ps1 start). Uses an
// installed browser, so nothing is downloaded: E2E_BROWSER=chrome|msedge.
export default defineConfig({
  testDir: '.',
  testMatch: '*.spec.ts',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 90_000,
  expect: { timeout: 10_000 },
  reporter: [['list'], ['json', { outputFile: 'test-results/results.json' }]],
  use: {
    baseURL: process.env.MP_URL ?? 'http://localhost:3000',
    channel: process.env.E2E_BROWSER ?? 'chrome',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [{ name: 'desktop', use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } }],
})
