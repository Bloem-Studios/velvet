import { mkdtempSync, writeFileSync } from 'fs';
import { tmpdir } from 'os';
import path from 'path';
import { describe, expect, it } from 'vitest';

import { resolveHttpsServerConfig } from '../server-https.js';

describe('resolveHttpsServerConfig', () => {
  it('loads a self-signed certificate when HTTPS is configured', () => {
    const cwd = mkdtempSync(path.join(tmpdir(), 'stash-https-'));
    const keyPath = path.join(cwd, 'local.key');
    const certPath = path.join(cwd, 'local.crt');
    writeFileSync(keyPath, 'test-key');
    writeFileSync(certPath, 'test-cert');

    const config = resolveHttpsServerConfig({
      cwd,
      env: {
        HTTPS_PORT: '3443',
        HTTPS_KEY_PATH: './local.key',
        HTTPS_CERT_PATH: './local.crt',
      },
    });

    expect(config).toMatchObject({
      enabled: true,
      port: 3443,
      keyPath,
      certPath,
      options: {
        key: 'test-key',
        cert: 'test-cert',
      },
    });
  });

  it('stays disabled when HTTPS_PORT is not configured', () => {
    expect(resolveHttpsServerConfig({ env: {} })).toMatchObject({
      enabled: false,
      reason: 'HTTPS_PORT is not set',
    });
  });

  it('stays disabled for an invalid HTTPS port', () => {
    expect(resolveHttpsServerConfig({ env: { HTTPS_PORT: 'nope' } })).toMatchObject({
      enabled: false,
      reason: 'HTTPS_PORT must be a number between 1 and 65535',
    });
  });
});
