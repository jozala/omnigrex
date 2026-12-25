import { defineConfig, devices } from '@playwright/test';

const url = 'http://127.0.0.1:4197';

// The suite drives the built application over Omnigrex itself: a scenario of the Go tests with a fake Code Host and
// scripted agents serves it. It needs Go, and a build of the application before it.
export default defineConfig({
  testDir: 'program',
  forbidOnly: !!process.env.CI,
  timeout: 120_000,
  expect: { timeout: 15_000 },
  use: { baseURL: url, trace: 'retain-on-failure' },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
  webServer: {
    command:
      "go test -tags=browser -count=1 -timeout=15m -run '^TestServesTheUIToABrowser$' ./internal/scenario/configurabletarget",
    cwd: '..',
    url: `${url}/api/me`,
    timeout: 300_000,
  },
});
