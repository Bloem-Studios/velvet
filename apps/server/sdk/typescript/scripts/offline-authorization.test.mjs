import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { verifyOfflineAuthorization } from '../dist/index.js';
const { token, trusted, media } = JSON.parse(await readFile(new URL('../../../api/fixtures/offline-authorization.json', import.meta.url), 'utf8'));
const grant = await verifyOfflineAuthorization(token, trusted, media, 1001);
assert.equal(grant.exp, 4600);
assert.equal(grant.iat, 1000);
assert.equal(grant.policyRevision, 7);
assert.deepEqual(grant.permissions, { immersive: true, passthrough: false, mixedReality: false });
for (const [changedToken, context, content, now, highWater, code] of [
  [token, trusted, media, 4600, 0, 'expired'],
  [token, trusted, media, 999, 0, 'clock'],
  [token, trusted, media, 1001, 1002, 'clock'],
  [token, { ...trusted, subject: 'c'.repeat(64) }, media, 1001, 0, 'identity'],
  [token, { ...trusted, environment: 'demo' }, media, 1001, 0, 'identity'],
  [token, trusted, { ...media, sha256: 'c'.repeat(64) }, 1001, 0, 'identity'],
  [token, trusted, { ...media, renditionId: 'other' }, 1001, 0, 'identity'],
  [token, trusted, { ...media, sizeBytes: 12344 }, 1001, 0, 'identity'],
  [token.split('.').slice(0, 2).join('.') + '.' + Buffer.alloc(64).toString('base64url'), trusted, media, 1001, 0, 'signature'],
]) await assert.rejects(verifyOfflineAuthorization(changedToken, context, content, now, highWater), error => error.code === code);
console.log('offline authorization: Go-issued ES256, exact content/account/environment, expiry and clock rollback passed');
