/**
 * Authentication mode guard.
 *
 * `VITE_DISABLE_AUTH=true` turns every request into the shared development user and lets the
 * gateway attach `VELVET_SERVER_GATEWAY_TOKEN` (server-admin authority) to Velvet Server calls.
 * That is acceptable for a loopback developer box or an explicitly trusted appliance, never as
 * an accidental production default, so production refuses to start unless the operator also
 * sets `VELVET_ALLOW_INSECURE_DEV_AUTH=true`.
 */
export function resolveAuthMode(env = process.env) {
  const authDisabled = env.VITE_DISABLE_AUTH === 'true';
  const production = env.NODE_ENV === 'production';
  const insecureAllowed = env.VELVET_ALLOW_INSECURE_DEV_AUTH === 'true';

  if (!authDisabled) {
    return { authDisabled: false, startupError: null, warning: null };
  }

  if (production && !insecureAllowed) {
    return {
      authDisabled: true,
      startupError:
        'Refusing to start: VITE_DISABLE_AUTH=true with NODE_ENV=production gives every caller ' +
        'administrator access. Enable OIDC, or set VELVET_ALLOW_INSECURE_DEV_AUTH=true only for ' +
        'a trusted, non-public appliance.',
      warning: null,
    };
  }

  return {
    authDisabled: true,
    startupError: null,
    warning:
      'AUTHENTICATION IS DISABLED: every request acts as the local development user with ' +
      'gateway administrator authority. Do not expose this instance to untrusted networks.',
  };
}
