import { defineConfig, devices } from '@playwright/test';

const url = 'http://127.0.0.1:4173';

// The suite drives the built application. Each test answers the API itself (browser/api.ts).
export default defineConfig({
  testDir: 'browser',
  forbidOnly: !!process.env.CI,
  use: { baseURL: url, trace: 'retain-on-failure' },
  projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
  webServer: { command: 'npx vite preview --host 127.0.0.1 --port 4173 --strictPort', url },
});
