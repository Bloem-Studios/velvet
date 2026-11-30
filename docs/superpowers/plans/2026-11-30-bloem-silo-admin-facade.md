# Velvet in the Bloem Admin apps (Silo admin façade) — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The Bloem Admin apps can add `https://adult.wave-ninja.eu` as a server, sign in with Authentik, and show Velvet's Now Playing (with Stop/Terminate) and History.

**Architecture:** A Silo-shaped `/api/v2` façade inside Velvet's Node gateway (`apps/web/src/server/bloem/silo/`), mounted by one line in `server.js`. It runs Silo's native OAuth/PKCE handshake in front of Authentik, mints its own opaque tokens (Valkey, hashed), and translates Velvet Core's Phase 3 admin endpoints (called with the gateway's own service token) into Silo's session/history/command shapes.

**Tech Stack:** Node/Express 5, `openid-client` v6 (already used), the gateway's Valkey key-value store (`redis` v6 wrapper `src/server/redis.js` / `keyValueStore`), Node `crypto`, vitest.

**Spec:** `docs/superpowers/specs/2026-11-30-bloem-silo-admin-facade-design.md` (approved by Jim 2026-11-30), contracts in bloem-server `internal/apiv2/{oauth_handshakes,auth,auth_sessions,admin_sessions,admin_playback_history,admin_playback_commands,admin_playback_terminate,wire}.go` and `contracts/api/v2/openapi.json`; app decoders in bloem-admin-apple/android **`origin/main`** (local checkouts are stale).

## Global Constraints

- All code in `apps/web/src/server/bloem/silo/`; the only upstream edit is the mount line(s) in `apps/web/src/server/server.js` (+ a `docs/bloem/seams.md` row). No Core (Go) change. No new npm dependency.
- The phone never receives the gateway's `VELVET_SERVER_GATEWAY_TOKEN`; façade tokens are accepted only by façade routes.
- Façade tokens: opaque random (32 bytes, base64url), stored only as SHA-256 hashes; access 1 h, refresh 30 days rotating, one family per sign-in; the Authentik refresh token stored encrypted (AES-256-GCM, key `BLOEM_SILO_TOKEN_KEY`, 32 bytes base64). Completion codes single-use, 60 s; native-start flows single-use, 10 min.
- Only Authentik admins (the same check the web uses: `extractSessionPermissions(tokens)` from `apps/web/src/server/oidc-permissions.js` yields the admin permission) may sign in; every refresh re-checks with Authentik (refresh grant + UserInfo + admin) and a failure revokes the family → 401.
- Authentik scopes for the façade: `openid profile email offline_access`; no Authentik refresh token at sign-in → `error=login_failed`.
- Silo wire rules: snake_case; times RFC 3339 UTC with exactly 3 fractional digits and `Z`; ids strings; paged lists `{items, page:{has_more, next_cursor?}}` (omit `next_cursor` on the last page); error bodies `{"error":"<code>"}` with the HTTP status the apps expect (401 unauthenticated, 403 not admin, 404 unknown/unsupported route, 501 unsupported command).
- Android decoder rules must hold for every session and history row (see Decisions).
- No tokens, codes, emails or IPs in logs. Rate-limit every façade route with the gateway's `apiRateLimiter`.
- Env (CT192 `.env` + OpenBao `secret/infra/velvet/env`): `BLOEM_SILO_TOKEN_KEY`, `BLOEM_SILO_POSTER_KEY` (32 bytes base64), `BLOEM_SILO_SERVER_ID` (UUID). Missing any → the façade answers `/api/v2/*` with 404 (feature off) and logs one warning.
- Commit trailers: `Assisted-by: Claude Code (<model>)`, `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`. Lingui not involved (server-only).

## Decisions

- Provider list: `{password_login:false, items:[{id:"1", display_name:"Authentik", mode:"oauth", default:true, native_start_path:"/api/v2/auth/oauth/1/native/start"}]}`.
- App redirect: `org.siloserver.silo:/auth/callback?code=…&state=<app_state>&server=<BLOEM_SILO_SERVER_ID>&iss=<PUBLIC_URL origin>`; failures `…?error=<access_denied|login_failed|session_expired>&state=…&iss=…`.
- Authentik callback URI for the façade: `${PUBLIC_URL}/api/bloem/silo/oauth/callback` (added to Authentik provider 38 in Task 5).
- `POST /api/v2/auth/oauth/complete {code, code_verifier}` and `POST /api/v2/auth/refresh {refresh_token}` → `{access_token, refresh_token, expires_in: 3600, token_type: "Bearer", user:{id, username, display_name, is_admin:true}}` (`user.id` = Velvet account digest = SHA-256 per Core's `PrincipalIdentityDigest`; compute as Core does: `SubjectDigest("oidc_user\0"+issuer+"\0"+subject)` — copy the exact formula from `apps/server/internal/httpapi/authorization.go:77-95` and `storage/client_policy.go:115`).
- Session row mapping (Velvet `LiveSession` → Silo `AdminPlaybackSession`): as the spec's "Sessions" paragraph; `media_type` `"movie"` for every row (decodes in both apps; spec left "video" to the builder → `"movie"` chosen); `user_id` = `profile_id` = accountDigest; numbers: `position_seconds` float, `file_duration` int|null, kbps ints = `Math.round(bitrate/1000)`; `is_paused:false`; `transcode_audio: intent==="transcode"`.
- History row mapping as the spec's "History" paragraph; `ended_at` = `endedAt ?? lastActivityAt`.
- Stop receipt `{command_id, sequence, outcome:"applied", delivery:"server"}`; Core 404 → HTTP 404 `{"error":"session_not_found"}`; terminate receipt `{session_id, authority_revoked:true, already_revoked, durable_state:"stopped", client_notified:false, delivery:"server", command_id?}` (Core 404 → `already_revoked:true`, still 200).
- Poster URL `/api/bloem/silo/poster/<payload>.<sig>`, payload = base64url(`sceneId|libraryId|expUnixSeconds`), sig = base64url(HMAC-SHA256(key, payload)), valid 3600 s.
- `/api/v2/events/ws-ticket` → 501 `{"error":"not_supported"}` (the apps then poll every 60 s).

## Review Focus

1. **A code or refresh token replayed** (app retry, attacker): single use enforced atomically (`setIfAbsent`/`deleteIfEquals`), second use → 400/401, and a replayed *refresh* token revokes the whole family (theft signal). Test in Task 1: `test_refresh_reuse_revokes_family`.
2. **Removed from Velvet Admins in Authentik**: next refresh → 401 and the family is gone. Test in Task 2: `test_refresh_rechecks_authentik_admin`.
3. **Android decoder strictness**: a session with `durationMs` 0/null, no profile name, no device label still produces every Android-required key with the right JSON type. Test in Task 3: `test_session_rows_satisfy_android_required_fields` (fixtures with nulls).
4. **Core unreachable or 503** while the app polls: façade returns 503 `{"error":"service_unavailable"}` (app shows the section error), never 500 with a stack, never leaks the service token. Test in Task 3: `test_core_failure_maps_to_503`.
5. **Native start from another origin or with a bad challenge**: plain-text 400 like Silo, no redirect to the app. Test in Task 2: `test_native_start_rejects_bad_challenge_and_origin`.

---

### Task 1: Token store and crypto primitives

**Files:** Create `apps/web/src/server/bloem/silo/tokenStore.js`, `apps/web/src/server/bloem/silo/crypto.js`, `__tests__/tokenStore.test.js`.

**Interfaces — Produces:**
- `crypto.js`: `randomToken(): string` (32 bytes base64url); `sha256b64url(s): string`; `pkceS256(verifier): string`; `sealSecret(plain, keyB64): string` / `openSecret(sealed, keyB64): string` (AES-256-GCM, iv‖tag‖ciphertext base64url); `signPoster(payload, keyB64)`, `verifyPoster(token, keyB64, nowSeconds): {sceneId, libraryId} | null`.
- `tokenStore.js`: `createSiloTokenStore({ store, tokenKey, now = () => Date.now() })` returning
  - `createFlow({ codeChallenge, appState }): Promise<string /*flowId*/>`; `takeFlow(flowId): Promise<{codeChallenge, appState} | null>` (single use, 10 min)
  - `createCompletionCode({ codeChallenge, identity, authentikRefreshToken }): Promise<string>`; `redeemCompletionCode(code, codeVerifier): Promise<{identity, authentikRefreshToken} | null>` (single use, 60 s, PKCE checked)
  - `issueTokens(identity, authentikRefreshToken, familyId?): Promise<{accessToken, refreshToken, expiresIn: 3600}>`
  - `verifyAccessToken(accessToken): Promise<identity | null>`
  - `useRefreshToken(refreshToken): Promise<{identity, authentikRefreshToken, familyId} | null>` (single use; reuse of an already-used refresh token revokes the family and returns null)
  - `revokeFamily(familyId): Promise<void>`
  - `identity` = `{ subject, issuer, accountDigest, displayName, email, username }`.
- `store` is the gateway's key-value store interface (`get`, `set(key, value, ttlSeconds)`, `del`, `setIfAbsent`, `deleteIfEquals`); keys prefixed `bloem:silo:`; only hashes of tokens/codes as keys.

- [ ] **Step 1: Failing tests** (in-memory fake store implementing those 5 methods + fake clock): `test_flow_single_use_and_expiry`, `test_completion_code_pkce_and_single_use` (wrong verifier → null; second redeem → null; after 61 s → null), `test_issue_and_verify_access_token_expiry` (valid until 3600 s), `test_refresh_rotates` (new pair; old refresh → null), `test_refresh_reuse_revokes_family` (reusing a used refresh token → null AND the newer access/refresh of that family stop working), `test_authentik_refresh_token_is_encrypted_at_rest` (stored values contain no plaintext token), `test_poster_signature_and_expiry`.
- [ ] **Step 2: Run** `cd apps/web && npx vitest run src/server/bloem/silo` → FAIL.
- [ ] **Step 3: Implement.** Family record `bloem:silo:family:<id>` holds `{identity, authentikRefreshTokenSealed, revoked}`; access/refresh keys point at the family; used refresh tokens kept as tombstones until their expiry to detect reuse.
- [ ] **Step 4: Run** → PASS; eslint clean.
- [ ] **Step 5: Commit** `feat(bloem): Silo façade token store`.

### Task 2: Discovery, sign-in, status

**Files:** Create `apps/web/src/server/bloem/silo/router.js` (`createSiloFacadeRouter(deps)`), `authRoutes.js`, `identity.js` (Core-compatible account digest), `__tests__/authRoutes.test.js`; Modify `apps/web/src/server/server.js` (construct deps and `app.use(createSiloFacadeRouter(...))` **before** the Velvet API proxy/gateway mounts and the SPA fallback), `docs/bloem/seams.md`.

**Interfaces:**
- Consumes Task 1.
- Produces `createSiloFacadeRouter({ env, store, oidc, core, logger, rateLimiter, publicUrl, version, startedAt })` where `oidc` = `{ discovery, buildAuthorizationUrl, authorizationCodeGrant, refreshTokenGrant, fetchUserInfo, randomState, randomNonce, clientId, clientSecret, authority }` (the gateway's existing `oidcClient` object) and `core` = Task 3's client; `requireSiloAdmin` middleware (Bearer façade access token → `req.siloIdentity`, else 401 `{"error":"unauthenticated"}`).
- Routes: `GET /api/v1/health` → `{status:"ok", server_name:"Velvet", version}`; `GET /api/v2/system/identity` → `{server_id, server_name:"Velvet"}`; `GET /api/v2/auth/providers`; `GET /api/v2/auth/oauth/1/native/start`; `GET /api/bloem/silo/oauth/callback`; `POST /api/v2/auth/oauth/complete`; `POST /api/v2/auth/refresh`; `POST /api/v2/auth/logout`; `GET /api/v2/admin/server/status` (`requireSiloAdmin`) → `{started_at, restart_required:false, restart_requested:false, version}`.
- `identity.js`: `velvetAccountDigest(issuer, subject): string` matching Core.

- [ ] **Step 1: Failing tests** (supertest-style with the app's existing test helpers; fake `oidc` and in-memory store): `test_health_identity_providers_shapes`, `test_native_start_rejects_bad_challenge_and_origin` (missing/short challenge, method≠S256, missing app_state → plain-text 400; Host not the public origin → 400), `test_native_start_redirects_to_authentik_with_facade_callback_and_offline_access`, `test_callback_admin_redirects_to_app_with_code_state_server_iss`, `test_callback_non_admin_redirects_with_access_denied`, `test_callback_without_authentik_refresh_token_is_login_failed`, `test_complete_issues_tokens_and_pushes_profile` (uses Phase 3 `pushAccountProfile` with the Authentik access token), `test_complete_wrong_verifier_or_reuse_400`, `test_refresh_rotates_and_rechecks_authentik_admin`, `test_refresh_rechecks_authentik_admin` (refresh grant ok but no admin → 401 + family revoked), `test_logout_revokes`, `test_status_requires_facade_token` (gateway token or a browser session cookie → 401), `test_identity_digest_matches_core` (fixture issuer/subject → the digest Core computes; take a known value from a Core test or compute from the Go formula), `test_facade_off_without_env` (missing env → `/api/v2/*` 404).
- [ ] **Step 2: Run** `npx vitest run src/server/bloem/silo` → FAIL.
- [ ] **Step 3: Implement**; mount in `server.js` with one block; seam row.
- [ ] **Step 4: Run** new tests + `npx vitest run src/server` → PASS (known load-flaky: trust-policy-guard passes alone); tsc/eslint clean.
- [ ] **Step 5: Commit** `feat(bloem): Silo sign-in and discovery for the Bloem Admin apps` + seam row.

### Task 3: Sessions, capabilities, commands

**Files:** Create `apps/web/src/server/bloem/silo/core.js` (`createCoreClient({ baseUrl, serviceToken, fetchImpl })`), `sessions.js` (mapping + routes), `__tests__/sessions.test.js`, `__tests__/fixtures/` (Velvet live JSON incl. nulls); Modify `router.js`.

**Interfaces:**
- `core.js`: `listLive(): Promise<LiveSession[]>`, `listHistory(params): Promise<{items, nextCursor}>`, `stopSession(id): Promise<'stopped'|'not_found'>`, `getCover(libraryId, sceneId): Promise<Response>`; all with `Authorization: Bearer <serviceToken>`, `Velvet-API-Version: v1`, 10 s timeout; non-2xx (except mapped 404) → `CoreUnavailableError`.
- `sessions.js`: `toSiloSession(live, { posterUrl, now }): object`; routes `GET /api/v2/admin/sessions` (`limit`, `cursor`, `user_id` filter applied in the façade), `GET /api/v2/admin/sessions/capabilities`, `POST /api/v2/admin/sessions/:id/(stop|terminate)`, `POST …/(pause|resume|message)` → 501, `POST /api/v2/events/ws-ticket` → 501, catch-all `/api/v2/*` → 404 `{"error":"not_found"}` (after all façade routes).

- [ ] **Step 1: Failing tests**: `test_session_mapping_fields_units_and_time_format`, `test_session_rows_satisfy_android_required_fields` (assert presence and JSON type of `session_id,user_id,username,profile_id,media_title,media_type,play_method,position_seconds(number),file_duration(key present),is_paused(boolean)`, `transcode_audio` boolean, every bitrate an integer or null — run over fixtures with null duration, empty names, no device), `test_session_rows_satisfy_ios_required_fields`, `test_sessions_envelope_and_user_filter`, `test_stop_and_terminate_receipts` (incl. Core 404 cases), `test_unsupported_commands_501_and_ws_ticket_501`, `test_unknown_v2_route_404_json`, `test_core_failure_maps_to_503`, `test_all_admin_routes_require_facade_token`.
- [ ] **Step 2–4:** as Task 2.
- [ ] **Step 5: Commit** `feat(bloem): Silo admin sessions and commands from Velvet's play log`.

### Task 4: History and posters

**Files:** Create `apps/web/src/server/bloem/silo/history.js`, `posters.js`, tests; Modify `router.js`.

**Interfaces:** `toSiloHistoryEntry(viewing): object`; `GET /api/v2/admin/playback-history` (`limit` 1–200 default 50, `cursor`, `user_id`/`profile_id` → `accountDigest`, `completed` `all|true|false`; others ignored) → envelope with Core's `nextCursor` as `next_cursor`; `GET /api/v2/admin/playback-history/capabilities`; `GET /api/bloem/silo/poster/:token` (no auth; HMAC + expiry; streams Core cover with `Cache-Control: private, max-age=3600`; bad/expired → 404).

- [ ] **Step 1: Failing tests**: `test_history_mapping_and_android_required_fields`, `test_history_paging_passes_cursor`, `test_history_filters_map_to_core`, `test_poster_valid_streams_cover`, `test_poster_bad_or_expired_404`, `test_session_poster_url_is_signed_and_resolves` (end-to-end through Task 3's mapping).
- [ ] **Step 2–4:** as Task 2.
- [ ] **Step 5: Commit** `feat(bloem): Silo playback history and signed posters`.

### Task 5: Deploy and live check

- [x] **Step 1:** Land on `bloem`; `bloem/scripts/build-images.sh --save /tmp/bloem-velvet`; `bloem/scripts/smoke.sh`.
- [ ] **Step 2: Secrets** (develop, never on a command line): generate the three values into a 0600 JSON file, `bao-dev bao kv patch -mount=secret infra/velvet/env @file`, verify by checksum, write them into CT192 `.env` (0600, backup first) from the same file, shred. Pass the three vars to velvet-web in `infrastructure/velvet/compose.override.bloem.yaml`.
- [ ] **Step 3: Authentik**: add `https://adult.wave-ninja.eu/api/bloem/silo/oauth/callback` to provider 38's redirect URIs (`ak shell` script in `infrastructure/velvet/`, idempotent); keep the web callback.
- [ ] **Step 4: Deploy** with `deploy-images.sh` (dry run first); scan queue once.
- [ ] **Step 5: Live check (scripted)**: a temporary **admin** test user (`test_user.py`), a script `infrastructure/velvet/silo_facade_check.py` that plays the app: health → identity → providers → native start with a real PKCE pair → Authentik flow executor (as `sso_check.py`) → captures the `org.siloserver.silo:` redirect (code/state/server/iss) → complete → `/api/v2/admin/server/status` → sessions → history → refresh → logout; plus a viewer test user → `access_denied`. Remove test users. Then Jim adds the server in his Bloem Admin app and signs in.
- [ ] **Step 6: Record**: infrastructure `velvet/README.md` + `OPERATIONS.md`; fork `docs/bloem/README.md` (façade merge notes: the mount line, routes, env); push both.

## Rulings made during execution (2026-11-30)

Decisions taken by the controller while building, each with its cost if wrong (from the SDD ledger):

- admin check = the web's hasVelvetAdministratorClaim (UserInfo admin role), not extractSessionPermissions (which only yields media:download; plan text was wrong) — cost if wrong: none (same rule as the web).
- token response is a superset (iOS requires next, user.email/role/permissions/download_allowed/password_change_required) — cost if wrong: none.
- an Authentik outage during refresh revokes the family (401, re-sign-in) rather than Silo's 503 — cost if wrong: one extra sign-in after an Authentik outage.
- /api/v1/health answered by the façade only for requests without Velvet-API-Version/Velvet-Device-Class/session cookie (Velvet's own health page keeps its route) — cost if wrong: health shows the façade's JSON to cookieless clients.
- poster URL expiry rounded up to 10-min steps (valid 3600–4200 s) so the app's image cache key is stable across polls — cost if wrong: links live up to 10 min longer.
- stop answers 202 (Silo's applied-command status); delivery:"server" kept per Decisions (apps don't read receipts) — cost if wrong: none today.
- series_title "" instead of null (Android decoder) — cost if wrong: empty string shown nowhere.
- non-admin → not_permitted instead of spec's access_denied (Silo vocabulary; apps show "isn't allowed"). Cost if wrong: one string.
- Strict Valkey reads (final review): a Valkey outage is 503 (the app retries), never 401 or fail-open; the token store refuses a store without getStrict.
- Deferred: public version on cookieless /api/v1/health (as Silo); no helmet headers on façade answers; façade off until restart if OIDC discovery fails at boot (as the web); one binder cookie name (a second start in the same browser ends the first); refresh token spent before a failed issueTokens; media_file_id carries the scene id.
