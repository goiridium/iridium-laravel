/**
 * Builds the demo app once, before any test starts a server of it, and
 * gives those servers an APP_KEY.
 */
import { execFileSync } from 'child_process';
import { randomBytes } from 'crypto';
import * as path from 'path';
import { fileURLToPath } from 'url';

export const demoRoot = fileURLToPath(new URL('../..', import.meta.url));
export const appBinary = process.env.E2E_APP_BIN || path.join(demoRoot, 'tests/e2e/.cache/app');

export default function globalSetup() {
  process.env.E2E_APP_KEY ||= 'base64:' + randomBytes(32).toString('base64');
  if (process.env.E2E_APP_BIN) return;
  execFileSync('go', ['build', '-o', appBinary, '.'], { cwd: demoRoot, stdio: 'inherit' });
}
