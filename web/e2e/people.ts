import { Browser, Page, expect } from '@playwright/test';

/** Accounts the suite made for these tests, in a throwaway database. */
export type Person = 'vera' | 'emil' | 'anna'; // viewer, engineer, admin
export const password = process.env['CHAOS_E2E_PASSWORD'] ?? 'e2e only password';

export async function signIn(page: Page, name: string, pass = password): Promise<void> {
  await page.getByLabel('Name', { exact: true }).fill(name);
  await page.getByLabel('Password', { exact: true }).fill(pass);
  await page.getByRole('button', { name: 'Sign in' }).click();
}

/** A page of someone with a browser of their own. Any script error fails the test. */
export async function open(browser: Browser, name: Person, path = '/'): Promise<Page> {
  const page = await (await browser.newContext()).newPage();
  page.on('pageerror', (e) => {
    throw e;
  });
  await page.goto(path);
  await signIn(page, name);
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  return page;
}

/** The status of the run on screen, for example "Fault active". */
export function verdict(page: Page) {
  return page.locator('.verdict app-status');
}
