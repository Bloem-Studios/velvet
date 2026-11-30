// Container healthcheck: GET /healthz on the address Web listens on (HOST, PORT), so binding
// only the proxy-facing interface (deploy/compose: VELVET_WEB_HOST) keeps the container healthy.
// A wildcard or unset HOST listens on loopback too, so that is checked instead.
//
//   node src/server/healthcheck.js      exits 0 when healthy, 1 otherwise
import { realpathSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const WILDCARDS = new Set(['', '0.0.0.0', '::', '[::]']);

/** The URL the healthcheck requests for Web's environment. */
export const healthcheckUrl = (env = process.env) => {
  const host = String(env.HOST ?? '').trim();
  const port = String(env.PORT ?? '').trim() || '3000';
  if (WILDCARDS.has(host)) return `http://127.0.0.1:${port}/healthz`;
  const literal = host.replace(/^\[(.*)\]$/, '$1');
  return literal.includes(':')
    ? `http://[${literal}]:${port}/healthz`
    : `http://${literal}:${port}/healthz`;
};

// Compare real paths: run through a symlink (macOS /tmp, a linked checkout), argv[1] names the
// link while import.meta.url names its target, and a URL comparison would silently skip the
// check and exit 0.
const isEntrypoint = () => {
  if (!process.argv[1]) return false;
  try {
    return realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url));
  } catch {
    return false;
  }
};

if (isEntrypoint()) {
  fetch(healthcheckUrl(), { signal: AbortSignal.timeout(15_000) })
    .then((response) => process.exit(response.ok ? 0 : 1))
    .catch(() => process.exit(1));
}
