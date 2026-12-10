/**
 * The tests' entry point: import test and expect from here.
 *
 * Each test gets a server of its own: the demo app on a free port, over a new
 * SQLite database that database/seeders seeded. demo.command runs one of the
 * app's commands against that database, as a queue worker or another server
 * would; what it writes reaches the browser through the plugin's database
 * relay (RelayDatabase in bootstrap/app.go).
 *
 * A test also fails when a page throws an error it doesn't catch.
 */
import { test as base, expect, type Page } from '@playwright/test';
import { execFile, spawn, type ChildProcess } from 'child_process';
import * as fs from 'fs';
import * as net from 'net';
import * as os from 'os';
import * as path from 'path';
import { promisify } from 'util';
import { appBinary, demoRoot } from './global-setup';

export * from '@playwright/test';

/** The users database/seeders makes, whose password is "password". */
export const users = {
  admin: 'test@example.com',
  author: 'author@example.com',
};
export const password = 'password';

export type Demo = {
  url: string;
  /** Runs the app's command, such as posts:publish, on this test's database. */
  command(...args: string[]): Promise<string>;
};

/** Signs page's browser in on the plugin's sign-in page. */
export async function signIn(page: Page, email: string) {
  await page.goto('/admin/login');
  await page.getByLabel('Email').fill(email);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page).not.toHaveURL(/\/login/);
}

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const { port } = server.address() as net.AddressInfo;
      server.close(() => resolve(port));
    });
  });
}

async function waitUntilServing(url: string, server: ChildProcess, output: () => string) {
  const deadline = Date.now() + 30_000;
  while (Date.now() < deadline) {
    if (server.exitCode !== null) throw new Error(`The demo exited with ${server.exitCode}:\n${output()}`);
    try {
      if ((await fetch(`${url}/up`)).ok) return;
    } catch {
      // Not listening yet.
    }
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  throw new Error(`The demo did not answer at ${url} within 30 seconds:\n${output()}`);
}

const run = promisify(execFile);

export const test = base.extend<{ demo: Demo; failOnPageErrors: void }>({
  demo: [
    async ({}, use) => {
      const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'iridium-laravel-e2e-'));
      const port = await freePort();
      // 127.0.0.1, not localhost: the port was found free on IPv4.
      const url = `http://127.0.0.1:${port}`;
      const env = {
        ...process.env,
        APP_ENV: 'local',
        APP_KEY: process.env.E2E_APP_KEY,
        APP_URL: url,
        SERVER_HOST: '127.0.0.1',
        SERVER_PORT: String(port),
        DATABASE_URL: `sqlite:${path.join(dir, 'database.sqlite')}`,
        SESSION_DRIVER: 'database',
        CACHE_STORE: 'database',
        QUEUE_CONNECTION: 'database',
      };
      const command = async (...args: string[]) => {
        const { stdout } = await run(appBinary, args, { cwd: demoRoot, env });
        return stdout;
      };
      await command('migrate', '--force');
      await command('db:seed', '--force');

      let output = '';
      const server = spawn(appBinary, ['serve'], { cwd: demoRoot, env, stdio: ['ignore', 'pipe', 'pipe'] });
      const collect = (chunk: Buffer) => { output = (output + chunk.toString()).slice(-10_000); };
      server.stdout!.on('data', collect);
      server.stderr!.on('data', collect);
      try {
        await waitUntilServing(url, server, () => output);
        await use({ url, command });
      } finally {
        if (server.exitCode === null) {
          const exited = new Promise(resolve => server.once('exit', resolve));
          server.kill();
          await exited;
        }
        fs.rmSync(dir, { recursive: true, force: true });
      }
    },
    { timeout: 60_000 },
  ],

  baseURL: async ({ demo }, use) => {
    await use(demo.url);
  },

  failOnPageErrors: [
    async ({ context }, use, testInfo) => {
      const errors: string[] = [];
      context.on('weberror', error => errors.push(error.error().stack || error.error().message));
      await use();
      if (errors.length > 0 && testInfo.status === 'passed') {
        throw new Error(`A page threw:\n${errors.join('\n')}`);
      }
    },
    { auto: true },
  ],
});
