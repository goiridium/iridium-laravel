import { test, expect, signIn, users, type Page } from './fixtures';

// The seeder gives each post a job and two workflow runs. Those of a draft
// fail, such as its fourth post's.
const adasDraft = { id: '4', title: "Ada's draft" };

const toast = (page: Page, text: string) => page.locator('.ir-toast-item', { hasText: text });

test('a job that fails shows up on the open page, which retries it', async ({ page, demo }) => {
  await signIn(page, users.admin);
  await page.goto('/admin/failed-jobs');
  await expect(page.getByText('No failed jobs.')).toBeVisible();

  // A worker is another process.
  await demo.command('queue:work', '--stop-when-empty');
  const job = page.locator('tr', { hasText: adasDraft.title });
  await expect(job).toContainText('jobs.SharePost');

  await demo.command('posts:publish', '--now', adasDraft.id);
  await job.getByRole('button', { name: 'Retry' }).click();
  await expect(toast(page, 'Job retried')).toBeVisible();
  await expect(job).toHaveCount(0);

  await demo.command('queue:work', '--stop-when-empty');
  await page.reload();
  await expect(page.locator('tr', { hasText: 'jobs.SharePost' })).toHaveCount(1); // the other draft's
  await expect(job).toHaveCount(0);
});

test('a run is cancelled for a reason, which its page shows', async ({ page, demo }) => {
  await demo.command('queue:work', '--stop-when-empty');
  await signIn(page, users.admin);
  await page.goto('/admin/workflow-runs');
  const waiting = page.locator('tr', { hasText: 'waiting' });
  await expect(waiting).toHaveCount(2); // the published posts' promotions

  await waiting.first().getByRole('button', { name: 'Cancel' }).click();
  await page.getByLabel('Reason').fill('Started by mistake');
  await page.getByRole('button', { name: 'Cancel the run' }).click();
  await expect(toast(page, 'Run cancelled')).toBeVisible();
  await expect(waiting).toHaveCount(1);

  await page.getByRole('cell', { name: 'cancelled' }).click();
  await expect(page.getByText('Started by mistake')).toBeVisible();
  await expect(page.getByText('share the news')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Cancel' })).toHaveCount(0);
});
