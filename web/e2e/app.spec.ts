import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { Page, expect, test } from '@playwright/test';
import { open, password, signIn, verdict } from './people';

const stamp = Date.now().toString(36);

/** Fills the editor as a tester would: a fault from the list, a ready-made check. */
async function slowReviews(page: Page, name: string, duration: string): Promise<void> {
  await page.getByLabel('Name', { exact: true }).first().fill(name);
  await page.getByLabel('Fault', { exact: true }).selectOption('toxiproxy.latency');
  await page.getByLabel('Proxy').selectOption('reviews');
  await page.getByLabel('Latency (milliseconds)').fill('200');
  await page.getByLabel('How long').fill(duration);
  await page.getByLabel('Check', { exact: true }).selectOption('error-rate');
  await page.getByLabel('Of service').selectOption('catalog');
  await page.getByLabel('At most').fill('0.2');
}

async function start(page: Page, button: string): Promise<void> {
  await page.getByRole('button', { name: button, exact: true }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Start', exact: true }).click();
  await expect(page).toHaveURL(/\/runs\//);
}

test('build, dry-run, save, start and watch an experiment until it passed', async ({ browser }) => {
  const page = await open(browser, 'emil', '/experiments/new');
  await expect(page).toHaveURL(/\/experiments\/new$/); // back where the sign-in interrupted

  await page.getByRole('button', { name: 'Dry run' }).click();
  await expect(page.getByRole('alert')).toContainText('Give the experiment a name');

  await slowReviews(page, `ui-pass-${stamp}`, '25s');
  await page.getByRole('button', { name: 'Dry run' }).click();
  const dry = page.locator('app-dry-run');
  await expect(dry).toContainText('Nothing was broken', { timeout: 60_000 });
  await expect(dry).toContainText('reviews');
  await expect(dry).toContainText('catalog-error-rate');

  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByText('Saved as version 1')).toBeVisible();
  await expect(page).toHaveURL(/\/experiments\/(?!new)/);

  await start(page, 'Start');
  await expect(verdict(page)).toContainText('Fault active', { timeout: 60_000 });
  await expect(page.getByRole('img', { name: /Chart of catalog-error-rate/ })).toBeVisible();

  // Leaving does not touch the run; coming back shows everything from the start, once.
  const address = page.url();
  await page.goto('about:blank');
  await page.waitForTimeout(6000);
  await page.goto(address);
  await expect(verdict(page)).toContainText('Passed', { timeout: 90_000 });
  const lines = await page.locator('.timeline li span').allInnerTexts();
  expect(lines.filter((l) => /health|steady|pre-?check/i.test(l)).length).toBeGreaterThan(0);
  await expect(page.locator('dl')).toContainText('reviews');
  await expect(page.getByRole('button', { name: 'Abort' })).toBeHidden();
});

test('an old result is found again, and a viewer sees who did what', async ({ browser }) => {
  const emil = await open(browser, 'emil', '/results');
  await emil.getByLabel('Experiment').fill('no such experiment');
  await emil.getByLabel('Experiment').press('Enter');
  await expect(emil.getByRole('status')).toContainText('No result matches');
  await emil.getByLabel('Experiment').fill(`UI-pass-${stamp}`);
  await emil.getByLabel('Experiment').press('Enter');
  await expect(emil).toHaveURL(/name=UI-pass/);
  await emil.getByLabel('Result', { exact: true }).selectOption('Passed');
  await expect(emil.locator('tbody tr')).toHaveCount(1);
  const [file] = await Promise.all([emil.waitForEvent('download'), emil.getByRole('button', { name: 'Download (CSV)' }).click()]);
  const text = readFileSync(await file.path(), 'utf8');
  expect(text.trim().split('\r\n')).toHaveLength(2);
  expect(text).toContain(`"ui-pass-${stamp}","Passed"`);

  await emil.locator('tbody a').click();
  await expect(verdict(emil)).toContainText('Passed');
  await emil.goBack(); // the filter is still there
  await expect(emil.locator('tbody tr')).toHaveCount(1);
  await expect(emil.getByLabel('Result', { exact: true })).toHaveValue('Passed');

  const vera = await open(browser, 'vera', '/audit');
  await vera.getByLabel('Who').fill('emil');
  await vera.getByLabel('Who').press('Enter');
  await expect(vera).toHaveURL(/user=emil/);
  await vera.getByLabel('What').selectOption('run.start');
  await expect(vera).toHaveURL(/action=run.start/);
  await vera.getByLabel('About').fill(`ui-pass-${stamp}`);
  await vera.getByLabel('About').press('Enter');
  await expect(vera.locator('tbody tr')).toHaveCount(1);
  await vera.locator('tbody a').click();
  await expect(verdict(vera)).toContainText('Passed');
});

test('an admin raises the traffic limit, and a tester adds a rush to an experiment', async ({ browser }) => {
  const emil = await open(browser, 'emil', '/experiments/new');
  await expect(emil.getByRole('link', { name: 'Traffic limits' })).toBeHidden();
  await slowReviews(emil, `ui-traffic-${stamp}`, '30s');
  await emil.getByLabel('Send requests to').selectOption('gateway');
  await emil.getByLabel('Pattern').selectOption({ label: 'Sudden rush while the fault is active' });
  await emil.getByLabel('Requests per second').fill('20');
  await emil.getByLabel('Highest, per second').fill('130');
  await emil.getByLabel('Length of the rush').fill('10s');
  await emil.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(emil.getByRole('alert')).toContainText('at most 125');

  const anna = await open(browser, 'anna', '/traffic-limits');
  const limit = anna.getByLabel('Limit of mesh', { exact: true });
  const save = anna.getByRole('button', { name: 'Save the limit of mesh' });
  await expect(limit).toHaveValue('125');
  await limit.fill('5000');
  await save.click();
  await expect(anna.getByRole('alert')).toContainText('1000');
  await limit.fill('140');
  await save.click();
  await expect(anna.getByRole('status')).toContainText('at most 140');
  await expect(anna.locator('tbody')).toContainText('was 125');

  try {
    await emil.getByLabel('Highest, per second').fill('80'); // the form still shows the old limit
    await emil.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(emil.getByText('Saved as version 1')).toBeVisible();
    await expect(emil.getByText('At most 140').first()).toBeVisible();
    await emil.getByRole('button', { name: 'Start', exact: true }).click();
    await expect(emil.getByRole('dialog')).toContainText('20 requests per second to gateway, with 80 for 10s');
    await emil.getByRole('dialog').getByRole('button', { name: 'Start', exact: true }).click();
    await expect(verdict(emil)).toContainText('Fault active', { timeout: 60_000 });
    await expect(emil.locator('dl.traffic')).toContainText('per second');
    await expect(emil.getByRole('img', { name: /Chart of requests sent/ })).toBeVisible();
    await expect(verdict(emil)).toContainText('Passed', { timeout: 120_000 });
    await expect(emil.locator('dl.traffic')).toContainText('Could not be sent');
  } finally {
    await limit.fill('125');
    await save.click();
    await expect(anna.getByRole('status')).toContainText('at most 125');
  }
});

test('an experiment on the service of another team starts when that team approves it', async ({ browser }) => {
  const team = `Money ${stamp}`;
  const anna = await open(browser, 'anna', '/teams');
  await anna.getByLabel('New team').fill(team);
  await anna.getByRole('button', { name: 'Add team' }).click();
  await expect(anna.getByText(`Team ${team} was added.`)).toBeVisible();
  const owner = anna.getByLabel('Owner of shipping in mesh');
  await owner.selectOption(team);
  await expect(anna.getByText(`shipping in mesh belongs to ${team} now.`)).toBeVisible();
  await expect(anna.getByText(`Nobody in ${team} can approve`)).toBeVisible();
  await expect(anna.getByRole('button', { name: `Delete team ${team}` })).toBeDisabled();
  try {
    const emil = await open(browser, 'emil', '/experiments/new');
    await expect(emil.getByRole('link', { name: 'Teams' })).toBeHidden();
    await slowReviews(emil, `ui-approval-${stamp}`, '20s');
    await emil.getByLabel('Proxy').selectOption('shipping');
    await emil.getByRole('button', { name: 'Save and start' }).click();
    await expect(emil.getByRole('dialog')).toContainText(`It waits until team ${team} has approved it.`);
    await emil.getByRole('dialog').getByRole('button', { name: 'Start', exact: true }).click();
    await expect(verdict(emil)).toContainText('Waiting for approval');
    await expect(emil.locator('app-approval')).toContainText('no answer yet');
    await expect(emil.getByRole('button', { name: /Approve/ })).toBeHidden(); // not their own run

    await anna.goto('/');
    await anna.getByRole('link', { name: 'Approvals (1)' }).click();
    await anna.getByRole('button', { name: `Approve for team ${team}` }).click();
    await anna.getByRole('dialog').getByLabel('Reason').fill('go ahead');
    await anna.getByRole('dialog').getByRole('button', { name: 'Approve', exact: true }).click();
    await expect(anna.getByText('No run waits for an approval.')).toBeVisible();

    await expect(verdict(emil)).toContainText('Fault active', { timeout: 60_000 });
    await expect(emil.locator('app-approval')).toContainText('approved by anna');
    await expect(emil.locator('app-approval')).toContainText('go ahead');
    await expect(verdict(emil)).toContainText('Passed', { timeout: 90_000 });
  } finally {
    await anna.goto('/teams');
    await owner.selectOption({ label: 'Nobody' });
    await expect(anna.getByText('shipping in mesh belongs to nobody now.')).toBeVisible();
    await anna.getByRole('button', { name: `Delete team ${team}` }).click();
    await expect(anna.getByText(`Team ${team} was deleted.`)).toBeVisible();
  }
});

test('an admin makes the safety rules stricter, and a tester sees it in the editor', async ({ browser }) => {
  const emil = await open(browser, 'emil', '/experiments/new');
  await expect(emil.getByRole('link', { name: 'Safety rules' })).toBeHidden();
  const anna = await open(browser, 'anna', '/safety-rules');
  const mesh = anna.getByRole('region', { name: 'mesh', exact: true });
  const save = mesh.getByRole('button', { name: 'Save the rules of mesh' });
  await expect(mesh.getByLabel('Longest run')).toHaveValue('');
  await expect(save).toBeDisabled();

  await mesh.getByLabel('Longest run').fill('1h');
  await save.click();
  await expect(mesh.getByRole('alert')).toContainText('at most 10m');
  await mesh.getByLabel('Longest run').fill('40s');
  await mesh.getByLabel('Stop a container').uncheck();
  await mesh.getByLabel('Only at certain hours').check();
  await anna.getByRole('link', { name: 'Dashboard' }).click(); // not saved yet
  await anna.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  for (const day of ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat']) await mesh.getByLabel(day, { exact: true }).check();
  await mesh.getByLabel('From').fill('00:00');
  await mesh.getByLabel('to', { exact: true }).fill('00:00');
  await mesh.getByLabel('Time zone').fill('Africa/Cairo');
  await save.click();
  await expect(mesh.getByRole('status')).toContainText('Saved');
  await expect(mesh).toContainText('Last change: anna');

  try {
    await emil.reload();
    await expect(emil.getByText('Sun to Sat, 00:00 to 24:00 (Africa/Cairo)')).toBeVisible();
    await expect(emil.getByLabel('Fault', { exact: true }).locator('option', { hasText: 'Stop a container' })).toHaveCount(0);
    await expect(emil.getByText('at most 40s')).toBeVisible();
    await slowReviews(emil, `ui-rules-${stamp}`, '45s');
    await emil.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(emil.getByRole('alert')).toContainText('How long: at most 40s');
    await emil.getByLabel('How long').fill('40s');
    await emil.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(emil.getByText('Saved as version 1')).toBeVisible();
  } finally {
    await mesh.getByLabel('Longest run').fill('');
    await mesh.getByLabel('Stop a container').check();
    await mesh.getByLabel('Only at certain hours').uncheck();
    await save.click();
    await expect(mesh.getByRole('status')).toContainText('Saved');
  }
});

test('a tester plans an experiment, and it starts by itself', async ({ browser }) => {
  const name = `ui-plan-${stamp}`;
  const emil = await open(browser, 'emil', '/experiments/new');
  await slowReviews(emil, name, '20s');
  await emil.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(emil.getByText('Saved as version 1')).toBeVisible();

  await emil.getByRole('link', { name: 'Schedules' }).click();
  await emil.getByRole('button', { name: 'New schedule' }).click();
  const form = emil.getByRole('region', { name: 'Schedule' });
  await form.getByRole('button', { name: 'Save' }).click();
  await expect(form.getByRole('alert')).toContainText('Give the schedule a name');
  await form.getByLabel('Name').fill(`Plan ${stamp}`);
  if (await form.getByLabel('Search').isVisible()) await form.getByLabel('Search').fill(name);
  await form.getByLabel(name).check();
  await form.getByLabel('Time zone').fill('UTC');
  await emil.getByRole('link', { name: 'Dashboard' }).click(); // not saved yet
  await emil.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click();
  const at = new Date(Math.floor((Date.now() + 90_000) / 60_000) * 60_000); // at least half a minute from now
  await form.getByLabel(['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'][at.getUTCDay()], { exact: true }).check();
  await form.getByLabel('At', { exact: true }).fill(at.toISOString().slice(11, 16));
  await form.getByRole('button', { name: 'Save' }).click();
  await expect(emil.getByRole('status')).toContainText('Saved. It starts by itself from now on.');

  const vera = await open(browser, 'vera', '/schedules');
  const row = vera.getByRole('row', { name: `Plan ${stamp}` });
  await expect(row).toContainText(`at ${at.toISOString().slice(11, 16)} (UTC)`);
  await expect(vera.getByRole('button', { name: 'New schedule' })).toBeHidden();
  await row.getByRole('link', { name: 'see the run' }).click({ timeout: 150_000 });
  await expect(vera.locator('dl').first()).toContainText(`emil, by the schedule Plan ${stamp}`);
  await expect(verdict(vera)).toContainText('Passed', { timeout: 120_000 });

  await emil.getByRole('button', { name: `Switch off Plan ${stamp}` }).click();
  await expect(emil.getByRole('row', { name: `Plan ${stamp}` })).toContainText('Switched off');
  await emil.getByRole('button', { name: `Delete Plan ${stamp}` }).click();
  await emil.getByRole('dialog').getByRole('button', { name: 'Delete' }).click();
  await expect(emil.getByRole('status')).toContainText('is deleted');
});

test('a tester finds out how much traffic the gateway takes', async ({ browser }) => {
  const page = await open(browser, 'emil', '/experiments/new');
  await page.getByLabel('Name', { exact: true }).first().fill(`ui-limit-${stamp}`);
  await page.getByLabel('How much traffic it can take').check();
  await expect(page.getByLabel('Fault', { exact: true })).toBeHidden();
  await expect(page.getByLabel('Is above')).toHaveValue('0.1'); // an early stop is suggested
  await page.getByLabel('First step').fill('25');
  await page.getByLabel('Added each time').fill('50');
  await page.getByLabel('Last step').fill('90');
  await page.getByLabel('Each step lasts').fill('45s');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('alert')).toContainText("90 can't be reached");
  await page.getByLabel('Last step').fill('75');
  await expect(page.getByText('2 steps: 25, 75 requests per second')).toBeVisible();

  // A limit that must break at the second step, whatever the computer can do.
  await page.getByRole('button', { name: 'Remove early stop 1' }).click();
  await page.getByLabel('Check', { exact: true }).selectOption('request-rate');
  await page.getByLabel('At most').fill('90');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByText('Saved as version 1')).toBeVisible();
  await page.getByRole('button', { name: 'Start', exact: true }).click();
  await expect(page.getByRole('dialog')).toContainText('25 to 75 requests per second to gateway');
  await page.getByRole('dialog').getByRole('button', { name: 'Start', exact: true }).click();
  await expect(verdict(page)).toContainText('Raising the traffic', { timeout: 60_000 });
  const steps = page.locator('table.steps tbody tr');
  await expect(steps).toHaveCount(1);
  await expect(steps.first()).toContainText('running now');
  await expect(steps.first()).toContainText('held', { timeout: 60_000 });
  await expect(verdict(page)).toContainText('Measured', { timeout: 120_000 });
  await expect(page.locator('.verdict')).toContainText('holds 25 extra requests/s, breaks at 75');
  await expect(steps.nth(1)).toContainText('broke');
  await expect(page.locator('main')).not.toContainText('fault was active');
});

test('abort a run while the fault is active', async ({ browser }) => {
  const page = await open(browser, 'emil', '/experiments/new');
  await slowReviews(page, `ui-abort-${stamp}`, '2m');
  await start(page, 'Save and start');
  await expect(verdict(page)).toContainText('Fault active', { timeout: 60_000 });
  await page.getByRole('button', { name: 'Abort' }).click();
  await page.getByLabel('Reason (optional)').fill('seen enough');
  await page.getByRole('dialog').getByRole('button', { name: 'Abort' }).click();
  await expect(verdict(page)).toContainText('No verdict', { timeout: 90_000 });
  await expect(page.locator('.verdict')).toContainText('seen enough');
});

test('a viewer looks, stops everything, and only an admin allows runs again', async ({ browser }) => {
  const emil = await open(browser, 'emil', '/experiments/new');
  await slowReviews(emil, `ui-stop-${stamp}`, '2m');
  await start(emil, 'Save and start');
  await expect(verdict(emil)).toContainText('Fault active', { timeout: 60_000 });

  const vera = await open(browser, 'vera', new URL(emil.url()).pathname);
  await expect(verdict(vera)).toContainText('Fault active');
  await expect(vera.getByRole('button', { name: 'Abort' })).toBeHidden();
  await expect(vera.getByRole('link', { name: 'Users' })).toBeHidden();
  await vera.getByRole('link', { name: 'Open experiment' }).click();
  await expect(vera.getByLabel('Name', { exact: true }).first()).toBeDisabled();
  await expect(vera.getByLabel('Proxy')).toBeDisabled();
  await expect(vera.getByRole('button', { name: /Start|Save|Dry run/ })).toHaveCount(0);
  await vera.goto('/users');
  await expect(vera).toHaveURL(/\/$/);

  await vera.getByRole('button', { name: 'Stop everything' }).click();
  const stop = vera.getByRole('dialog').getByRole('button', { name: 'Stop everything' });
  await expect(stop).toBeDisabled(); // a reason is required
  await vera.getByLabel('Reason').fill('customers complain');
  await stop.click();
  for (const p of [vera, emil]) {
    await expect(p.getByRole('alert').filter({ hasText: 'Everything is stopped' })).toContainText('customers complain');
  }
  await expect(vera.getByRole('button', { name: 'Allow runs again' })).toBeHidden();
  await expect(verdict(emil)).toContainText('No verdict', { timeout: 90_000 });

  await emil.getByRole('link', { name: 'Open experiment' }).click();
  await emil.getByRole('button', { name: 'Start', exact: true }).click();
  await emil.getByRole('dialog').getByRole('button', { name: 'Start', exact: true }).click();
  await expect(emil.getByRole('alert').filter({ hasText: 'nothing can start' })).toBeVisible();

  const anna = await open(browser, 'anna');
  await anna.getByRole('button', { name: 'Allow runs again' }).click();
  await anna.getByRole('dialog').getByRole('button', { name: 'Allow runs' }).click();
  await expect(emil.getByText('Everything is stopped.')).toBeHidden();
});

test('import, search, copy, export and archive experiments', async ({ browser }) => {
  const page = await open(browser, 'emil', '/experiments');
  const name = `ui-file-${stamp}`;
  const yaml = `apiVersion: chaos/v1
kind: Experiment
metadata: { name: ${name}, team: qa }
spec:
  environment: mesh
  target: { kind: docker, selector: { com.docker.compose.project: chaos-mesh, com.docker.compose.service: inventory } }
  fault: { type: docker.container-stop, params: { mode: stop } }
  blastRadius: { mode: percent, value: 50, minHealthyRemaining: 1 }
  duration: 30s
  steadyState: [{ name: own, query: "vector(1)", min: 1 }]
  abortWhen: [{ ref: own, min: 0, for: 10s }]
  recovery: { within: 60s }
`;
  const choose = (text: string) =>
    page.getByLabel('YAML file').setInputFiles({ name: 'x.yaml', mimeType: 'text/yaml', buffer: Buffer.from(text) });
  await choose(yaml.replace('duration: 30s', 'duration: 3h'));
  await expect(page.getByRole('alert')).toContainText('maxDuration');
  await choose(yaml);
  await expect(page.getByRole('heading', { name })).toBeVisible();
  await expect(page.getByLabel('Value', { exact: true })).toHaveCount(2);
  await expect(page.getByLabel('Prometheus query')).toHaveValue('vector(1)');
  await expect(page.getByLabel('Is below')).toHaveValue('0');
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeDisabled(); // opening changes nothing

  await page.getByRole('link', { name: 'Experiments' }).click();
  await page.getByLabel(/Search/).fill(`stop container ${name}`);
  await expect(page.locator('tbody tr')).toHaveCount(1);
  const download = page.waitForEvent('download');
  await page.getByRole('link', { name: `Export ${name}` }).click();
  expect((await download).suggestedFilename()).toMatch(/\.yaml$/);
  await page.getByRole('button', { name: `Copy ${name}` }).click();
  await expect(page.getByLabel('Name', { exact: true }).first()).toHaveValue(new RegExp(`${name}.+`));

  await page.getByRole('link', { name: 'Experiments' }).click();
  await page.getByRole('button', { name: `Archive ${name}`, exact: true }).click();
  await expect(page.getByRole('button', { name: `Archive ${name}`, exact: true })).toBeHidden();
  await page.getByRole('button', { name: 'Show archived' }).click();
  await page.getByRole('link', { name, exact: true }).click();
  await expect(page.getByText('This experiment is archived')).toBeVisible();
  await expect(page.getByLabel('Name', { exact: true }).first()).toBeDisabled();
});

test('two people edit the same experiment: nothing is lost', async ({ browser }) => {
  const emil = await open(browser, 'emil', '/experiments/new');
  await slowReviews(emil, `ui-both-${stamp}`, '30s');
  await emil.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(emil).toHaveURL(/\/experiments\/(?!new)/);

  const anna = await open(browser, 'anna', new URL(emil.url()).pathname);
  await anna.getByLabel('How long').fill('40s');
  await anna.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(anna.getByText('Saved as version 2')).toBeVisible();

  await emil.getByLabel('How long').fill('50s');
  await emil.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(emil.getByRole('alert')).toContainText('Someone else saved');
  await emil.getByRole('link', { name: 'Dashboard' }).click();
  await emil.getByRole('dialog', { name: 'Leave without saving?' }).getByRole('button', { name: 'Cancel' }).click();
  await emil.getByRole('button', { name: 'Save mine as a copy' }).click();
  await expect(emil.getByLabel('Name', { exact: true }).first()).toHaveValue(`ui-both-${stamp}-copy`);
  await expect(emil.getByLabel('How long')).toHaveValue('50s');

  await anna.getByLabel('Version').selectOption({ label: '1' });
  await expect(anna.getByLabel('How long')).toHaveValue('30s');
  await expect(anna.getByRole('button', { name: 'Save', exact: true })).toBeDisabled();
});

test('an admin manages users, who change their own password', async ({ browser }) => {
  const anna = await open(browser, 'anna', '/users');
  const name = `ui-${stamp}`;
  await anna.getByLabel('Name', { exact: true }).fill(name);
  await anna.getByLabel('First password').fill('short');
  await anna.getByRole('button', { name: 'Add user' }).click();
  await expect(anna.getByRole('alert')).toContainText('12');
  await anna.getByLabel('First password').fill(password);
  await anna.getByRole('button', { name: 'Add user' }).click();
  await expect(anna.getByText(`${name} was added.`)).toBeVisible();
  await expect(anna.getByLabel('Role of anna')).toBeDisabled(); // nobody locks themselves out
  await anna.getByLabel(`Role of ${name}`).selectOption('engineer');
  await expect(anna.getByText(`${name} is now engineer.`)).toBeVisible();

  const user = await (await browser.newContext()).newPage();
  await user.goto('/account');
  await signIn(user, name, 'not the password');
  await expect(user.getByRole('alert')).toContainText('wrong');
  await signIn(user, name);
  await user.getByLabel('Current password').fill(password);
  await user.getByLabel('New password', { exact: true }).fill(password + ' 2');
  await user.getByLabel('New password again').fill(password + ' 2');
  await user.getByRole('button', { name: 'Change password' }).click();
  await expect(user.getByText('Your password was changed')).toBeVisible();
  await signIn(user, name, password + ' 2');
  await expect(user.getByRole('heading', { name: 'Dashboard' })).toBeVisible();

  await anna.getByRole('button', { name: `Disable ${name}` }).click();
  await anna.getByRole('dialog').getByRole('button', { name: 'Disable' }).click();
  await expect(anna.getByText(`${name} is disabled.`)).toBeVisible();
  await expect(user).toHaveURL(/\/login/); // the next poll notices
  await signIn(user, name, password + ' 2');
  await expect(user.getByRole('alert')).toBeVisible();
});

test('an admin gives a pipeline a token, which is shown once and replaced by the next one', async ({ browser }) => {
  const anna = await open(browser, 'anna', '/users');
  const name = `ci-${stamp}`;
  await anna.getByLabel('Name', { exact: true }).fill(name);
  await anna.getByLabel('Role', { exact: true }).selectOption('pipeline');
  await expect(anna.getByLabel('First password')).toBeHidden();
  await anna.getByRole('button', { name: 'Add user' }).click();
  await expect(anna.getByText(`${name} was added. Create its token now.`)).toBeVisible();
  const row = anna.getByRole('row').filter({ has: anna.getByRole('cell', { name, exact: true }) });
  await expect(row).toContainText('No token');
  const box = anna.getByLabel(`Token of ${name}`);
  await anna.getByRole('button', { name: 'Create token' }).click();
  await expect(box).toHaveValue(/^chaos_.{40,}/);
  const first = await box.inputValue();
  await expect(row).toContainText('Token until');
  await anna.getByRole('button', { name: 'Done' }).click();
  await expect(box).toBeHidden();
  const allowed = (token: string) => anna.request.get('/api/experiments', { headers: { Authorization: `Bearer ${token}` } });
  expect((await allowed(first)).status()).toBe(200);

  await anna.getByRole('button', { name: `New token for ${name}` }).click();
  await expect(anna.getByText('stops working at once')).toBeVisible();
  await anna.getByLabel('The token works for').selectOption('1 year');
  await anna.getByRole('button', { name: 'Create token' }).click();
  await expect(box).toHaveValue(/^chaos_/);
  expect((await allowed(first)).status()).toBe(401);
  expect((await allowed(await box.inputValue())).status()).toBe(200);

  await anna.getByRole('button', { name: `Disable ${name}` }).click();
  await anna.getByRole('dialog').getByRole('button', { name: 'Disable' }).click();
  await expect(row).toContainText('Disabled');
  await expect(anna.getByRole('button', { name: `New token for ${name}` })).toBeHidden();
});

test('signing out ends the session; keyboard and phone width work', async ({ browser }) => {
  const page = await open(browser, 'vera');
  await page.setViewportSize({ width: 375, height: 812 });
  for (const path of ['/', '/experiments', '/attention', '/approvals', '/account', '/experiments/new']) {
    await page.goto(path);
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth), path).toBeLessThanOrEqual(375);
  }
  await page.goto('/');
  await page.keyboard.press('Tab');
  await expect(page.getByRole('link', { name: 'Skip to content' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.locator('main')).toBeFocused();
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in to Chaos' })).toBeVisible();
  await page.goto('/experiments');
  await expect(page).toHaveURL(/\/login\?next=%2Fexperiments/);
});

test('stays light on a dark desktop, so the choices of every list can be read', async ({ browser }) => {
  const dark = await browser.newContext({ colorScheme: 'dark' });
  const page = await dark.newPage();
  await page.goto('/experiments/new');
  await signIn(page, 'emil');
  await page.getByLabel('Fault', { exact: true }).selectOption('toxiproxy.latency');
  await expect(page.getByLabel('Proxy')).toBeVisible();
  const lists = await page.locator('select').evaluateAll((all) =>
    all.map((list) => {
      // "Canvas" is what the browser paints an open list with.
      const probe = list.parentElement!.appendChild(document.createElement('i'));
      probe.style.backgroundColor = 'Canvas';
      const paper = getComputedStyle(probe).backgroundColor;
      probe.remove();
      const light = (c: string) =>
        Math.max(
          ...c
            .match(/[\d.]+/g)!
            .slice(0, 3)
            .map(Number),
        );
      return { paper: light(paper), text: light(getComputedStyle((list as HTMLSelectElement).options[0]).color) };
    }),
  );
  expect(lists.length).toBeGreaterThan(3);
  for (const list of lists) {
    expect(list.paper).toBe(255);
    expect(list.text).toBeLessThan(110);
  }
  await dark.close();
});

test('a rollback that fails: the app says how to undo it, and a retry solves it', async ({ browser }) => {
  const toxiproxy = (what: 'stop' | 'start') => execFileSync('docker', [what, 'chaos-mesh-toxiproxy-1']);
  const page = await open(browser, 'emil', '/experiments/new');
  const name = `ui-attention-${stamp}`;
  await slowReviews(page, name, '1m');
  await start(page, 'Save and start');
  await expect(verdict(page)).toContainText('Fault active', { timeout: 60_000 });
  toxiproxy('stop'); // now nothing can remove the fault
  try {
    await page.getByRole('button', { name: 'Abort' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Abort' }).click();
    await expect(verdict(page)).toContainText('Needs attention', { timeout: 120_000 });
    await expect(page.locator('app-undo pre').first()).toContainText('reviews');
  } finally {
    toxiproxy('start');
  }
  await expect(page.getByRole('link', { name: 'Needs attention (1)' })).toBeVisible({ timeout: 20_000 });
  await page.getByRole('link', { name: 'Needs attention (1)' }).click();
  await expect(page.getByRole('link', { name })).toBeVisible();
  await page.waitForTimeout(3000); // toxiproxy starts
  await page.getByRole('button', { name: 'Retry rollback' }).click();
  await expect(page.getByText('Nothing needs attention')).toBeVisible({ timeout: 60_000 });
});
