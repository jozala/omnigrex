import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';

const read = (path: string) => readFileSync(new URL(path, import.meta.url), 'utf8');

// The image ships the packages that the application is built with, so their licenses go with it.
test('the third-party notices name every package of the built application', () => {
  const { packages } = JSON.parse(read('../package-lock.json')) as { packages: Record<string, { dev?: boolean }> };
  const notices = read('../../THIRD_PARTY_NOTICES.md');
  const shipped = Object.entries(packages).filter(([path, { dev }]) => path !== '' && !dev);
  assert.notEqual(shipped.length, 0);
  for (const [path] of shipped) {
    const name = path.slice(path.lastIndexOf('node_modules/') + 'node_modules/'.length);
    assert.ok(notices.includes(`\`${name}\``), `THIRD_PARTY_NOTICES.md does not name ${name}`);
  }
});
