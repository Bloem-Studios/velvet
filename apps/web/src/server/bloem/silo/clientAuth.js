import { sendProblem } from './problem.js';

// Bloem: the Silo client apps' sign-in (step 1 of docs/superpowers/specs/2026-12-01-bloem-silo-client-api-design.md):
// discovery (system/info, system/setup, branding, health), password login with a Velvet app password (a device
// credential), device-code sign-in with the /activate page, refresh, logout, account, profiles, libraries.
//
// `registerClientAuthRoutes(router, deps)` registers the routes and returns `requireSiloUser`: middleware that
// accepts a client access token and sets `req.siloUser = { identity, core }` (core = deps.userCore.forCredential(...),
// Core calls as the user) or answers 401 problem+json. Stub until step 1 lands.
export function registerClientAuthRoutes(router, deps) {
  void router;
  void deps;
  return (req, res) => sendProblem(res, 401, 'unauthenticated');
}
