import { describe, it, expect } from 'vitest';

import { deriveKeyFromPassphrase, generateRandomKey, encryptJSON, decryptJSON } from '../crypto';

// jsdom ships with a Web Crypto implementation backed by Node's built-in
// crypto, so we can exercise the real SubtleCrypto APIs in these tests.

// -------------------------------------------------------------------
// generateRandomKey
// -------------------------------------------------------------------
describe('generateRandomKey', () => {
  it('returns a non-empty base64 string', async () => {
    const key = await generateRandomKey();
    expect(typeof key).toBe('string');
    expect(key.length).toBeGreaterThan(0);
  });

  it('returns a valid base64 string (decodes to 32 bytes)', async () => {
    const key = await generateRandomKey();
    const decoded = atob(key);
    expect(decoded.length).toBe(32);
  });

  it('returns different values on subsequent calls', async () => {
    const key1 = await generateRandomKey();
    const key2 = await generateRandomKey();
    expect(key1).not.toBe(key2);
  });
});

// -------------------------------------------------------------------
// deriveKeyFromPassphrase
// -------------------------------------------------------------------
describe('deriveKeyFromPassphrase', () => {
  it('returns a CryptoKey', async () => {
    const salt = crypto.getRandomValues(new Uint8Array(16));
    const key = await deriveKeyFromPassphrase('my-secret', salt);
    expect(key).toBeDefined();
    // CryptoKey objects have a `type` property in Web Crypto
    expect((key as CryptoKey).type).toBe('secret');
  });

  it('derives an AES-GCM key that supports encrypt and decrypt', async () => {
    const salt = crypto.getRandomValues(new Uint8Array(16));
    const key = await deriveKeyFromPassphrase('passphrase', salt);
    expect((key as CryptoKey).algorithm.name).toBe('AES-GCM');
    expect((key as CryptoKey).usages).toContain('encrypt');
    expect((key as CryptoKey).usages).toContain('decrypt');
  });

  it('same passphrase + salt produces the same key material (deterministic)', async () => {
    const salt = new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16]);
    const key1 = await deriveKeyFromPassphrase('test', salt);
    const key2 = await deriveKeyFromPassphrase('test', salt);

    // Keys themselves are opaque, but encrypting the same data with the same
    // IV should yield the same ciphertext when both keys are equivalent.
    const iv = new Uint8Array(12).fill(0);
    const plaintext = new TextEncoder().encode('hello');

    const ct1 = await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key1, plaintext);
    const ct2 = await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key2, plaintext);

    expect(new Uint8Array(ct1)).toEqual(new Uint8Array(ct2));
  });

  it('different salts produce different key material', async () => {
    const salt1 = new Uint8Array(16).fill(1);
    const salt2 = new Uint8Array(16).fill(2);

    const key1 = await deriveKeyFromPassphrase('same-pass', salt1);
    const key2 = await deriveKeyFromPassphrase('same-pass', salt2);

    const iv = new Uint8Array(12).fill(0);
    const plaintext = new TextEncoder().encode('hello');

    const ct1 = await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key1, plaintext);
    const ct2 = await crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key2, plaintext);

    expect(new Uint8Array(ct1)).not.toEqual(new Uint8Array(ct2));
  });
});

// -------------------------------------------------------------------
// encryptJSON / decryptJSON  (round-trip)
// -------------------------------------------------------------------
describe('encryptJSON and decryptJSON round-trip', () => {
  let keyBase64: string;

  // Generate a fresh random key before each test
  beforeEach(async () => {
    keyBase64 = await generateRandomKey();
  });

  it('encrypts and decrypts a simple object', async () => {
    const payload = { hello: 'world', count: 42 };
    const cipher = await encryptJSON(payload, keyBase64);
    const result = await decryptJSON(cipher, keyBase64);
    expect(result).toEqual(payload);
  });

  it('encrypts and decrypts a nested object', async () => {
    const payload = { user: { id: 1, name: 'Alice' }, tags: ['a', 'b'] };
    const cipher = await encryptJSON(payload, keyBase64);
    const result = await decryptJSON(cipher, keyBase64);
    expect(result).toEqual(payload);
  });

  it('encrypts and decrypts null', async () => {
    const cipher = await encryptJSON(null, keyBase64);
    const result = await decryptJSON(cipher, keyBase64);
    expect(result).toBeNull();
  });

  it('encrypts and decrypts an array', async () => {
    const payload = [1, 2, 3, 'four'];
    const cipher = await encryptJSON(payload, keyBase64);
    const result = await decryptJSON(cipher, keyBase64);
    expect(result).toEqual(payload);
  });

  it('encrypted output contains salt, iv, and data fields', async () => {
    const cipher = await encryptJSON({ x: 1 }, keyBase64);
    expect(cipher).toHaveProperty('salt');
    expect(cipher).toHaveProperty('iv');
    expect(cipher).toHaveProperty('data');
    expect(typeof cipher.salt).toBe('string');
    expect(typeof cipher.iv).toBe('string');
    expect(typeof cipher.data).toBe('string');
  });

  it('salt and iv are non-empty base64 strings', async () => {
    const cipher = await encryptJSON({ a: 1 }, keyBase64);
    expect(cipher.salt.length).toBeGreaterThan(0);
    expect(cipher.iv.length).toBeGreaterThan(0);
  });

  it('produces different ciphertext on each call (random IV/salt)', async () => {
    const payload = { stable: true };
    const c1 = await encryptJSON(payload, keyBase64);
    const c2 = await encryptJSON(payload, keyBase64);
    expect(c1.data).not.toBe(c2.data);
    expect(c1.iv).not.toBe(c2.iv);
    expect(c1.salt).not.toBe(c2.salt);
  });

  it('decryption fails when using a different key', async () => {
    const cipher = await encryptJSON({ secret: 'data' }, keyBase64);
    const wrongKey = await generateRandomKey();
    await expect(decryptJSON(cipher, wrongKey)).rejects.toThrow();
  });

  it('decryption fails with tampered ciphertext data', async () => {
    const cipher = await encryptJSON({ a: 1 }, keyBase64);
    // Tamper with the ciphertext
    const tamperedData = btoa(atob(cipher.data).split('').reverse().join(''));
    await expect(decryptJSON({ ...cipher, data: tamperedData }, keyBase64)).rejects.toThrow();
  });

  it('preserves number precision through encryption round-trip', async () => {
    const payload = { value: 1234567890.123 };
    const cipher = await encryptJSON(payload, keyBase64);
    const result = await decryptJSON(cipher, keyBase64);
    expect(result.value).toBeCloseTo(1234567890.123, 3);
  });

  it('preserves boolean values through encryption round-trip', async () => {
    const payload = { enabled: true, disabled: false };
    const cipher = await encryptJSON(payload, keyBase64);
    const result = await decryptJSON(cipher, keyBase64);
    expect(result.enabled).toBe(true);
    expect(result.disabled).toBe(false);
  });
});
