// Takes the pictures of docs/tester-guide.md from the running app, so that they
// can be renewed after a change:
//
//   GUIDE_USER=NAME GUIDE_PASSWORD=... node scripts/guide-pictures.mjs [http://localhost:8088]
//
// Needs an engineer's account, the demo services, and `npm --prefix web ci`.
// It starts two real experiments on the environment "mesh" (about 5 minutes).
import { createRequire } from 'node:module';
import { mkdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const root = new URL('../', import.meta.url);
const { chromium } = createRequire(new URL('web/package.json', root))('@playwright/test');
const web = process.argv[2] ?? 'http://localhost:8088';
const { GUIDE_USER: user, GUIDE_PASSWORD: password } = process.env;
if (!user || !password) {
  console.error('Set GUIDE_USER and GUIDE_PASSWORD.');
  process.exit(1);
}
const folder = fileURLToPath(new URL('docs/pictures/', root));
mkdirSync(folder, { recursive: true });

// Edge is there on Windows; elsewhere run `npx playwright install chromium` first.
const browser = await chromium.launch({ channel: process.platform === 'win32' ? 'msedge' : undefined });
try {
  const page = await browser.newPage({ viewport: { width: 1100, height: 900 } });
  page.setDefaultTimeout(30_000);
  const save = async (what, name) => {
    await what.screenshot({ path: folder + name, animations: 'disabled' });
    console.log('docs/pictures/' + name);
  };
  const start = async () => {
    await page.getByRole('button', { name: 'Save and start', exact: true }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Start', exact: true }).click();
    await page.waitForURL(/\/runs\//);
  };
  const status = page.locator('.verdict app-status');
  const name = page.getByLabel('Name', { exact: true }).first();

  await page.goto(web + '/experiments/new');
  await page.getByLabel('Name', { exact: true }).fill(user);
  await page.getByLabel('Password', { exact: true }).fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByLabel('Fault', { exact: true }).waitFor(); // the sign-in page has a "Name" as well
  const stamp = new Date().toISOString().slice(0, 16);

  await name.fill('reviews slow ' + stamp);
  await page.getByLabel('Fault', { exact: true }).selectOption('toxiproxy.latency');
  await page.getByLabel('Proxy').selectOption('reviews');
  await page.getByLabel('Latency (milliseconds)').fill('1000');
  await page.getByLabel('How long').fill('45s');
  await start();
  await status.filter({ hasText: 'Fault active' }).waitFor({ timeout: 90_000 });
  await page.waitForTimeout(25_000); // something to see in the chart
  await save(page, 'run-live.png');
  await status.filter({ hasText: 'Passed' }).waitFor({ timeout: 180_000 });

  await page.goto(web + '/experiments/new');
  await name.fill('traffic limit ' + stamp);
  await page.getByLabel('How much traffic it can take').check();
  await page.evaluate(() => document.activeElement?.blur());
  await save(page.locator('section.card', { hasText: 'Nothing is broken.' }), 'limit-form.png');
  // The picture needs a break that comes soon, whatever the computer can do.
  await page.getByLabel('First step').fill('20');
  await page.getByLabel('Added each time').fill('20');
  await page.getByLabel('Last step').fill('60');
  await page.getByLabel('Each step lasts').fill('45s');
  await page.getByRole('button', { name: 'Remove early stop 1' }).click();
  await page.getByLabel('Check', { exact: true }).selectOption('request-rate');
  await page.getByLabel('At most').fill('75');
  await start();
  await status.filter({ hasText: 'Measured' }).waitFor({ timeout: 300_000 });
  await page.locator('table.steps').waitFor();
  await save(page.locator('section.card', { has: page.locator('table.steps') }), 'limit-result.png');
} finally {
  await browser.close();
}
