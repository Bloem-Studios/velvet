# Bloem Phase 3: admin Now Playing and Play History — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Admins see who is watching what right now (with name, title, progress, delivery, IP and device, and a Stop button) and a searchable history of every play across all accounts.

**Architecture:** A fork-owned migration track creates `bloem_` tables after upstream's migrations. A Go package `internal/bloem/activity` keeps a play log fed by two one-line hooks in upstream playback handlers (session created, activity reported) and serves admin endpoints registered through one seam in the route table. The Web gateway forwards the client IP and User-Agent on playback-plan requests and pushes each user's Authentik name and email to Core at sign-in. Two new admin sections in the web app poll those endpoints.

**Tech Stack:** Go 1.27 (net/http, database/sql, PostgreSQL 18 test lane), OpenAPI + `@hey-api` generated TS SDK, Node/Express gateway, React + TanStack Query + Lingui, vitest.

**Spec:** `docs/superpowers/specs/2026-11-29-bloem-libraries-and-admin-activity-design.md`, section "Phase 3 — admin Activity and History" (plus Constraints and Anti-goals).

## Global Constraints

- **Minimal seams.** Bloem code lives in `apps/server/internal/bloem/`, `apps/web/src/bloem/`, `apps/web/src/server/bloem/`. A new file inside an upstream package (e.g. `internal/httpapi/bloem_*.go`, `internal/storage/bloem_*.go`) is allowed when Go visibility requires it. Every upstream file touched or added outside the Bloem-only paths gets a row in `docs/bloem/seams.md` citing its commit's short hash (rows may follow in a `docs(bloem)` commit right after).
- **Fork tables never enter upstream's migration registry** (`internal/storage/migrations_registry.go`). They live in their own ordered list with their own version table `bloem_schema_migrations`, run after upstream's in `storage.Open`, use only `bloem_`-prefixed tables and additive SQL (`CREATE TABLE IF NOT EXISTS`, `CREATE INDEX IF NOT EXISTS`). Upstream tables are never altered.
- **Never break playback or scans for the dashboard.** Hook failures are logged and swallowed; they never change the upstream response. No extra work per media segment request.
- **Viewing data is admin-only.** Every `/api/v1/bloem/admin/...` endpoint returns 403 to non-admins. No names, emails or IPs in logs.
- **Browser only** in this phase (Jim, 2026-11-29). Native apps / device credentials are out of scope; their sessions may appear without IP/device.
- **No new dependencies** (web or server). No change to upstream tables.
- **API contract:** each new route is in `apps/server/api/openapi.yaml`; the generated SDKs are regenerated (`make sdk-sync`; follow what Phase 2 commit `1d57dd8` did, including `VELVET_SKIP_NATIVE_SDK_CHECK=1` if the native SDK toolchain is unavailable) and committed; browser-reachable routes are in `apps/web/src/server/velvet-gateway-routes.js`.
- **Admin label:** the upstream admin section "Activity" (`operational-jobs`) already exists. The Bloem sections are **"Now Playing"** (hash `now-playing`) and **"Play History"** (hash `play-history`).
- **Lingui catalogs are not committed** (the image build extracts and compiles them).
- **Commit trailers:** `Assisted-by: Claude Code (<model>)` and `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Deploys to CT192 are at will (Jim, 2026-11-30: "deploy as needed at will"), with `infrastructure/velvet/deploy-images.sh` (dry-run first).

## Decisions (made here; the implementer does not revisit them)

- **Viewing = play-log row.** One row per viewing, not per playback session. A new session for the same account and scene joins the newest open row whose `last_activity_at` is within **30 minutes**; otherwise a new row starts. `bloem_play_log_sessions` links sessions to rows.
- **Watched time.** Per session, each `progress`/`stopped` event after a `started`/`progress` adds `clamp(position_ms − previous_position_ms, 0, elapsed_wall_ms × rate + 5000)`. Seeks forward and paused time add nothing. `furthest_position_ms` = max position seen.
- **Completed** = `furthest_position_ms ≥ 0.9 × duration_ms` (duration > 0).
- **Live** = rows of upstream `playback_sessions` with `status` not in (`revoked`, `failed`), `expires_at > now`, `activity_kind` in (`started`, `progress`) and `activity_occurred_at ≥ now − 90 s` (the player reports at most every 15 s; 90 s tolerates jitter and background tabs). Read-only access to that upstream table.
- **Stop** = upstream's own revoke path: `RevokePlaybackSession(ctx, id, "", true)` then `playbackCancellation.Cancel(id)`, and close the play-log row (`ended_at = now`). Soft stop: the viewer may press Retry.
- **Polling endpoints are not audited.** `GET` admin endpoints use upstream access `readCatalog` plus a handler-side administrator check (403 otherwise), because `administer` writes an audit row per request and Now Playing polls every 5 s. `DELETE` (Stop) uses `administer` (audited).
- **Client IP / UA.** Gateway headers `Bloem-Client-IP` and `Bloem-Client-UA` on `POST /api/v1/scenes/{sceneId}/playback-plans` only. Core trusts them only when `handler.gatewayPeers.Contains(request.RemoteAddr)`; otherwise it records nothing. The gateway's `req.ip` folds IPv6 to /64 — store what it sends.
- **Names.** `PUT /api/v1/bloem/account-profile` (caller's own account, `readCatalog` access, OIDC user principals only) stores `{displayName, email, preferredUsername}` against `PrincipalIdentityDigest(principal)` (= `owner_subject_digest`). The gateway calls it fire-and-forget after sign-in and after each successful UserInfo re-check.
- **Retention:** play log rows older than `VELVET_BLOEM_PLAY_LOG_RETENTION_DAYS` (default **365**) by `last_activity_at` are purged once a day; session context rows older than 7 days are purged with them.
- Velvet's in-app installation backup exports only upstream-registered tables; `bloem_` tables are covered by CT192's nightly `pg_dump` (`infrastructure/velvet/backup.sh`). Document this in Task 8.

## File structure

| Path | Responsibility |
|---|---|
| `apps/server/internal/bloem/schema/schema.go` | Fork migration list, `bloem_schema_migrations`, `Migrate(ctx, *sql.DB) error` |
| `apps/server/internal/storage/bloem_hooks.go` | `(*Database).BloemSQL() *sql.DB` accessor (new file in upstream package) |
| `apps/server/internal/storage/database.go` | Seam: call `schema.Migrate` after upstream `migrate` in `Open` |
| `apps/server/internal/bloem/activity/{types,store_write,store_read,device}.go` | Play log writes, queries, device label |
| `apps/server/internal/httpapi/bloem_activity.go` | Hook functions, admin handlers, `bloemRoutes()`, `SetBloemActivity` (new file in upstream package) |
| `apps/server/internal/httpapi/playback.go`, `routes.go` | Seams: two hook calls, one route-table append |
| `apps/server/internal/application/application.go` | Seam: construct the store, `httpapi.SetBloemActivity`, start the purge loop |
| `apps/server/api/openapi.yaml` + generated SDKs | Contract for 5 new operations |
| `apps/web/src/server/bloem/{accountProfile,clientHeaders}.js` | Gateway profile push, client header values |
| `apps/web/src/server/velvet-gateway-routes.js`, `velvet-server-gateway.js`, `server.js`, `oidc-session-refresh.js` | Seams: route entries/flag, header set, two profile-push calls |
| `apps/web/src/bloem/admin/{activityApi.ts,NowPlayingAdmin.tsx,PlayHistoryAdmin.tsx}` | Admin pages |
| `apps/web/src/app/pages/Admin.tsx` | Seam: two section entries + two lazy renders |

## Review Focus

1. **A replayed or out-of-order activity event** (the player retries a POST; upstream returns the stored activity without writing): the play log must not double-count watched time. Test in Task 3: `TestReplayedEventDoesNotAddWatchTime`.
2. **A seek-heavy or Retry-heavy viewing** (new session per seek outside transcodes, `useCanonicalPlaybackSource.ts`): must stay one History row with summed watch time, not ten rows. Test in Task 3: `TestNewSessionWithin30MinutesJoinsViewing`, and in Task 3 `TestSessionAfter30MinutesStartsNewViewing`.
3. **The hook failing** (bloem table missing, DB error): the viewer's playback-plan and activity requests still succeed with upstream's exact response. Test in Task 5: `TestPlaybackSucceedsWhenBloemStoreFails`.
4. **A forged `Bloem-Client-IP` from a browser or any non-gateway peer** must be ignored. Test in Task 5: `TestClientHeadersIgnoredFromNonGatewayPeer`.
5. **A viewer (non-admin) calling any admin endpoint, or a device token calling the profile PUT**, gets 403. Test in Task 6: `TestAdminActivityEndpointsRefuseViewers`, `TestAccountProfileRequiresOIDCUser`.

---

### Task 1: Fork migration track

**Files:**
- Create: `apps/server/internal/bloem/schema/schema.go`, `apps/server/internal/bloem/schema/schema_test.go`
- Create: `apps/server/internal/storage/bloem_hooks.go`
- Modify: `apps/server/internal/storage/database.go` (`Open`, right after `migrate(ctx, database)` ≈`:77-80`)
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Produces: `schema.Migrate(ctx context.Context, db *sql.DB) error`; `schema.CurrentVersion int64`; `(*storage.Database).BloemSQL() *sql.DB`. Tables (version `1`, name `activity`):
  - `bloem_account_profiles(account_digest TEXT PRIMARY KEY, display_name TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '', preferred_username TEXT NOT NULL DEFAULT '', updated_at TIMESTAMPTZ NOT NULL)`
  - `bloem_playback_session_context(session_id TEXT PRIMARY KEY, account_digest TEXT NOT NULL, library_id TEXT NOT NULL, scene_id TEXT NOT NULL, client_ip TEXT NOT NULL DEFAULT '', user_agent TEXT NOT NULL DEFAULT '', device_label TEXT NOT NULL DEFAULT '', intent TEXT NOT NULL DEFAULT '', executor TEXT NOT NULL DEFAULT '', executor_device TEXT NOT NULL DEFAULT '', width INT NOT NULL DEFAULT 0, height INT NOT NULL DEFAULT 0, bitrate BIGINT NOT NULL DEFAULT 0, created_at TIMESTAMPTZ NOT NULL)`
  - `bloem_play_log(id TEXT PRIMARY KEY, account_digest TEXT NOT NULL, library_id TEXT NOT NULL, scene_id TEXT NOT NULL, started_at TIMESTAMPTZ NOT NULL, last_activity_at TIMESTAMPTZ NOT NULL, ended_at TIMESTAMPTZ, watched_ms BIGINT NOT NULL DEFAULT 0, furthest_position_ms BIGINT NOT NULL DEFAULT 0, last_position_ms BIGINT NOT NULL DEFAULT 0, duration_ms BIGINT NOT NULL DEFAULT 0, completed BOOLEAN NOT NULL DEFAULT false, intent TEXT NOT NULL DEFAULT '', executor TEXT NOT NULL DEFAULT '', executor_device TEXT NOT NULL DEFAULT '', width INT NOT NULL DEFAULT 0, height INT NOT NULL DEFAULT 0, bitrate BIGINT NOT NULL DEFAULT 0, client_ip TEXT NOT NULL DEFAULT '', user_agent TEXT NOT NULL DEFAULT '', device_label TEXT NOT NULL DEFAULT '')` with indexes on `(last_activity_at DESC, id DESC)`, `(account_digest, scene_id, last_activity_at DESC)`, `(library_id, last_activity_at DESC)`.
  - `bloem_play_log_sessions(session_id TEXT PRIMARY KEY, play_id TEXT NOT NULL REFERENCES bloem_play_log(id) ON DELETE CASCADE, last_kind TEXT NOT NULL DEFAULT '', last_position_ms BIGINT NOT NULL DEFAULT 0, last_event_at TIMESTAMPTZ)`.

- [ ] **Step 1: Write failing tests** in `schema_test.go` as external package `schema_test` (storage imports schema, so an internal test importing `storagetest` would cycle); PostgreSQL lane, `storagetest.EmptyDSN(t)` / `storagetest.DSN(t)`:
  - `TestMigrateCreatesTablesAndRecordsVersion`: after `Migrate`, the four tables exist and `SELECT max(version) FROM bloem_schema_migrations` = `CurrentVersion`.
  - `TestMigrateIsIdempotent`: second `Migrate` returns nil and inserts no row.
  - `TestMigrateRefusesNewerForkSchema`: insert version `CurrentVersion+1` → `Migrate` returns an error containing `"bloem schema version"`.
  - `TestUpstreamMigrationsUnaffected`: on a DB opened with `storagetest.OpenDSN`, `SELECT max(version), count(*) FROM schema_migrations` is identical before and after `Migrate`, and a second `storage.Open` on that DSN succeeds (upstream's prefix validation still passes).
  - `TestStorageOpenRunsForkMigrations` (in `apps/server/internal/storage`, file `bloem_hooks_test.go`): `storage.Open` on an empty DSN creates `bloem_play_log`.
- [ ] **Step 2: Run** `cd apps/server && scripts/test-postgres.sh run go test ./internal/bloem/schema ./internal/storage -run 'Migrate|Upstream|ForkMigrations' -count=1` → FAIL (package/func missing).
- [ ] **Step 3: Implement** `schema.go`: a `[]step{version int64; name string; statements []string}` list; one transaction; advisory transaction lock key `0x626c6f656d6d6967` (distinct from upstream's `0x76656c7665746d67` keys); `CREATE TABLE IF NOT EXISTS bloem_schema_migrations(version BIGINT PRIMARY KEY, name TEXT NOT NULL, applied_at TIMESTAMPTZ NOT NULL)`; refuse when max > `CurrentVersion`; apply missing steps in order. `bloem_hooks.go`: `func (database *Database) BloemSQL() *sql.DB { return database.sql }`. Seam in `database.go`: `if err := schema.Migrate(ctx, database.sql); err != nil { … close and return fmt.Errorf("bloem migrations: %w", err) }`, matching how `Open` handles the upstream `migrate` error.
- [ ] **Step 4: Run** the Step 2 command → PASS; then `scripts/test-postgres.sh run go test ./internal/storage -count=1` (≈9 min) → PASS apart from nothing new.
- [ ] **Step 5: Commit** `feat(bloem): fork migration track with activity tables`; seam rows for `database.go` and `bloem_hooks.go`.

### Task 2: Device label

**Files:**
- Create: `apps/server/internal/bloem/activity/device.go`, `device_test.go`

**Interfaces:**
- Produces: `activity.DeviceLabel(userAgent string) string`.

- [ ] **Step 1: Write failing table test** `TestDeviceLabel` with these exact cases:
  - Chrome on Windows 10 UA → `"Chrome on Windows"`; Firefox on Linux → `"Firefox on Linux"`; Safari on iPhone (`iPhone; CPU iPhone OS 18_1 … Version/18.1 Mobile/… Safari/…`) → `"Safari on iPhone"`; Safari on Mac → `"Safari on macOS"`; Edge (`Edg/`) on Windows → `"Edge on Windows"`; Chrome on Android → `"Chrome on Android"`; Quest browser (`OculusBrowser/`) → `"Quest Browser"`; Samsung (`SamsungBrowser/`) on Android → `"Samsung Internet on Android"`; `""` → `""`; unknown `"curl/8.0"` → `"curl"`.
- [ ] **Step 2: Run** `go test ./internal/bloem/activity -run TestDeviceLabel` → FAIL.
- [ ] **Step 3: Implement** with ordered substring checks (browser: OculusBrowser, SamsungBrowser, Edg/, Firefox/, Chrome/ (not Chromium-branded others), Version/+Safari; OS: Windows, iPhone, iPad, Android, Mac OS X → macOS, Linux; fallback = product token before `/`). No regex library beyond stdlib; no dependency.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(bloem): device labels from user agents`.

### Task 3: Play log writes

**Files:**
- Create: `apps/server/internal/bloem/activity/types.go`, `store_write.go`, `store_write_test.go`

**Interfaces:**
- Consumes: Task 1 tables; Task 2 `DeviceLabel`.
- Produces:
  - `type Store struct{ db *sql.DB; now func() time.Time }`, `func NewStore(db *sql.DB) *Store`.
  - `type SessionStart struct{ SessionID, AccountDigest, LibraryID, SceneID, ClientIP, UserAgent, Intent, Executor, ExecutorDevice string; Width, Height int; Bitrate int64 }` → `(*Store).RecordSessionStart(ctx, SessionStart) error` (device label derived inside; upsert on `session_id`).
  - `type ActivityEvent struct{ SessionID, AccountDigest, LibraryID, SceneID, Kind string; PositionMS, DurationMS int64; Rate float64; OccurredAt time.Time }` → `(*Store).RecordActivity(ctx, ActivityEvent) error`.
  - `type Profile struct{ AccountDigest, DisplayName, Email, PreferredUsername string }` → `(*Store).UpsertProfile(ctx, Profile) error` (values trimmed; each capped at 200 chars).
  - `(*Store).EndSession(ctx, sessionID string) error` (sets the linked row's `ended_at = now` if null).
- Rules: see "Decisions" (30-minute join, watched-time formula, completed at 90%). On the first event of a session, link it: join the newest row for `(account, scene)` with `last_activity_at ≥ OccurredAt − 30 min`, else insert a row (id = UUIDv7 or `gen_random_uuid()::text`) copying delivery/IP/UA/device from `bloem_playback_session_context` if present. Every event updates `last_activity_at`, `last_position_ms`, `furthest_position_ms`, `duration_ms`, `completed`, and delivery fields from the session context; `stopped` sets `ended_at`, a later event on the row clears it. All in one transaction per call.

- [ ] **Step 1: Write failing tests** (PostgreSQL lane; DB from `storagetest.DSN` + `schema.Migrate`; `Store.now` stubbed):
  - `TestStartedThenProgressAddsWatchTime`: started@0 (t0), progress@15000 (t0+15s) → one row, `watched_ms` = 15000, `furthest_position_ms` = 15000.
  - `TestSeekForwardAddsNoWatchTime`: progress jumps 600000 ms in 15 s wall → `watched_ms` grows by at most 20000 (15000×1.0 + 5000).
  - `TestReplayedEventDoesNotAddWatchTime`: the same progress event recorded twice (same position, same OccurredAt) → `watched_ms` unchanged by the second.
  - `TestNewSessionWithin30MinutesJoinsViewing`: session A events, then session B (same account+scene) started 10 min after A's last event → still one row; `watched_ms` = A + B; `bloem_play_log_sessions` has 2 links.
  - `TestSessionAfter30MinutesStartsNewViewing`: B started 31 min after → two rows.
  - `TestCompletedAtNinetyPercent`: duration 100000, furthest 90000 → `completed` true; 89999 → false.
  - `TestStoppedSetsEndedAtAndLaterEventClearsIt`.
  - `TestSessionContextCopiedToPlayRow`: `RecordSessionStart` with IP `203.0.113.9`, UA Firefox/Linux, intent `transcode`, executor `qsv` → play row has those and `device_label` `"Firefox on Linux"`.
  - `TestUpsertProfileReplacesFields`.
- [ ] **Step 2: Run** `scripts/test-postgres.sh run go test ./internal/bloem/activity -count=1` → FAIL.
- [ ] **Step 3: Implement** `store_write.go` per the Interfaces and rules.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(bloem): play log from playback sessions and activity`.

### Task 4: Play log queries and retention

**Files:**
- Create: `apps/server/internal/bloem/activity/store_read.go`, `store_read_test.go`

**Interfaces:**
- Consumes: Tasks 1, 3.
- Produces:
  - `type LiveSession struct{ SessionID, AccountDigest, DisplayName, Email, LibraryID, LibraryName, SceneID, SceneTitle, Kind, Intent, Executor, ExecutorDevice, ClientIP, DeviceLabel string; PositionMS, DurationMS int64; Width, Height int; Bitrate int64; StartedAt, LastActivityAt time.Time }`
  - `(*Store).ListLive(ctx) ([]LiveSession, error)` — upstream `playback_sessions` (live rule in Decisions) LEFT JOIN `bloem_playback_session_context`, `bloem_account_profiles` (on `owner_subject_digest`), `scenes` (title), `libraries` (name); order `activity_occurred_at DESC`; max 200.
  - `type HistoryFilter struct{ AccountDigest, LibraryID, SceneID, Query, Intent string; From, To *time.Time; Completed *bool; Cursor string; Limit int }`; `type HistoryEntry struct{ ID, AccountDigest, DisplayName, Email, LibraryID, LibraryName, SceneID, SceneTitle, Intent, Executor, ExecutorDevice, ClientIP, DeviceLabel string; StartedAt, LastActivityAt time.Time; EndedAt *time.Time; WatchedMS, FurthestPositionMS, DurationMS int64; Completed bool; Width, Height int; Bitrate int64; SessionCount int }`; `type HistoryPage struct{ Items []HistoryEntry; NextCursor string }`.
  - `(*Store).ListHistory(ctx, HistoryFilter) (HistoryPage, error)` — keyset on `(last_activity_at DESC, id DESC)`; cursor = base64url of `"<RFC3339Nano>|<id>"`; `Limit` default 50, max 200; `Query` = case-insensitive substring of scene title; invalid cursor → `ErrInvalidCursor`.
  - `type Account struct{ AccountDigest, DisplayName, Email string; LastPlayedAt *time.Time }`; `(*Store).ListAccounts(ctx) ([]Account, error)` — profiles ∪ digests seen in the play log, ordered by display name then email.
  - `(*Store).Purge(ctx, playLogBefore, contextBefore time.Time) (int64, error)`.
  - `func RunRetention(ctx context.Context, store *Store, days int, logger *slog.Logger)` — purges at start and every 24 h until `ctx` ends.

- [ ] **Step 1: Write failing tests:**
  - `TestListLiveShowsOnlyRecentActiveSessions`: insert upstream sessions via storage APIs or SQL fixtures — active (progress 10 s ago), stopped, revoked, stale (progress 5 min ago), expired → only the active one, with profile name, scene title and library name joined.
  - `TestListLiveWithoutContextOrProfile` → row still present, empty IP/device/name.
  - `TestHistoryFiltersAndPaging`: 7 rows across 2 accounts and 2 libraries; filter by account, by library, by `Query` (title substring, case-insensitive), by `Completed=true`, by date range; `Limit 3` pages give 3,3,1 with no duplicates and stable order.
  - `TestHistoryRejectsBadCursor` → `ErrInvalidCursor`.
  - `TestListAccountsIncludesUnprofiledDigests`.
  - `TestPurgeRemovesOldRows`: rows with `last_activity_at` 400 days ago removed, 10 days ago kept; context rows older than 7 days removed.
- [ ] **Step 2: Run** `scripts/test-postgres.sh run go test ./internal/bloem/activity -count=1` → FAIL.
- [ ] **Step 3: Implement** `store_read.go`.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(bloem): now playing, history and retention queries`.

### Task 5: Playback hooks, trusted client headers, wiring

**Files:**
- Create: `apps/server/internal/httpapi/bloem_activity.go`, `bloem_activity_hooks_test.go`
- Modify: `apps/server/internal/httpapi/playback.go` (`resolvePlaybackInput` after a successful `planner.Resolve` ≈`:263`; `recordPlaybackActivity` after a successful non-replay `RecordPlaybackActivity` ≈`:467-484`; `revokePlaybackSession` after success ≈`:772`)
- Modify: `apps/server/internal/application/application.go` (after `httpapi.New(deps)` ≈`:642`)
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Consumes: Task 3 `Store` methods; Task 4 `RunRetention`.
- Produces (in package `httpapi`):
  - `type BloemActivity interface { RecordSessionStart(context.Context, activity.SessionStart) error; RecordActivity(context.Context, activity.ActivityEvent) error; EndSession(context.Context, string) error; UpsertProfile(context.Context, activity.Profile) error; ListLive(context.Context) ([]activity.LiveSession, error); ListHistory(context.Context, activity.HistoryFilter) (activity.HistoryPage, error); ListAccounts(context.Context) ([]activity.Account, error) }`
  - `func SetBloemActivity(a BloemActivity)` (package-level, set once at startup; nil = all hooks no-ops).
  - `func (handler *Handler) bloemSessionStarted(request *http.Request, principal Principal, plan playback.Plan, libraryID, sceneID string)`
  - `func (handler *Handler) bloemActivityRecorded(request *http.Request, session storage.PlaybackSession, activity storage.PlaybackActivity)`
  - `func (handler *Handler) bloemSessionRevoked(request *http.Request, sessionID string)`
  - Header names `BloemClientIPHeader = "Bloem-Client-IP"`, `BloemClientUAHeader = "Bloem-Client-UA"`; read only when `handler.gatewayPeers != nil && handler.gatewayPeers.Contains(request.RemoteAddr)`; IP must parse as an IP or IP prefix, UA capped at 512 chars.
- Wiring in `application.go`: `store := activity.NewStore(database.BloemSQL()); httpapi.SetBloemActivity(store); go activity.RunRetention(ctx, store, days, logger)` where `days` = `VELVET_BLOEM_PLAY_LOG_RETENTION_DAYS` (default 365; invalid/≤0 → 365).
- Each hook: skip when `plan.SessionID == ""` / replay (`activity.EventID != input.EventID` as upstream's `started` branch checks); use a 2 s timeout context; on error `slog` warn with session id only (no IP/name); never alter the response.

- [ ] **Step 1: Write failing tests** (httpapi test patterns already used for playback; a fake `BloemActivity` recording calls):
  - `TestPlaybackPlanRecordsSessionStartWithGatewayHeaders`: request from a gateway peer address with `Bloem-Client-IP: 203.0.113.9` and `Bloem-Client-UA: <Firefox/Linux UA>` → fake got `SessionStart{ClientIP:"203.0.113.9", UserAgent:…, SessionID:<plan id>, AccountDigest: PrincipalIdentityDigest(principal)}`.
  - `TestClientHeadersIgnoredFromNonGatewayPeer`: same headers from a non-peer address → `ClientIP == ""`, `UserAgent == ""`.
  - `TestActivityHookSkipsReplays`: posting the same event twice → fake received one `RecordActivity`.
  - `TestPlaybackSucceedsWhenBloemStoreFails`: fake returns errors → playback-plan and activity responses are byte-identical in status and body to a run with no `BloemActivity` set.
  - `TestRevokeEndsPlayLogSession`.
- [ ] **Step 2: Run** `scripts/test-postgres.sh run go test ./internal/httpapi -run Bloem -count=1` → FAIL.
- [ ] **Step 3: Implement** `bloem_activity.go` and the three one-line seams in `playback.go` plus the wiring in `application.go`.
- [ ] **Step 4: Run** the Step 2 command, then `scripts/test-postgres.sh run go test ./internal/httpapi ./internal/application -count=1` → PASS (pre-existing host-FFmpeg/GPU failures in `generatedassets`/`playback` packages are known and unrelated).
- [ ] **Step 5: Commit** `feat(bloem): playback hooks feed the play log`; seam rows for `playback.go`, `application.go`, `bloem_activity.go`.

### Task 6: Admin API endpoints and contract

**Files:**
- Create: `apps/server/internal/httpapi/bloem_activity_routes.go`, `bloem_activity_routes_test.go`
- Modify: `apps/server/internal/httpapi/routes.go` (one seam: append `handler.bloemRoutes()...` to the table `routeTable()` returns)
- Modify: `apps/server/api/openapi.yaml`; regenerate SDKs (`make sdk-sync` at repo root) and commit generated files
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Consumes: Task 5 `BloemActivity`, Task 4 types.
- Produces (routes; JSON camelCase of the Task 4 struct fields; times RFC 3339; `versioned`):
  - `GET /api/v1/bloem/admin/activity/live` → `{ "items": [LiveSession…] }` — access `readCatalog` + `requireBloemAdmin` (uses `isAdministrativePrincipal`; 403 `forbidden` otherwise); `Cache-Control: no-store`.
  - `DELETE /api/v1/bloem/admin/activity/live/{sessionId}` → 204; 404 `playback_not_found` when upstream revoke finds no session — access `administer`; calls `RevokePlaybackSession(ctx, id, "", true)`, `playbackCancellation.Cancel(id)`, `EndSession`.
  - `GET /api/v1/bloem/admin/activity/history?accountDigest&libraryId&sceneId&q&intent&from&to&completed&cursor&limit` → `{ "items": [HistoryEntry…], "nextCursor": string|null }` — `readCatalog` + admin check; 400 `invalid_request` for bad cursor/limit/date.
  - `GET /api/v1/bloem/admin/activity/accounts` → `{ "items": [Account…] }` — `readCatalog` + admin check.
  - `PUT /api/v1/bloem/account-profile` body `{ displayName, email, preferredUsername }` → 204 — `readCatalog`; only `PrincipalOIDCUser` (403 for device tokens/others); digest from `PrincipalIdentityDigest(principal)`.
  - When no `BloemActivity` is set: 503 `service_unavailable`.

- [ ] **Step 1: Write failing tests:**
  - `TestAdminActivityEndpointsRefuseViewers`: viewer principal → 403 on live, history, accounts; DELETE → 403.
  - `TestAdminLiveReturnsItems`, `TestAdminHistoryPassesFilters` (fake asserts the parsed `HistoryFilter`, incl. `completed=false` and `limit=500` → 400), `TestAdminStopRevokesAndEnds`.
  - `TestAccountProfileRequiresOIDCUser`: device-token principal → 403; OIDC user → 204 and fake got the digest of that principal.
  - `TestRouteTableMatchesThePublishedContract` (upstream) passes with the new routes.
- [ ] **Step 2: Run** `scripts/test-postgres.sh run go test ./internal/httpapi -run 'Bloem|RouteTable|RouteVersion|RouteAuthorization' -count=1` → FAIL.
- [ ] **Step 3: Implement** routes and handlers; add the 5 operations (tag `Bloem`) and schemas to `openapi.yaml`; `make sdk-sync`.
- [ ] **Step 4: Run** Step 2 command → PASS; `make -C apps/server api-compatibility` → PASS (new paths only); `git diff --exit-code` clean after a second `make sdk-sync`.
- [ ] **Step 5: Commit** `feat(bloem): admin activity API`; seam rows for `routes.go`, `openapi.yaml`, generated SDK paths.

### Task 7: Gateway — client headers, admin routes, profile push

**Files:**
- Create: `apps/web/src/server/bloem/accountProfile.js`, `apps/web/src/server/bloem/__tests__/accountProfile.test.js`, `apps/web/src/server/bloem/__tests__/clientHeaders.test.js`
- Modify: `apps/web/src/server/velvet-gateway-routes.js` (flag `bloemClient` on `POST /api/v1/scenes/{sceneId}/playback-plans`; normalize it in `normalizeRoute`; 4 admin entries: live GET `{ tier: 'admin', noStore: true }`, live DELETE `{ tier: 'admin', invalidates: false }`, history GET and accounts GET `{ tier: 'admin', noStore: true }`; no browser entry for `account-profile`)
- Modify: `apps/web/src/server/velvet-server-gateway.js` (`createVelvetServerGatewayRequest`: when `route.bloemClient`, set `Bloem-Client-IP` = `request.ip` and `Bloem-Client-UA` = the browser's `user-agent` truncated to 512)
- Modify: `apps/web/src/server/server.js` (after `req.session.user = {…}` at sign-in ≈`:687-695`) and `apps/web/src/server/oidc-session-refresh.js` (after a successful `refreshProfile` ≈`:119-135`): one call each to `pushAccountProfile(...)`
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Produces: `pushAccountProfile({ baseUrl, accessToken, user, fetchImpl = fetch, logger })` → `Promise<void>`, never rejects; `PUT ${baseUrl}/api/v1/bloem/account-profile` with `Authorization: Bearer <accessToken>`, `Velvet-API-Version: v1`, JSON `{ displayName: user.name ?? '', email: user.email ?? '', preferredUsername: user.profile?.preferred_username ?? '' }`, 5 s timeout; failures logged without the name/email.
- Callers pass `VELVET_SERVER_URL` and the session's access token; they do not await it (`void pushAccountProfile(...)`).

- [ ] **Step 1: Write failing tests:**
  - `accountProfile.test.js`: sends the PUT with the exact headers/body; resolves (does not throw) on network error and on 500; logs nothing containing the email.
  - `clientHeaders.test.js`: a playback-plan request through `createVelvetServerGatewayRequest` carries `Bloem-Client-IP` = `req.ip` and a truncated UA; a non-flagged route (e.g. `GET /api/v1/libraries`) carries neither; a client-sent `Bloem-Client-IP` header is never forwarded on any route.
  - The existing `velvet-gateway-routes.test.js` passes (each entry is a published operation; Task 6 adds them).
- [ ] **Step 2: Run** `cd apps/web && npx vitest run src/server` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `npx vitest run src/server` → PASS; `npx tsc -b` and eslint on touched files clean.
- [ ] **Step 5: Commit** `feat(bloem): gateway forwards client details and pushes account names`; seam rows.

### Task 8: Admin pages — Now Playing and Play History

**Files:**
- Create: `apps/web/src/bloem/admin/activityApi.ts`, `NowPlayingAdmin.tsx`, `PlayHistoryAdmin.tsx`, `__tests__/NowPlayingAdmin.test.tsx`, `__tests__/PlayHistoryAdmin.test.tsx`
- Modify: `apps/web/src/app/pages/Admin.tsx` (two entries in `administrationSections`: `{ id: 'now-playing', label: () => t\`Now Playing\`, icon: PlayCircleIcon }`, `{ id: 'play-history', label: () => t\`Play History\`, icon: ClockIcon }`; two lazy renders like `ProblemReportsAdmin` ≈`:401-405`)
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Consumes: generated SDK functions from Task 6 (via `callVelvetSdk`, as `platform/admin/jobsApi.ts:40-60` does).
- Produces: `liveActivityQueryOptions()` (key `['bloem','activity','live']`, `refetchInterval: 5000`, `refetchIntervalInBackground: false`), `historyInfiniteQueryOptions(filter)` (key `['bloem','activity','history', filter]`, `getNextPageParam: p => p.nextCursor ?? undefined`), `accountsQueryOptions()`, `stopSession(id)`.
- **Now Playing** cards (one per live session): person (display name → email → `Unknown` + first 8 chars of digest), title (link `/scene/<id>`) with library name, progress bar + `formatRuntime` from `bloem/movies/formatRuntime.ts` (`position / duration`), delivery badge `Direct` / `Remux` / `Transcode` (+ executor device, e.g. `Transcode · QSV`), resolution (`1080p` from height) and bitrate (Mbps, 1 decimal), IP, device label, "started 12 min ago"; **Stop** button → confirm dialog "Stop this stream? The viewer can restart it." → `stopSession` → refetch. Empty state: "Nobody is watching right now."
- **Play History** table: When (last activity, local time), Person, Library, Title, Watched (`formatRuntime(watchedMs)`), Progress (`furthest/duration` %), Completed/Partial, Delivery, Device, IP; filters: person (select from accounts), library (select), title search (debounced 300 ms), date from/to, completed (all/completed/partial), delivery (all/direct/remux/transcode); "Load more" for paging; row click expands a detail row (session count, started/ended, resolution, bitrate, UA-derived device, full IP).
- Mobile: both pages usable at 360 px width (cards stack; history table becomes a list).

- [ ] **Step 1: Write failing tests** (vitest, mocked fetch, real components):
  - `test_now_playing_lists_live_sessions_with_name_title_progress_delivery_ip_device`.
  - `test_now_playing_polls_every_5_seconds` (fake timers: second fetch after 5000 ms).
  - `test_stop_asks_then_calls_delete_and_refetches`.
  - `test_now_playing_empty_state`.
  - `test_unknown_person_shows_digest_prefix`.
  - `test_history_filters_reach_request` (person, library, q, completed, intent, from/to → query string).
  - `test_history_load_more_uses_cursor`.
  - `test_admin_sections_include_now_playing_and_play_history` (Admin page renders both nav links for an admin).
- [ ] **Step 2: Run** `npx vitest run src/bloem/admin` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the new tests, full `npm test` (known load-flaky files: Collections.navigation, CanonicalScenes.workflow, RestrictedNavigation, appRouterPreload, appRouterMiniPlayer — re-run alone if they fail), `npx tsc -b`, eslint → PASS.
- [ ] **Step 5: Commit** `feat(bloem): Now Playing and Play History admin pages`; seam rows.

### Task 9: Build, deploy, live check, record

- [ ] **Step 1: Land** on `bloem` (fast-forward, push). On develop: `bloem/scripts/build-images.sh --save /tmp/bloem-velvet`, `bloem/scripts/smoke.sh <server> <web>` → success line.
- [ ] **Step 2: Deploy**: `infrastructure/velvet/deploy-images.sh --dry-run <tar>`, then real → all post-checks OK. Confirm `bloem_schema_migrations` has version 1 and the four tables exist (psql on CT192). The scan queue (`/opt/velvet/velvet-scan-queue.sh`) resumes the Scenes scan the restart ends; run it once by hand.
- [ ] **Step 3: Live check** with a temporary Authentik test account (`infrastructure/velvet/test_user.py`, then `test_user_remove.py`): sign in as the test user, play a movie ~1 minute; as Jim's admin (API with the gateway token, or browser): Now Playing shows the test user's name, the title, progress, delivery, IP and device within ~5 s; Stop ends it (viewer sees an error; Retry works); Play History shows one row with watch time ≈ the time played (±15 s); the test user's own account gets 403 from `/api/v1/bloem/admin/activity/live`. Remove the test user.
- [ ] **Step 4: Record**: infrastructure `velvet/README.md` (Phase 3, tables, retention setting, that `bloem_` tables are in `pg_dump` but not in Velvet's in-app backup, how to read the play log with psql) and `OPERATIONS.md`; fork `docs/bloem/README.md` (fork migration track: how to add a step, never touch upstream's registry); push both repos.
