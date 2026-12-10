import { test, expect, signIn, users } from './fixtures';

// The seeder's fourth post.
const adasDraft = { id: '4', title: "Ada's draft" };

test('a post a Laravel command publishes changes every open table', async ({ page, browser, demo }) => {
  await signIn(page, users.admin);
  await page.goto('/admin/post');
  const row = page.locator('tr', { hasText: adasDraft.title });
  await expect(row).toContainText('false');

  // Ada, its author, has the table open too.
  const ada = await browser.newContext({ baseURL: demo.url });
  const adasPage = await ada.newPage();
  await signIn(adasPage, users.author);
  await adasPage.goto('/admin/post');
  const adasRow = adasPage.locator('tr', { hasText: adasDraft.title });
  await expect(adasRow).toContainText('false');

  // Another process writes, as a queue worker or another server would.
  await demo.command('posts:publish', '--now', adasDraft.id);

  await expect(row).toContainText('true');
  await expect(adasRow).toContainText('true');
  await ada.close();
});
