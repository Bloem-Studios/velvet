import crypto from 'node:crypto';

/**
 * DeoVR numeric IDs for performers, studios and tags.
 *
 * A scene's DeoVR `id` is Core's stored scene number (`numericId` on a scene read), which never
 * collides. DeoVR also shows numbered actors, categories and a paysite; those are derived from the
 * entity UUID, since DeoVR keys no saved state by them:
 *
 *   id = (first 4 bytes of SHA-256(lowercase UUID text), big-endian) & 0x7fffffff, or 1 if that is 0
 *
 * The result fits a signed 32-bit integer. Two entities can share a number on a hash collision;
 * DeoVR then shows them under one id, which changes nothing it stores.
 */
export function deovrNumericId(uuid) {
  const text = String(uuid || '')
    .trim()
    .toLowerCase();
  if (!text) return 0;
  const digest = crypto.createHash('sha256').update(text, 'utf8').digest();
  return digest.readUInt32BE(0) & 0x7fffffff || 1;
}
