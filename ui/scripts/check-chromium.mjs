import assert from 'node:assert/strict';
import { chromium } from '@playwright/test';

// Exercise the real pinned headless shell, not just Playwright's dependency list.
// This also runs in exact-digest development-image qualification as the agent UID.
assert.notEqual(process.getuid(), 0, 'qualify Chromium without root privileges');
const browser = await chromium.launch({ timeout: 30_000 });
try {
  const page = await browser.newPage();
  await page.setContent('<button onclick="this.textContent = \'Chromium works\'">Check</button>');
  await page.getByRole('button', { name: 'Check', exact: true }).click();
  assert.equal(await page.getByRole('button').textContent(), 'Chromium works');
  assert.ok((await page.screenshot()).length > 0, 'Chromium renders a page');
  console.log(`Chromium ${browser.version()} launched and rendered as UID ${process.getuid()}`);
} finally {
  await browser.close();
}
