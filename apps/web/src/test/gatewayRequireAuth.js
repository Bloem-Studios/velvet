import fs from 'node:fs';
import vm from 'node:vm';

const serverSource = fs.readFileSync(new URL('../server/server.js', import.meta.url), 'utf8');

/**
 * The gateway's production requireAuth, run from server.js itself (as the gateway tests in
 * src/server/__tests__ do) without starting the server: a browser session passes with req.user
 * unset, a player credential sets req.user, anything else is refused.
 */
export function gatewayRequireAuth(deviceIdentity) {
  const start = serverSource.indexOf('const requireAuth =');
  const end = serverSource.indexOf('// Unified auth user accessor', start);
  if (start < 0 || end < 0) throw new Error('requireAuth not found in server.js');
  return vm.runInNewContext(`${serverSource.slice(start, end)}\nrequireAuth`, { deviceIdentity });
}
