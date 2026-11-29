import net from 'node:net';
import { describe, expect, it } from 'vitest';
import { listenHost } from '../listen-address.js';

const bind = (host) =>
  new Promise((resolve, reject) => {
    const server = net.createServer();
    server.once('error', reject);
    server.listen(0, host, () => server.close(() => resolve()));
  });

const ipv6LoopbackAvailable = await bind('::1').then(
  () => true,
  () => false
);

describe('listenHost', () => {
  it('listens on all interfaces when HOST is empty or unset', () => {
    expect(listenHost(undefined)).toBe('0.0.0.0');
    expect(listenHost('')).toBe('0.0.0.0');
    expect(listenHost('  ')).toBe('0.0.0.0');
  });

  it('passes plain addresses through', () => {
    expect(listenHost('0.0.0.0')).toBe('0.0.0.0');
    expect(listenHost('192.0.2.10')).toBe('192.0.2.10');
    expect(listenHost('::')).toBe('::');
    expect(listenHost('fd00::5')).toBe('fd00::5');
  });

  it('removes the URL brackets the healthcheck also accepts', () => {
    expect(listenHost('[::]')).toBe('::');
    expect(listenHost('[::1]')).toBe('::1');
    expect(listenHost('[fd00::5]')).toBe('fd00::5');
  });

  // listen('[::1]') as written fails only after a hostname lookup of '[::1]', whose time
  // depends on the resolver, so the test binds the normalized address and does not wait on
  // that lookup.
  it.skipIf(!ipv6LoopbackAvailable)('binds a bracketed IPv6 HOST', async () => {
    await expect(bind(listenHost('[::1]'))).resolves.toBeUndefined();
  });
});
