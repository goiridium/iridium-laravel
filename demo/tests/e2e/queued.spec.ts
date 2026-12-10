import { test, expect, signIn, users } from './fixtures';

test('a bulk action queues its work and tells its user when a worker has done it', async ({ page, demo }) => {
  await signIn(page, users.admin);
  await page.goto('/admin/post');
  const draft = page.locator('tr', { hasText: 'Seeded by Laravel, edited by Iridium' });
  const unread = page.locator('.ir-persisted-notifications-badge').filter({ visible: true });

  await draft.getByRole('checkbox', { name: 'Select row' }).check();
  await page.getByRole('button', { name: 'Publish', exact: true }).click();
  await expect(page.locator('.ir-toast-item', { hasText: 'Publishing 1 post' })).toBeVisible();
  await expect(draft).toContainText('false');
  await expect(unread).toHaveCount(0);

  await demo.command('queue:work', '--stop-when-empty');

  await expect(page.locator('.ir-toast-item', { hasText: 'Published 1 post' })).toBeVisible();
  await expect(draft).toContainText('true');
  await expect(unread).toHaveText('1');

  // The inbox keeps it until it is read.
  await page.getByRole('button', { name: 'Open notifications' }).filter({ visible: true }).click();
  const inbox = page.locator('#ir-persisted-notifications-panel');
  await expect(inbox).toContainText('Published 1 post');
  await inbox.getByRole('button', { name: 'Mark notification as read' }).click();
  await expect(unread).toHaveCount(0);

  await page.reload();
  await expect(page.locator('.ir-persisted-notifications-badge')).toHaveCount(0);
});
