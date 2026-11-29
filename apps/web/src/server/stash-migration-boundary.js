const ENABLED_VALUE = 'true';

export function resolveStashMigrationBoundary(env = process.env) {
  const enabled = env.VELVET_STASH_MIGRATION_BRIDGE_ENABLED === ENABLED_VALUE;
  if (!enabled) {
    return Object.freeze({ enabled: false, serverOrigin: null, serviceToken: null });
  }

  const serverUrl = typeof env.VELVET_SERVER_URL === 'string' ? env.VELVET_SERVER_URL.trim() : '';
  const serviceToken =
    typeof env.VELVET_STASH_BRIDGE_TOKEN === 'string' ? env.VELVET_STASH_BRIDGE_TOKEN.trim() : '';
  if (!serverUrl || !serviceToken) {
    throw new Error(
      'VELVET_STASH_MIGRATION_BRIDGE_ENABLED requires VELVET_SERVER_URL and VELVET_STASH_BRIDGE_TOKEN'
    );
  }

  let parsed;
  try {
    parsed = new URL(serverUrl);
  } catch {
    throw new Error('VELVET_SERVER_URL must be an HTTP or HTTPS origin');
  }
  if (
    (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') ||
    parsed.username ||
    parsed.password ||
    parsed.search ||
    parsed.hash ||
    (parsed.pathname !== '/' && parsed.pathname !== '')
  ) {
    throw new Error('VELVET_SERVER_URL must be an HTTP or HTTPS origin');
  }

  return Object.freeze({ enabled: true, serverOrigin: parsed.origin, serviceToken });
}

export function rejectDisabledStashMigrationRoute(res) {
  return res.status(404).json({
    error: 'Not found',
    message: 'The optional Stash migration bridge is not enabled.',
  });
}
