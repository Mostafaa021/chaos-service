import { expect, test } from '@playwright/test';
import { open, verdict } from './people';

/** Needs the environment `cluster`: E2E_SUITE=cluster runs it (test/e2e/cluster_test.go). */
test('lose packets of a service picked from the list, and watch the run pass', async ({ browser }) => {
  const page = await open(browser, 'emil', '/experiments/new');
  await page
    .getByLabel('Name', { exact: true })
    .first()
    .fill(`ui-loss-${Date.now().toString(36)}`);
  // The form fills in a check of the environment on screen: it must follow a change.
  const service = page.getByLabel('Of service');
  await page.getByLabel('Environment').selectOption('cluster');
  await service.selectOption('payment-service'); // not in the other environment
  await page.getByLabel('Environment').selectOption('mesh');
  await expect(service).toHaveValue('gateway');
  await page.getByLabel('Environment').selectOption('cluster');
  await service.selectOption('payment-service');

  const fault = page.getByLabel('Fault', { exact: true });
  await expect(fault.locator('option')).toHaveCount(7);
  await expect(fault).not.toContainText('Stop a container');
  await fault.selectOption({ label: 'Lose packets' });
  await page.getByLabel('Service', { exact: true }).selectOption('payment-service');
  await expect(page.getByLabel('Namespace')).toBeHidden();
  await page.getByLabel('Loss (percent)').fill('30');
  await page.getByLabel('How long').fill('25s');
  await expect(page.getByLabel('Check', { exact: true })).toHaveValue('error-rate');
  await expect(service).toHaveValue('payment-service');

  await page.getByRole('button', { name: 'Save and start', exact: true }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Start', exact: true }).click();
  await expect(verdict(page)).toContainText('Fault active', { timeout: 60_000 });
  await expect(verdict(page)).toContainText('Passed', { timeout: 120_000 });
  await expect(page.locator('dl')).toContainText('payments/payment-service-');
});
