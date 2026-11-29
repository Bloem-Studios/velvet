import express from 'express';

/**
 * The retired gateway device-token routes (`/api/device-tokens*`).
 *
 * Media player credentials now live in Velvet Server: Settings →
 * Devices manages them through `/api/v1/account/device-credentials`, and the Jellyfin and DeoVR
 * adapters verify them through Core. The Valkey tokens were not migrated; every player pairs
 * again. These routes stay as a thin compatibility layer so a browser still running an older
 * bundle, or a script, gets a clear "pair again" answer instead of the SPA's HTML or a bare 404.
 * They read and write nothing.
 */
export const DEVICE_TOKENS_REPLACED = Object.freeze({
  error:
    'Device tokens moved to Velvet Server. Create a new credential under Settings → Devices and sign the player in again.',
  code: 'device_tokens_replaced',
});

export function createDeviceTokenRouter() {
  const router = express.Router();
  router.all(['/api/device-tokens', '/api/device-tokens/{*rest}'], (_req, res) => {
    res.setHeader('Cache-Control', 'no-store');
    res.status(410).json(DEVICE_TOKENS_REPLACED);
  });
  return router;
}
