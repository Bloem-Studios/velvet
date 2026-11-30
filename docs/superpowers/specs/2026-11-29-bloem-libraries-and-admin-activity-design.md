# Bloem Velvet: separate libraries and admin activity — design

Status: draft for Jim's review, 2026-11-29 (builder check done; Jim answered its two open questions; Phase 0 done). Fork: github.com/Bloem-Studios/velvet (`origin`), upstream
github.com/Velvet-Project/velvet (`upstream`, push disabled). Deployment: ns18 CT192, https://adult.wave-ninja.eu
(runbook: infrastructure repo `velvet/README.md`).

## Intent

Jim runs Velvet for his own video library and wants it to behave like Bloem (the Silo-based server) on two fronts:

1. **Movies, Scenes and VR as separate libraries** he can switch between. He expected to define a Movies library
   and a Scenes library; today all three folders sit in one library and the app shows every file as a "scene",
   with no Movies section.
2. **An admin view of who is watching what**: live streams, viewing history, and later Bloem-style insights
   (top titles, plays over time, per-person pages). Velvet has none of this; its admins cannot see other
   accounts at all.

Jim chose to change Velvet itself in the Bloem fork (option A), rather than a separate admin app, so that the
library switcher and the admin pages live in Velvet's own UI with its own sign-in.

## Goals

- Three libraries — **Scenes**, **Movies**, **VR** — each with its own sources and metadata providers, and a
  visible switcher in the app so browsing, home, search and favorites follow the chosen library.
- **Admin → Activity**: live sessions (who, what, progress, direct/transcode, GPU, resolution, bitrate, client IP
  and device) refreshing every few seconds, with **Stop** for a session.
- **Admin → History**: every play across all accounts, filterable by person, library, title and date, with watch
  time and completed/partial.
- **Names**: show people by their Authentik name/email instead of anonymous hashes.
- Later phase: **Insights** (plays per day, peak concurrent streams, top titles/people, direct-play rate) and a
  **person page** (watching now, recent history, devices, IPs).
- Our own Velvet images, built from the fork, replacing the published images on CT192.

## Non-goals

- No geolocation of IPs, no bandwidth/egress accounting, no multi-node routing (Velvet has one server).
- No "send message to viewer" (Velvet has no channel to the player), no pause/resume of someone else's stream.
- **Browser only in version 1** (Jim, 2026-11-29: "Browser only for now"). Activity and History cover Velvet's
  web player (desktop, phone, headset browser). Native apps (Quest, Apple TV, Android TV, Vision Pro, which sign
  in with device credentials) and the Jellyfin/Emby and DeoVR adapters (off on CT192) are left for later.
- No changes offered upstream for now: Velvet does not accept pull requests until its CLA exists
  (`CONTRIBUTING.md`). We keep the work mergeable in case that changes.
- No editing of other people's history, favorites or resume points.

## Anti-goals (failure even if it "works")

- **A fork that cannot take upstream releases.** Velvet is an early beta that changes fast. If an upstream merge
  becomes a multi-day rewrite, or our database changes stop Velvet starting after a merge, this failed.
- **Leaking viewing data.** Activity, history and names are admin-only, never exposed to viewers or to other
  sites, and never written to logs in plain text beyond what Velvet already logs.
- **Breaking playback or scans** for the sake of the dashboard (heavy queries on the hot path, extra work per
  segment request).

## Constraints (found in the code, with references)

- **Minimal seams** (Jim's standing rule for the Bloem fork of Silo, applied here): upstream stays the base. Bloem
  code goes in Bloem-owned files/packages (`bloem` in the name), with the smallest possible hooks in upstream
  files, so upstream merges stay small. Keep a seam ledger (`docs/bloem/seams.md`) listing every upstream file we
  touch and why.
- **Migrations are a hard trap.** Velvet's runner applies only versions above `MAX(version)` and refuses to start
  if a registry version at or below the max is missing (`apps/server/internal/storage/migrations.go:66-79`,
  `:245-277`). A fork migration dated later than a future upstream migration would stop Velvet starting after
  that merge. **Fork tables must not go in upstream's migration registry.** They get their own ordered list and
  their own version table (e.g. `bloem_schema_migrations`), applied after upstream's, using only `bloem_`-prefixed
  tables and `IF NOT EXISTS`/additive SQL. Upstream tables are never altered by the fork; extra per-session data
  goes in our own tables keyed by upstream IDs.
- **Libraries.** A source path is unique across all libraries (`library_sources UNIQUE(kind, locator_hash)`,
  `migrations_registry.go:244`) and belongs to one library; a source cannot be moved to another library through
  the API (`apps/server/internal/httpapi/library_sources.go:40-47`). Recreating a source in another library
  re-hashes every file (the skip-hash check needs the old location row, `scanner/service.go:1300-1303`); blobs,
  inspections and pHash fingerprints are global and reused, generated assets are per library and regenerated.
  Performers, studios, tags, groups and metadata providers are per library. Main Library has the fixed ID
  `00000000-0000-4000-8000-000000000001`, sorts first, and is the web app's default everywhere a library is not
  chosen. Libraries can be renamed (`PATCH /api/v1/libraries/{libraryId}`).
- **Web library selection** is centralised in `apps/web/src/platform/velvet/librarySelection.ts`
  (`resolveLibraryId`, `useLibrarySelection`, `getDefaultLibraryId`), but several views always use the first
  library: homepage feed (`modules/homepage/hooks/useHomepageFeed.ts:200`), search client, `ClientPolicyProvider`,
  blocked content. Scenes/entity pages honour `?library=`. There is no shared picker.
- **No realtime channel** exists in server or web; the UI polls (`refetchInterval`). Polling is the expected
  pattern.
- **API contract.** `apps/server/api/openapi.yaml` is hand-maintained; tests check `routes.go` against it
  (`route_contract_test.go`), oasdiff checks compatibility, `make sdk-sync` regenerates the TypeScript SDK, and
  every browser-reachable endpoint must be listed in `apps/web/src/server/velvet-gateway-routes.js`.
- **Image build.** `apps/server/Dockerfile` needs the private `Velvet-Project/velvet-plugins` checkout unless
  built with `BUNDLED_PLUGINS=optional`, and its runtime base `ghcr.io/velvet-project/velvet-base` is a placeholder
  digest (override with `VELVET_BASE_CONTEXT`). Already-installed plugins keep working from the extension dir
  without a bundle; more can be installed from the official plugin source
  (`velvet-plugin-releases`, `pluginsources/sources.go:9`). Go 1.27.3, Node 26.13 (develop has Go 1.27.3 in
  `~/projects/toolchains`; Node 26 must be added).
- **Admin UI** sections are an array in `apps/web/src/app/pages/Admin.tsx:53-78` (hash-selected); routes in
  `platform/router/appRouter.tsx`.

## Data sources (what exists today)

- **Live sessions:** `playback_sessions` (`migrations_registry.go:1151` + later columns; `storage/playback.go:35-56`)
  holds library/scene/rendition, `intent` (direct/remux/transcode), `executor`/`executor_device` (GPU), bitrate,
  resolution, VR fields, `owner_subject_digest` (SHA-256 of `"oidc_user\0" + issuer + "\0" + subject`,
  `httpapi/authorization.go:77-95`), created/expires, and the last reported activity (`activity_kind`,
  position, duration, rate, `activity_occurred_at`). Expired rows are deleted, so it is not a history. Admins
  can already read any single session (owner check skipped for admins, `httpapi/playback.go:776-787`), but no
  list query exists. Not stored: client IP, user agent, device.
- **Activity reports:** the browser player posts started/progress/stopped to
  `POST /api/v1/playback-sessions/{id}/activity` at most every 15 s
  (`apps/web/src/modules/playback/playbackLifecycle.ts:126-182`, `playbackProgressReporting.ts`), handled by
  `RecordPlaybackActivity` on the server.
- **History today** lives only in the `app.velvet.user-data` plugin, keyed by an HMAC with a secret
  `.identity-key` (`extensions/registry.go:214-236`); Core cannot read it for another account, and its key does
  not match `owner_subject_digest`. We will not read it; the fork keeps its own play log.
- **Identity:** Core parses only `sub`, scopes and roles from the access token (`httpapi/oidc.go:61-96`); no name.
  The Web gateway has `name`/`preferred_username`/`email` from UserInfo at sign-in and on every 30-minute
  re-check (`apps/web/src/server/server.js:686-693`, `oidc-session-refresh.js:119-120`).
- **Client IP/UA:** the gateway forwards neither to Core on API calls (`velvet-server-gateway.js:87-110`); Core
  sees only the gateway's address. The gateway already knows the trusted client address (edges are its trusted
  proxies on CT192).

## Approaches considered

| | What | Trade-off | Verdict |
|---|---|---|---|
| **A. Change Velvet in the Bloem fork** | Server endpoints + fork tables + admin pages and a library switcher in Velvet's own web app; our own images | Own builds; merge each upstream release; minimal-seams discipline needed | **Chosen by Jim** |
| B. Separate admin app | Small service reading Velvet's database read-only, its own pages and sign-in; tiny server additions | Cannot add the library switcher or Movies/VR tabs; second app and address; breaks on upstream schema changes | Rejected: misses half the goal |
| C. Wait for upstream | Open issues, use stock Velvet | Upstream takes no PRs; nothing to wait for | Rejected |

Library structure, also discussed: one library plus a Movies tab (shared catalog) vs. separate libraries plus a
switcher. Separate libraries chosen: it is the model Jim expected, and each library gets the right providers.

## Who does what on production

Jim, 2026-11-29: "Phase 0 now, deploys at checkpoints". Phase 0 (the library split) was done on CT192 right away (see below).
For every later phase the builder builds and tests, reports, and deploys to CT192 only when Jim says go. Each
deploy starts with a database dump and has a written rollback.

## Design

### Phase 0 — split the libraries on CT192 (done 2026-11-29, 21:54–22:10 UTC)

What was done, and what it taught us:

- **First attempt (rolled back):** Main Library was renamed "Scenes" and its Movies/VR sources deleted. Velvet
  has no way to delete scenes, and deleting a source only removes its file locations, so the 422 scenes already
  made from Movies stayed in "Scenes" with nothing to play. Restored the 21:54 dump (database recreated, 143 table
  data entries) with Jim's OK.
- **Second attempt (current):** Main Library (fixed ID `…0001`) renamed **Movies**, keeping its source and all
  scanned files; the unscanned Scenes and VR sources removed from it; new libraries **Scenes**
  (`4ab51249-efff-4f2a-90c3-ae00de92a852`, source `xxx/scenes`) and **VR** (`765a6454-3917-4c43-801b-74efc24720ee`,
  source `xxx/vr`, `vrLibrary`). The Movies scan resumed with 1014 files counted unchanged (nothing re-read).
  Movies is now the first library, so it is the default until the Phase 2 switcher exists.
- **Metadata providers are connections shared by every library** (a new library gets StashDB, ThePornDB and TMDB
  with the same keys); only the on/off policy is per library. Now: Movies — StashDB, ThePornDB, TMDB on (StashDB
  matched scenes in that folder); Scenes and VR — StashDB and ThePornDB on, TMDB off.
- Backup gap fixed: the nightly backup now also archives `/srv/velvet/data/extensions` (plugins and
  `.identity-key`) to the rootfs, which PBS covers.
- Until Phase 2 ships, Scenes and VR are reachable with `?library=<id>`.
- **Lesson for later phases:** moving content between libraries orphans scenes; a fork-side "remove scenes with
  no files" cleanup would be needed before any future re-organisation.

### Phase 1 — our own images

- Fork branch model (**my call**, after the builder check): the fork's integration branch follows **upstream
  release tags, not upstream `main`**. It starts at `v0.1.0-beta.1` (what CT192 runs) plus the sign-out fix
  (`16ad761`, cherry-picked onto bloem as `ea7a737`), and takes each new upstream release by merging the tag (no rebase/force-push).
  Reason: upstream `main` is already 23 commits past the release, with two migrations and a move of the server
  Dockerfile onto the placeholder `velvet-base`. Once a newer schema has run, the stock image refuses to start
  ("database schema version … is newer than server version"), so tracking `main` would also make "go back to the
  stock image" impossible without a database restore. Following tags keeps the stock image of the same release
  as a real rollback until our own Bloem tables exist, and avoids the base-image change for now. Every Bloem
  change keeps to minimal seams and is listed in `docs/bloem/seams.md`.
- Rollback: before each deploy, take Velvet's database dump (`/opt/velvet/backup.sh`); rolling back = previous
  image names in CT192's `.env`, and a `pg_restore` only if a schema change is involved.
- Build `velvet-server` and `velvet-web` from the fork on develop, tagged with the fork commit, pushed to
  `ghcr.io/bloem-studios/velvet-{server,web}` (private or public: builder's call, private by default).
- Server image: `BUNDLED_PLUGINS=optional` (we have no velvet-plugins checkout; installed plugins keep working).
  Runtime base: build Velvet's base from its own definition if possible, otherwise use the published image's
  runtime layer (e.g. `FROM ghcr.io/velvet-project/velvet-server:<release>` with our binary) — the builder decides
  after trying, and records it.
- CT192 compose: `VELVET_SERVER_IMAGE`/`VELVET_WEB_IMAGE` point at our images (set in CT192's `.env`; CT192 has
  no `release.env`); the mounted sign-out patch is removed because the fork contains the fix (`16ad761`,
  cherry-picked onto bloem as `ea7a737`).
- Done when: our images run on CT192 with the same health, GPU probes, sign-in and playback as today, and an
  upstream-merge-then-build drill has been done once.

### Phase 2 — library switcher and Movies view

- One "current library" store in the web app (module-level, persisted per browser in localStorage, readable
  outside React because `getDefaultLibraryId` is). `resolveLibraryId`/`getDefaultLibraryId` fall back to it before
  "first library". `?library=` in a URL sets it.
- A switcher in the top navigation: **Scenes | Movies | VR** (the library names), shown only when there are
  two or more libraries.
- Every view follows it: home feed and rails, scenes, performers/studios/tags, search, favorites/collection,
  continue watching, recommendations, client policy. Query keys include the library ID so switching refetches.
- **Movies view** (Jim, 2026-11-30: "They aren't scenes..these are movies", "it shouldn't be storing movies as
  scenes"; he chose this option — "Movies as their own kind of item in the app" — over using Velvet's groups or a
  new Movie data type). In a library marked as a movie library, items are presented and named as movies;
  Velvet's scene record stays underneath, so scanning, playback and matching are unchanged and no schema changes:
  - Browse: a 2:3 poster grid with title, year and runtime; sort by title, year, date added. The heading and
    every label say "Movies"/"movie", never "scene".
  - Movie page instead of the scene page: backdrop (fanart) behind title, year, runtime and rating; plot,
    director and cast; Play; file details (quality, size).
  - Artwork and text: TMDB first (exact-ID matching by the folders' Radarr `{tmdb-<id>}` tags is already live,
    `infrastructure/velvet/match-tmdb-ids.sh`); the folder's `poster.jpg`/`fanart.jpg` and Kodi `.nfo` fill gaps.
  - Which libraries are movie libraries is configuration, not schema (e.g. a list of library IDs the web app
    reads at startup), so Phase 2 adds no database migration.
  - Later, if wanted: Velvet groups (a film holding its individual scenes) can be added on top; nothing here
    blocks it.
- Done when: each library's content appears only under its switcher entry, switching changes every view, and
  the Movies library shows posters, movie pages and movie wording throughout.

### Phase 3 — admin Activity and History

**Server (Bloem package, e.g. `apps/server/internal/bloem/activity`):**

- Fork tables (own migration track, see Constraints):
  - `bloem_account_profiles(account_digest PK, display_name, email, preferred_username, updated_at)`.
  - `bloem_playback_session_context(session_id PK, client_ip, user_agent, device_label, created_at)`.
  - `bloem_play_log(id, library_id, scene_id, account_digest, session_id, started_at, last_activity_at,
    ended_at, watched_ms, last_position_ms, duration_ms, completed, intent, executor, executor_device,
    width, height, bitrate, client_ip, user_agent)` — **one row per viewing, not per playback session**
    (**my call**, after the builder check). The web player opens a new session on a seek outside a transcode,
    Retry, or a direct-play fallback (`useCanonicalPlaybackSource.ts`), and reuses a session for up to 5 minutes
    (`MAX_REUSE_AGE_MS`). So a new session for the same account and scene joins the open viewing row when it
    starts within 30 minutes of that row's last activity; watched time adds up across its sessions, and a link
    table (`bloem_play_log_sessions`) maps sessions to the viewing. "Completed" = furthest position reached 90%
    of the duration (builder may tune).
- Hooks in upstream code (the only seams): when a session is created, record its context; when
  `RecordPlaybackActivity` runs, upsert the play-log row. Both are single calls into the Bloem package.
- Account names: a gateway-called endpoint `PUT /api/v1/bloem/account-profile` (caller's own account only) that
  the Web gateway calls after sign-in and after each successful UserInfo re-check, storing the name/email against
  the same digest as `owner_subject_digest`.
- Client IP and user agent: the gateway adds its trusted client address and the browser's user agent as headers
  on playback-plan requests (a Bloem header name, only from the gateway; Core ignores it from anyone else, using
  the gateway-peer check Core already has).
- Admin endpoints (administrator only, in `openapi.yaml`, gateway route table, contract tests):
  - `GET /api/v1/bloem/admin/activity/live` — sessions with recent activity and not stopped/expired, joined to
    scene title/library, profile name, context.
  - `DELETE /api/v1/bloem/admin/activity/live/{sessionId}` — stop: revoke the session using Velvet's existing
    revocation path. This is a **soft stop** (**my call**): the player shows an error and the viewer can press
    Retry, which opens a new session. A "block this person for N minutes" check is a possible later addition
    (it would need one more hook, in playback-plan resolution).
  - `GET /api/v1/bloem/admin/activity/history` — cursor-paged play log with filters (account, library, scene,
    date range, completed, intent).
- Retention: keep play log 365 days by default (setting), purge daily.

**Web (Bloem files under `apps/web/src/app/pages/admin/bloem/`):**

- Admin sections **Activity** (live: cards/table of streams with person, title + artwork, progress bar,
  direct/remux/transcode with GPU, resolution/bitrate, IP, device, started; Stop button with confirm; polls every
  5 s while visible) and **History** (table: when, person, library, title, watch time, completed/partial,
  delivery, device; filters as above; row detail).

**Done when:** a second test account's playback shows up live with name, IP and device within ~5 s, can be
stopped, and lands in History with correct watch time; viewers get 403 on every endpoint.

### Phase 4 — insights, person pages, movie wording, VR library, alerts, scan progress (confirmed 2026-11-30)

Jim, 2026-11-30: "all of them" (insights, movie wording everywhere, VR library setting, alerts + scan progress page),
then "yes" to the insights scope below and to Pushover alerts.

- **Insights** (Admin → Insights), from the play log, for a date range (presets 7/30/90 days, custom) and optional
  library: KPIs (plays, watch time, completion rate, peak concurrent streams, distinct viewers), plays and watch time
  per day, plays per hour of day (viewer's time zone), top titles, top people, direct/remux/transcode split, GPU vs
  software share of transcodes, per-library split. Charts are plain HTML/SVG bars (no new dependency). Range is capped
  by play-log retention (365 days).
- **Person page**: a panel opened by clicking a person in Now Playing, Play History or Insights: profile, totals
  (plays, watch time, completion rate, last played), watching now, recent history, devices and IPs with first/last
  seen and counts. Admin only.
- **Movie wording everywhere** in a movie library: performer/studio pages (tab, counts, headings), search page and
  header dropdown (tabs, section header, performer counts, placeholder, empty state), related rail, entity sort label,
  Home empty state, favorites/saved-search labels: "Movie(s)" instead of "Scene(s)" when the resolved library is a
  movie library; upstream wording elsewhere. One Bloem noun hook, one-line seams.
- **VR library setting**: `BLOEM_VR_LIBRARY_IDS` (gateway env, like `BLOEM_MOVIE_LIBRARY_IDS`); in a VR library the
  nav tab uses a VR icon, the page heading reads the library name, and each card shows a format chip (180°/360°/
  fisheye and SBS/TB) from the list item's presentation fields, with format filter chips (All/180°/360°/Fisheye).
- **Scan progress** (Admin → Scan Progress): every library's latest scan with phase, files, TB read, live read rate
  (from successive polls), elapsed, and an ETA once a scan is verifying (Velvet knows no total while discovering).
- **Alerts**: a watchdog on develop (where Jim's Pushover helper lives; the keys stay on `jim`) checks CT192/ns18
  every 10 minutes and sends grouped Pushover messages only for real problems: a scan failed (not a restart
  cancel) or made no progress for 60 minutes; CT192 data disk or rootfs or ns18's nvme-thin pool above 85 %; the
  movie sidecar import failing repeatedly; ns18 IO pressure above 60 % for 30 minutes. New problem → one message;
  still failing → a reminder every 6 hours; cleared → one recovery message.

## Testing

- Server: Go tests for the Bloem package and both hooks (PostgreSQL test lane as upstream uses), migration-track
  tests proving upstream migrations can be added before and after ours, contract/oasdiff checks
  (`make server-check`).
- Web: vitest for the library store and switcher, admin pages, gateway header/route additions
  (`make web-check`).
- Live: on CT192 with a temporary Authentik test account (as done for sign-in), then removed.

## Left to the builder

Exact table/column names, paging details, UI layout within the patterns of Velvet's admin pages, the image base
approach (after trying), registry visibility, the "completed" threshold, whether History detail is a drawer or a
page, and how to clean up scenes left by deleting the Movies/VR sources from the renamed library.
