import { test, expect, password, signIn, users } from './fixtures';

test('a guest signs in on the plugin page and goes where they were going', async ({ page }) => {
  await page.goto('/admin/post');
  await expect(page).toHaveURL(/\/admin\/login\?to=%2Fadmin%2Fpost$/);

  await page.getByLabel('Email').fill(users.admin);
  await page.getByLabel('Password').fill('not the password');
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page.getByText('These credentials do not match our records.')).toBeVisible();

  await page.getByLabel('Email').fill(users.admin);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page).toHaveURL(/\/admin\/post$/);
  await expect(page.getByRole('heading', { name: 'Post' })).toBeVisible();
});

test('logging out of the panel ends the Laravel session', async ({ page }) => {
  await signIn(page, users.admin);
  await page.goto('/admin/post');

  await page.locator('button.ir-menu-button').filter({ visible: true }).click();
  await page.getByRole('menuitem', { name: 'Log out' }).click();
  await expect(page).toHaveURL(/\/admin\/login/);

  await page.goto('/admin/post');
  await expect(page).toHaveURL(/\/admin\/login\?to=%2Fadmin%2Fpost$/);
});
