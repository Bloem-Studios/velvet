// @vitest-environment node
import fs from 'node:fs';
import { describe, expect, it } from 'vitest';

import {
  MIN_SESSION_SECRET_LENGTH,
  SESSION_COOKIE_NAME,
  resolveSessionSecret,
} from '../browser-session.js';

const serverSource = fs.readFileSync(new URL('../server.js', import.meta.url), 'utf8');
const strongSecret = 'a'.repeat(MIN_SESSION_SECRET_LENGTH);

describe('browser session secret', () => {
  it('uses the configured secret when authentication is enabled', () => {
    expect(
      resolveSessionSecret({ env: { SESSION_SECRET: strongSecret }, authDisabled: false })
    ).toEqual({ secret: strongSecret, startupError: null });
  });

  it('refuses to start without SESSION_SECRET when authentication is enabled', () => {
    const { secret, startupError } = resolveSessionSecret({ env: {}, authDisabled: false });
    expect(secret).toBeNull();
    expect(startupError).toContain('SESSION_SECRET');
    expect(startupError).toContain('openssl rand -hex 32');
    // The structured logger redacts "secret <word>", which would garble the instruction.
    expect(startupError).not.toMatch(/secret['":=\s]/i);
  });

  it('refuses a SESSION_SECRET shorter than 32 characters and never echoes it', () => {
    const shortSecret = 'short-but-secret-value';
    const { secret, startupError } = resolveSessionSecret({
      env: { SESSION_SECRET: shortSecret },
      authDisabled: false,
    });
    expect(secret).toBeNull();
    expect(startupError).toContain('at least 32 characters');
    expect(startupError).not.toContain(shortSecret);
    expect(startupError).not.toMatch(/secret['":=\s]/i);
  });

  it('keeps the per-process random secret when authentication is disabled', () => {
    const first = resolveSessionSecret({ env: {}, authDisabled: true });
    const second = resolveSessionSecret({ env: {}, authDisabled: true });
    expect(first.startupError).toBeNull();
    expect(first.secret).toMatch(/^[a-f0-9]{128}$/);
    expect(first.secret).not.toBe(second.secret);
    expect(
      resolveSessionSecret({ env: { SESSION_SECRET: 'dev' }, authDisabled: true }).secret
    ).toBe('dev');
  });

  it('names the browser session cookie velvet.session', () => {
    expect(SESSION_COOKIE_NAME).toBe('velvet.session');
  });

  it('wires server startup through the resolver and the shared cookie name', () => {
    expect(serverSource).not.toContain('crypto.randomBytes(64)');
    expect(serverSource).not.toContain('stash.session');
    expect(serverSource).toContain(
      'resolveSessionSecret({ env: process.env, authDisabled: AUTH_DISABLED })'
    );
    expect(serverSource).toContain('name: SESSION_COOKIE_NAME');
  });
});
