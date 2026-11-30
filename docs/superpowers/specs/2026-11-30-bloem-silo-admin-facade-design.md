# Velvet as a server in the Bloem Admin apps (Silo admin façade) — design

Status: draft for Jim's review, 2026-11-30. Fork: github.com/Bloem-Studios/velvet, branch `bloem`. Deployment: CT192,
https://adult.wave-ninja.eu. Builds on Phase 3/4 (play log, Now Playing, Play History) of
`2026-11-29-bloem-libraries-and-admin-activity-design.md`.

## Intent

Jim runs Bloem (Silo-derived) and Velvet side by side. The Bloem Admin apps (iOS, Android) already hold several
servers and show "All servers": each server's Now Playing and History as its own section under one summary
(`bloem-admin-apple` `AllServersView.swift`, `AggregateStreamsView.swift`; Android `AllServersScreen.kt`). Jim wants
Velvet's streams and history there too, so he watches everything from one app ("Do the API", 2026-11-30, after the
Velvet→Bloem assessment recommended Silo-shaped admin endpoints). He chose: **Velvet becomes a second server in the
apps** (option 1) over bloem-server aggregating Velvet (option 2).

## Goals

- In the Bloem Admin apps, "Add server" with `https://adult.wave-ninja.eu` works: the app recognises a Silo server,
  offers "Sign in with Authentik", and after sign-in treats Velvet as an admin server.
- Velvet's live streams appear in the app's Now Playing (per-server section and All servers), refreshed by the app's
  1-minute fallback poll; **Stop** and **Terminate** work; Velvet's viewings appear in History with paging and the
  filters the apps send (user, completed).
- Posters render on session cards.
- No change to the Bloem Admin apps, to bloem-server, or to Velvet's Core server; everything lives in Velvet's web
  gateway (Bloem files, `apps/web/src/server/bloem/silo/`) plus one mount seam.

## Non-goals

- Pause, resume and send-message (Velvet cannot command a browser player); the façade reports them unsupported.
- Insights, settings, users, libraries and every other Silo admin screen: the app shows them as unavailable for this
  server ("plain Silo" fallbacks already exist for 403/404/501).
- The live-update WebSocket (`/api/v2/events/ws-ticket` answers 501, the app polls once a minute).
- Password sign-in (Velvet has no passwords; Authentik only).
- Non-admin viewers using the app.

## Anti-goals

- **Never put the gateway's own Core credential (`server:admin` bootstrap token) on a phone.** The app only ever holds
  façade-minted tokens.
- **No viewing data to anyone but a Velvet admin.** A token outlives an Authentik removal by at most one access-token
  lifetime.
- **No fork drift in upstream code** beyond one mount line in the gateway and its seam row.

## Constraints (from the code)

- Apps' server URL is an HTTPS origin only; all paths are fixed Silo paths (`/api/v1/health`, `/api/v2/...`). Requests
  without `Velvet-API-Version` never reach Velvet Core through the gateway today, so the façade routes must be mounted
  in the gateway before Velvet's own routing, for exactly the Silo paths below.
- Add-server sequence (bloem-admin-apple `AdminSignIn.swift`, `StatusAPI.swift`, `OAuthModels.swift`): `GET /api/v1/health`
  (all fields optional) → `GET /api/v2/system/identity` (`{server_id}`) → `GET /api/v2/auth/providers`
  (`{password_login, items[{id, display_name, mode, default, native_start_path}]}`) → native OAuth → admin check
  `GET /api/v2/admin/server/status` (200 with `started_at`, `restart_required`, `restart_requested`).
- Native OAuth contract: bloem-server `internal/apiv2/oauth_handshakes.go` (`startNativeOAuthLogin`, line ~122 doc) and
  `auth.go` (`completeOAuthLogin`): the app opens `<base><native_start_path>?code_challenge=<S256>&code_challenge_method=S256&app_state=…`
  in the system browser; the flow ends on `org.siloserver.silo:/auth/callback?code&state&server&iss` (iss = the origin);
  the app redeems the code within 60 s at `POST /api/v2/auth/oauth/complete` with `code_verifier`, receiving
  `{access_token, refresh_token, expires_in, user{…}}`; refresh via `POST /api/v2/auth/refresh`; failures as
  `error=<reason>` on the app redirect.
- Sessions/history contracts: bloem-server `contracts/api/v2/openapi.json`, `internal/apiv2/admin_sessions.go`,
  `admin_playback_history.go`, `admin_playback_commands.go`, `admin_playback_terminate.go`, `wire.go` (envelope
  `{items, page{has_more, next_cursor?}}`; RFC 3339 UTC with exactly 3 fractional digits and `Z`; ids opaque strings).
- Decoders: iOS requires few fields; **Android** (`AdminSession.kt`, `PlaybackHistoryEntry.kt`, `Json{ignoreUnknownKeys}`)
  requires `session_id, user_id, username, profile_id, media_title, media_type, play_method, position_seconds,
  file_duration (present, may be null), is_paused`, non-null `transcode_audio`, and integer JSON for `Int?` fields;
  history requires `session_id, user_id, username, media_title, media_type, completed, started_at`. A decode error fails
  that server's section, not the app.
- Posters are fetched **without** Authorization; a failure shows a placeholder.
- Velvet data source: Core's `GET /api/v1/bloem/admin/activity/live|history|accounts` and
  `DELETE …/live/{sessionId}` (Phase 3), called by the gateway with its own `server:admin` service token.

## Approaches

| | What | Trade-off | Verdict |
|---|---|---|---|
| **1. Velvet as a second server** | Silo-shaped `/api/v2` façade + Authentik-backed native sign-in in Velvet's gateway | All work in the Velvet fork; apps and bloem-server untouched; separate section per server (already built) | **Chosen by Jim** |
| 2. bloem-server aggregates Velvet | bloem-server holds a Velvet token and merges Velvet sessions into its own list | No second login, but a cross-server feature in bloem-server against its Silo-merge discipline; Velvet streams blur into Bloem's users | Rejected |
| 3. Apps learn Velvet's native API | New client code on iOS and Android | Two app codebases for no gain | Rejected |

## Design

All new code in `apps/web/src/server/bloem/silo/` (Node/Express, the gateway), mounted by one line in `server.js`
ahead of the Velvet API routing, for exactly: `/api/v1/health`, `/api/v2/system/identity`, `/api/v2/auth/providers`,
`/api/v2/auth/oauth/1/native/start`, `/api/bloem/silo/oauth/callback`, `/api/v2/auth/oauth/complete`,
`/api/v2/auth/refresh`, `/api/v2/auth/logout`, `/api/v2/admin/server/status`, `/api/v2/admin/sessions`,
`/api/v2/admin/sessions/capabilities`, `/api/v2/admin/sessions/{id}/{pause|resume|stop|message|terminate}`,
`/api/v2/admin/playback-history`, `/api/v2/admin/playback-history/capabilities`, `/api/v2/events/ws-ticket`,
`/api/bloem/silo/poster/{token}`. Anything else under `/api/v2` → 404 JSON (`{"error":"not_found"}`), which the apps
treat as "not supported here".

**Sign-in (native OAuth, PKCE):**
1. `GET /api/v2/auth/providers` → `{password_login:false, items:[{id:"1", display_name:"Authentik", mode:"oauth",
   default:true, native_start_path:"/api/v2/auth/oauth/1/native/start"}]}`.
2. `…/native/start?code_challenge&code_challenge_method=S256&app_state` → validate (43-char challenge, S256, app_state
   present), keep a pending flow (challenge, app_state, 10 min) and run the gateway's existing Authentik client
   (openid-client, PKCE, `offline_access` if the provider allows it) with a **separate redirect URI**
   `https://adult.wave-ninja.eu/api/bloem/silo/oauth/callback` (add it to Authentik provider 38's redirect URIs).
3. Callback: exchange the code, read UserInfo; require the admin role (the same role mapping as the web sign-in:
   "Velvet: roles" → `admin`, i.e. group Velvet Admins). Not admin → app redirect with `error=not_permitted` (Silo's reason; changed from `access_denied` at the final review, 2026-11-30, so both apps say "isn't allowed to sign in"). Admin → mint
   a single-use 60-second **completion code** bound to the PKCE challenge and 302 to
   `org.siloserver.silo:/auth/callback?code=…&state=<app_state>&server=<server_id>&iss=https://adult.wave-ninja.eu`.
4. `POST /api/v2/auth/oauth/complete {code, code_verifier}` → verify S256(verifier) = challenge, single use, ≤60 s →
   mint `{access_token (opaque, 1 h), refresh_token (opaque, 30 days, rotating), expires_in, user{id, username,
   display_name, is_admin:true}}`. Also pushes the account profile (Phase 3 `pushAccountProfile`) so names are fresh.
5. `POST /api/v2/auth/refresh {refresh_token}` → rotate; re-checks Authentik with the stored Authentik refresh token
   (UserInfo + admin role); if the user is gone or no longer admin → 401 and the token family is revoked.
6. `POST /api/v2/auth/logout` revokes the family.

**Token store:** Valkey (already in the stack and reachable from velvet-web? — builder verifies; else a gateway-local
file store under `/srv/velvet/data/web`), keys `bloem:silo:access:<sha256>` / `refresh:<sha256>` (hashes only, never the
token), value `{subject, issuer, family, expiresAt, authentikRefreshToken (encrypted with a key from env
BLOEM_SILO_TOKEN_KEY)}`; TTLs = lifetimes. `BLOEM_SILO_TOKEN_KEY` (32 random bytes, base64) and
`BLOEM_SILO_POSTER_KEY` (HMAC) live in CT192 `.env` and OpenBao `secret/infra/velvet/env`.

**Identity and status:** `GET /api/v1/health` → `{status:"ok", server_name:"Velvet", version:<velvet version>}`;
`/api/v2/system/identity` → `{server_id:<stable UUID from env BLOEM_SILO_SERVER_ID>, server_name:"Velvet"}`;
`/api/v2/admin/server/status` (façade token) → `{started_at:<gateway start>, restart_required:false,
restart_requested:false, version}`.

**Sessions** (`GET /api/v2/admin/sessions`, façade token): read Core live; map each `LiveSession` to
`AdminPlaybackSession`: `session_id`=sessionId; `user_id`=`profile_id`=accountDigest; `username`=displayName ‖ email ‖
"Unknown"; `media_item_id`=sceneId; `media_title`=sceneTitle; `media_type`="movie" for movie libraries
(`BLOEM_MOVIE_LIBRARY_IDS`) else "video"; `library_id`/`library_name`; `play_method`=`effective_play_method`=intent
(`direct|remux|transcode`); `video_decision`/`audio_decision` from intent; `position_seconds`=positionMs/1000;
`file_duration`=round(durationMs/1000) or null; `is_paused`=false (Velvet does not know; documented);
`started_at`=startedAt, `updated_at`=lastActivityAt (3-digit ms, Z); `client_ip`, `client_label`=deviceLabel,
`client_name`="Velvet Web", `device_platform`="web"; `stream_location`="remote"; `transcode_audio`=intent=="transcode";
bitrates kbps = round(bitrate/1000) (Velvet `bitrate` is bits/s; builder confirms); `reporting_node`="velvet";
`has_playback_control`=false; `poster_url`=signed façade poster URL; everything else null or omitted per the OpenAPI
nullability. Paging: Core live has ≤200 rows → one page (`has_more:false`).

**Capabilities:** `…/sessions/capabilities` and `…/playback-history/capabilities` list only the fields Velvet fills and
an empty adaptation-reason vocabulary.

**Commands:** `…/{id}/stop` and `…/{id}/terminate` → Core `DELETE /api/v1/bloem/admin/activity/live/{id}` → Silo
receipts (`{command_id, sequence, outcome:"applied", delivery:"server"}` / `{session_id, authority_revoked:true,
already_revoked, durable_state:"stopped", client_notified:false, delivery:"server", command_id?}`); 404 from Core →
`already_revoked:true` for terminate, `outcome:"not_found"` for stop (builder checks the enum).
`pause|resume|message` → 501 `{"error":"not_supported"}`.

**History** (`GET /api/v2/admin/playback-history?limit&cursor&user_id&profile_id&completed`): Core history with
`accountDigest`=user_id, `completed`, `limit`, `cursor` (Core's cursor passed through as `next_cursor`); one row per
Velvet *viewing*: `session_id`=viewing id, `ended_at`=endedAt ‖ lastActivityAt, `end_position_seconds`=furthest/1000,
`duration_seconds`, `played_seconds`=watchedMs/1000, `paused_seconds`=0, `completed`, `end_reason`="stopped" when ended
else null, the same identity/item/delivery fields as sessions, `series_title`/`season_number`/`episode_number` null.
Other filters the apps don't send are ignored.

**Posters:** `poster_url` = `/api/bloem/silo/poster/<base64url(sceneId|libraryId|exp)>.<hmac>` valid 1 h; the route
checks the HMAC and expiry, fetches the scene cover from Core with the gateway's service token, and streams it with
`Cache-Control: private, max-age=3600`.

**Security:** façade tokens are only accepted by façade routes (never by Velvet's own API); every admin route
re-checks the stored subject's admin flag at mint/refresh time; rate limits as the gateway's API limiter; no tokens,
emails or IPs in logs; tokens compared by hash; completion codes and flows single-use.

## Testing

Gateway vitest (`apps/web/src/server/bloem/silo/__tests__/`): providers/identity/health shapes; native start
validation; callback admin check (admin → redirect with code/state/server/iss; non-admin → error); complete with
correct/incorrect verifier, reuse, expiry; refresh rotation, family revocation, Authentik re-check failure → 401;
sessions/history mapping against **fixture JSON decoded by Android's required-field rules and iOS's** (a test that
asserts every Android-required key is present with the right JSON type); stop/terminate receipts; unsupported
commands 501; poster HMAC/expiry; unknown `/api/v2/*` → 404 JSON. Live: add the server in the iOS or Android Bloem
Admin app (Jim), sign in with Authentik, see a stream and a history row, Stop it.

## Settled after the builder check (2026-11-30)

- **App versions:** both apps' current `origin/main` speak this protocol (iOS `BloemAdmin/Servers/AdminSignIn.swift`,
  `Networking/OAuthModels.swift`, `Networking/API/StatusAPI.swift`, `Streams/AdminSession.swift`,
  `Networking/API/SessionsAPI.swift` reading `/api/v2/admin/sessions`; Android `AdminSession.kt`, `HistoryApi.kt`).
  Local checkouts on develop are hundreds of commits behind; read `origin/main`. No `/api/v1/admin/*` surface is needed.
- **Refresh tokens:** Authentik provider 38 has the `offline_access` scope mapping and 30-day refresh validity, so the
  façade requests `openid profile email offline_access` and stores the Authentik refresh token (encrypted). If a sign-in
  returns no Authentik refresh token, the sign-in fails (`error=login_failed` on the app redirect) rather than issuing a
  façade refresh token that could not be re-checked (my call: keeps the anti-goal).
- **Query parameters:** the apps send `limit`, `cursor`, `user_id`, `profile_id`, `completed` for history and `limit`,
  `cursor`, `user_id` for sessions (iOS `ActivityAPI.swift`, `SessionsAPI.swift`; Android `HistoryApi.kt`); the bloem-server
  OpenAPI names are the same. Others are ignored.
- **Token store:** Valkey (`VELVET_REDIS_URL`, `redis://valkey:6379`, already used by velvet-web).
- **Stop receipt outcome** enum is `applied|replayed`; a stop of a session Core no longer has → 404 `session_not_found`
  (the apps already handle a stop on a vanished session), terminate → `already_revoked:true`.

## Left to the builder

Exact receipt enum values (from bloem-server), the Valkey-vs-file token store after checking the gateway's
connections, the Authentik scopes (`offline_access`), the server_id persistence, the exact OpenAPI-nullable field set
to emit, and whether `media_type` "video" decodes cleanly in both apps (else "movie" for all).
