# Bloem's Velvet fork

Bloem Studios' fork of [Velvet](https://github.com/Velvet-Project/velvet), run on CT192. The design
and its reasons are in `docs/superpowers/specs/2026-11-29-bloem-libraries-and-admin-activity-design.md`;
this file is how to maintain the fork.

Bloem-only paths, never in upstream: `bloem/` (image build, checks, smoke), `docs/bloem/` (this
file and the seam ledger), `docs/superpowers/` (specs and plans). Every upstream file a Bloem
commit touches is listed in [`seams.md`](seams.md), with the commit and why. Keep those seams as
small as possible: Bloem code goes in Bloem-owned files, with only a hook in the upstream file.

Deployment files (compose override, backup, deploy and rollback scripts) live in the infrastructure
repository (`~/projects/infrastructure/velvet/`), not here. CT192 has no `release.env`: the image
names are `VELVET_SERVER_IMAGE` and `VELVET_WEB_IMAGE` in CT192's `.env`, set by `deploy-images.sh`.

## Branch model

- `bloem` is the integration branch. It follows **upstream release tags, not upstream `main`**:
  it started at `v0.1.0-beta.1` (what CT192 ran) plus the sign-out fix `ea7a737`.
- A new upstream release comes in by merging its tag into `bloem`. Never rebase or force-push.
- Why not `main`: upstream `main` carries migrations that no release has yet. Once a newer schema
  has run, the stock image of the release refuses to start, so "go back to the stock image" would
  need a database restore. Following tags keeps the stock image as a real rollback.

## Taking a new upstream release

1. `git fetch upstream --tags`, then on `bloem`: `git merge <tag>` (for example `v0.1.0-beta.2`).
   Resolve conflicts in the files listed in `seams.md`; nothing else of ours is in upstream paths.
2. Bump `bloem/upstream-release.env`: `UPSTREAM_TAG=<tag>` and both image digests, each the
   index digest that `docker buildx imagetools inspect ghcr.io/velvet-project/velvet-server:<tag>`
   (and `.../velvet-web:<tag>`) prints as `Digest:`. Commit.
3. `bloem/scripts/build-images.sh` (add `--save <dir>` for a tar to copy to the host). It refuses
   on a dirty tree, a stale `upstream-release.env`, changed web dependencies, or a changed schema
   registry; its last line names the two images, `bloem/velvet-{server,web}:<sha12>`.
4. `bloem/scripts/smoke.sh bloem/velvet-server:<sha12> bloem/velvet-web:<sha12>`: upstream's
   disposable fixture smoke against our images. It needs `docker` (with compose), `go` and
   `node` on PATH (on develop: `~/projects/toolchains/go1.27.3/bin`). Exit 0 ends with
   `Fixture automatic artwork, clean-install, scan, media delivery, backup, restart,
   unchanged-rescan deduplication, and read-only persistence smoke passed.`
5. Deploy with the infrastructure repository's Velvet deploy (CT192 is a test server: Jim, 2026-11-30, "deploy as needed
   at will"); every deploy
   starts with `/opt/velvet/backup.sh`. Landing on `bloem` is not a deploy.

## The overlay images

`build-images.sh` does not build Velvet's images from scratch. It compiles our code with
upstream's own build stages (`apps/server` target `build`, `apps/web` target `builder`) and copies
the result onto the **published image of the pinned release** (`bloem/docker/*.Dockerfile`):

- server: only `/velvet-server`, `/velvet-performer-identity` and `/velvet-scene-match-transfer`
  are replaced. FFmpeg, the runtime base and the bundled plugins stay as upstream shipped them
  (we have no `velvet-plugins` checkout).
- web: `/app/dist`, `/app/src`, `package.json` and the two startup scripts are copied over.
  `node_modules`, `/plugins` and the rest stay as upstream shipped them. A Docker `COPY` of a
  directory merges into what is there, it does not replace it: a file deleted upstream or in the
  fork stays in the image's `/app/src` or `/app/dist` (stale, and possibly still served or loaded).

Both images get `VERSION=<tag>+bloem.<sha12>`, `COMMIT=<full commit>` and the labels
`org.opencontainers.image.revision`, `org.opencontainers.image.source` and
`org.bloem-studios.upstream-release`. `bloem/scripts/check-image.sh` checks two of the labels,
`org.opencontainers.image.revision` and `org.bloem-studios.upstream-release` (not `.source`); on
the server image also the version and commit it reports, the bundled plugin index and FFmpeg; on
the web image also the sign-out fix in `cross-site-request-guard.js`, `/app/dist/index.html`, and
that `package.json`'s `dependencies` and `overrides` equal the tag's.

This only works while the published image still matches the code around our binaries. The guards
in `build-images.sh` say when it does not:

- **Stale release** (`upstream-release.env says <tag> but the branch contains <newer>`): you merged
  a tag and did not bump the pins. Bump them (step 2). The guard finds the tag with
  `git describe --tags --abbrev=0 --match 'v*'`, so **the fork must never create `v*` tags of its
  own**: `git describe` would name that tag instead of the upstream one and every build would
  refuse. Name fork tags with another prefix, for example `bloem-*`.
- **Web dependencies changed** since the tag (`apps/web/package.json`, `package-lock.json` or
  `patches/`): the overlay would ship the old `node_modules`. Take a release that has them, or
  build the web image fully (upstream's `apps/web/Dockerfile`, target `production`).
- **Schema changed** (`apps/server/internal/storage/migrations_registry.go` differs from the
  tag's): the branch has upstream migrations that no release has, or someone edited the registry.
  Either breaks the stock-image rollback. Fix the branch (merge a tag, not `main`; move fork
  tables to the Bloem track below); building fully does not make it safe.

No guard catches the last case, deleted web files: when a merge (or a fork commit) deletes or
renames files under `apps/web/src` or changes what lands in `dist`, the overlay keeps the old files
(`COPY` merges, see above). Build the web image fully (upstream's `apps/web/Dockerfile`, target
`production`), or add a cleanup of those paths to `bloem/docker/web.Dockerfile` before the copy.

A full server build is upstream's `apps/server/Dockerfile`, target `production`, with
`BUNDLED_PLUGINS=optional` (upstream's `deploy/rc/build-local-images.sh` shows the arguments). At
`v0.1.0-beta.1` that Dockerfile builds its own runtime; upstream `main` moves the runtime onto a
separate `velvet-base` image (override with `--build-context velvet-base=...`, or
`VELVET_BASE_CONTEXT` in its `build-local-images.sh`). When the overlay stops fitting for good,
switch `build-images.sh` to full builds and drop the guards that only protect the overlay.

## Migration track rule

Velvet applies only migration versions above `MAX(version)` in `schema_migrations`, and refuses to
start when a registry version at or below that maximum is missing
(`apps/server/internal/storage/migrations.go`). A fork migration dated later than a future upstream
one would stop Velvet starting after that merge. So:

- **Fork tables never go in upstream's migration registry.** They get their own ordered list and
  their own version table (for example `bloem_schema_migrations`), applied after upstream's.
- Fork migrations create only `bloem_`-prefixed tables, with `IF NOT EXISTS`/additive SQL.
- Upstream tables are never altered by the fork; extra data goes in our own tables keyed by
  upstream IDs.
- Phase 1 changes no schema at all: `migrations_registry.go` equals the tag's (the schema guard).

Since Phase 3 the fork track exists: `apps/server/internal/bloem/schema/schema.go` (`Migrate`, run by one line in
`storage.Open` right after upstream's `migrate`). To add a fork step: append `{version: <next integer>, name, statements}`
to its list, additive SQL on `bloem_` objects only (`CREATE ... IF NOT EXISTS`, new nullable or defaulted columns), never
edit or reorder an applied step, and add a test next to `schema_test.go`. It runs in one transaction under its own
advisory lock (`0x626c6f656d6d6967`). An image that finds a newer fork version than it knows only logs a warning, which
keeps rollbacks working, so a step must never be needed by older code. Velvet's in-app installation backup exports only
upstream's registered tables; the `bloem_` tables are covered by the host's `pg_dump`.

## What Phase 3 relies on in upstream code (check on every upstream merge)

The admin Now Playing / Play History feature reads and hooks upstream code. After merging a release, check:

- `playback_sessions` columns read by `internal/bloem/activity/store_read.go` (`ListLive`): `id`, `status`,
  `expires_at`, `created_at`, `owner_subject_digest`, `library_id`, `scene_id`, `intent`, `executor`,
  `executor_device`, `rendition_width`, `rendition_height`, `bitrate`, `activity_kind`, `activity_position_ms`,
  `activity_duration_ms`, `activity_occurred_at` (text RFC 3339), plus `scenes.title` and `libraries.name`.
  `store_read_test.go` creates sessions through upstream storage, so a rename fails there first.
- The four hook lines in `internal/httpapi/playback.go` (session start in `resolvePlaybackInput`, activity in
  `recordPlaybackActivity`, owner revoke in `revokePlaybackSession`, policy revoke in `requirePlaybackSessionPolicy`),
  the route append in `routes.go` and the wiring in `internal/application/application.go`.
- Private symbols `internal/httpapi/bloem_activity*.go` use: `handler.devicePairing.gatewayPeers`,
  `isAdministrativePrincipal`, `PrincipalIdentityDigest`, `requireAuthorization`, `writeAuthorizationError`,
  `GetPlaybackSession` / `RevokePlaybackSession` signatures, `playbackCancellation.Cancel`.
- Upstream re-generates `internal/problemreports/api_routes.go`, `api_error_codes.go` and the problem-report schema
  fixtures from the route table and the error codes `httpapi` writes; after a merge run the commands in that test's
  comment so the Bloem routes (and the Bloem error code `person_not_found`) stay listed.
- Web gateway: `createVelvetServerGatewayRequest` (the `bloemClient` branch), `normalizeRoute`, the `onAccountProfile`
  hook in `oidc-session-refresh.js`, and `Admin.tsx`'s section list. `make sdk-sync` after merging `openapi.yaml`.
- Known behaviour to keep in mind: a device token with `server:admin` can read Now Playing, History, Insights and
  the person detail (upstream's admin predicate).
- Insights (`internal/bloem/activity/insights.go`) buckets days and hours with PostgreSQL's `AT TIME ZONE` on the IANA
  name Go's `time.LoadLocation` accepted; both must carry current tz data (the PostgreSQL image and the Go binary).

## What Phase 4 relies on in upstream code (check on every upstream merge)

- **Movie wording** (`apps/web/src/bloem/movieNoun.ts`): noun seams in `CanonicalEntityDetail.tsx`, `Search.tsx`,
  `CanonicalEntities.tsx`, `Favorites.tsx`, `RelatedSceneRecommendations.tsx`, `SceneResultsList.tsx`,
  `PerformerResultsList.tsx`, `SearchEmptyState.tsx` — the largest conflict surface on upstream merges. Each keeps
  upstream's message for non-movie libraries; re-apply by swapping the noun, never by editing upstream's message text.
- **VR library** (`apps/web/src/bloem/vr/`): reads `CanonicalSceneListItem.isVr`, `cardRendition.projection`,
  `projections`, `presentationFormats`; the format chip sits under upstream's VR badge (`end-2 top-2` in
  `CanonicalSceneCard.tsx`); the filter and the heading come through the Bloem contexts read in `CanonicalScenes.tsx`
  (its loaded-scenes memo and the `BrowsePageHeader` title). Without a provider both are inert. `MobileTabBar.tsx` takes
  its icon from `useCurrentLibraryNavTab`.
- **Scan Progress** (`apps/web/src/bloem/admin/ScanProgressAdmin.tsx`): upstream `libraryScansQuery` (its active-scan
  `refetchInterval` decides active vs idle) and the `ScanJob` shape; the scans route is `administer` (two audit rows per
  read), hence 10 s active / 60 s idle polling.
- **Person panel**: upstream `components/ModalDialogShell` (title, onClose, closeOnBackdropClick).
- **Admin sections** added in `Admin.tsx`: `now-playing`, `play-history`, `insights`, `scan-progress`.
- **Insights time zones**: the server checks the tz with PostgreSQL first (a zone it rejects → 400) and buckets with
  `AT TIME ZONE`.

## What the Silo admin façade relies on in upstream code (check on every upstream merge)

The façade (`apps/web/src/server/bloem/silo/`, deployed 2026-11-30 as `8e2498745f4a`) lets the Bloem Admin apps add
Velvet as a server. Upstream surface it depends on:

- **Mount** (`server.js`, seam rows for `ea181e0`, `f159ea5`, `1021d42`): one block right after `apiRateLimiter` is
  created, ahead of the native API proxy, sessions, the cross-site guard, `express.json`, helmet, the request logger and
  the SPA. Keep it there: moved after the session middleware it would mint web sessions for app calls; after the
  logger, the callback query and poster tokens would reach the request log. It passes `store: redisClient` (needs
  `setIfAbsent` and `getStrict`), `oidc`/`oidcClient`, `PUBLIC_URL`, `OIDC_SCOPE`, `sessionCookieName`, and a Core
  client from `VELVET_SERVER_URL` + `VELVET_SERVER_GATEWAY_TOKEN`.
- **Admin check**: `hasVelvetAdministratorClaim` (UserInfo `roles` contains `admin`), the web's own.
- **Gateway trust**: the native start compares `req.protocol`/`req.host` with `PUBLIC_URL`, so it relies on the
  gateway's trust-proxy policy (`VELVET_WEB_TRUSTED_PROXIES`).
- **Core endpoints** (with the gateway token, `server:admin`): the fork's `/api/v1/bloem/admin/activity/{live,history}`
  and `DELETE …/live/{id}`; upstream `/api/v1/libraries/{lib}/artwork/scene/{scene}/cover` → `{url}` and its
  `/api/v1/libraries/{lib}/generated-assets/{id}/content` (poster bytes; the path shape is pinned by a regex in
  `core.js`: an upstream change there makes posters 503, not a leak).
- **Health**: a cookieless request without `Velvet-API-Version`/`Velvet-Device-Class` to `GET /api/v1/health` is the
  façade's; anything else stays upstream's.
- **Contract**: the apps decode Silo's `/api/v2` (bloem-server `contracts/api/v2/openapi.json`); upstream Velvet merges do
  not touch it, Bloem Admin app releases might: re-check the decoders (`PlaybackSession`, `PlaybackHistoryEntry`,
  token response) on their origin/main when the apps change.
- **Env**: `BLOEM_SILO_TOKEN_KEY`, `BLOEM_SILO_POSTER_KEY`, `BLOEM_SILO_SERVER_ID`; any missing → off (`/api/v2/*` 404).

## What the missing-file purge relies on in upstream code (check on every upstream merge)

`POST /api/v1/bloem/admin/libraries/{libraryId}/purge-missing` (`storage/bloem_purge.go`,
`httpapi/bloem_library_routes.go`; used 2026-12-01 for the Softcore/Hardcore split, plan
`docs/superpowers/plans/2026-12-01-bloem-softcore-hardcore-split.md`):

- `storage.RemoveFileCatalogMetadata` stays metadata-only: it excludes the location, deletes the rendition and the
  scene once nothing is left, and never touches bytes.
- A scan marks unseen files `available = false` only after a full walk. The exception is upstream's resume of a scan
  cancelled while verifying (`PrepareCancelledScanResume`), whose ids linger on `scan_inventory_entries` /
  `scan_presence_batches`; the `purge_resumable_scan` guard reads those tables.
- `library_sources.updated_at` moves on every change to a source (re-point, rename); `system_managed` marks the
  sources Velvet writes itself (performer galleries, artwork), which may move at any time (`5924415`).
- `file_locations.path_hash` = `hashLocator(relative path)`, `sourceroot.Resolve` gives a source's root, and the
  scanner's media filter keeps the video extensions (`TestBloemVideoExtensionsAreScannerMedia`).
- A dry run and an apply count with the same SQL; an apply must name the dry run's `scenesToDelete`. Purged rows come
  back only from a `pg_dump` (take `backup.sh` right before applying).

## What the movie combine relies on in upstream code (check on every upstream merge)

`POST /api/v1/bloem/admin/libraries/{libraryId}/combine-scenes` (`storage/bloem_combine.go`): upstream's
`mergeSceneIdentityTx` still moves a scene's whole subtree (editions, renditions, claims, history, aliases) to the
canonical scene and records `scene_identity_merges`; its callers hold `lockLibraryIdentitiesTx` and
`metadataApplyActivity`; catalog lists still leave out merge sources; `attachSceneIdentityWithTimeTx` still refuses a
TMDB alias owned by another scene of the library (the reason the route exists). If upstream starts combining on TMDB
ids itself, the route can go.

## Upstream merges taken

- **`v0.1.0-beta.2`, 2026-11-30** (`c2c6d59`, pins `998be7b`, deployed as `998be7ba04d6`): 42 upstream commits
  (interactive device drivers and timed-action variants, library-change webhook, manifest-driven metadata plugins with
  local-network connections, scene cast and crew, I-frame scrub playlist, US spelling, `deploy/rc` → `deploy/compose`,
  server runtime on `velvet-base`). Upstream migrations up to `20261129220000`; the stock beta.1 image is no longer a
  rollback without the pre-deploy dump (`/opt/velvet/backups/velvet-20261130T233334Z.dump`).
  - Conflicts: `playback.go` (upstream's `timedActionLinks.revokeSession` beside our `bloemSessionRevoked` in the revoke
    handler: both kept, upstream's first), `acknowledged-breaking-changes.txt` (both blocks kept), the two server SDK
    files (regenerated with `npm --prefix apps/server/sdk/typescript run generate`; the web copy synced with
    `apps/web/scripts/sync-velvet-server-sdk.mjs`, no change). Every seam file kept its Bloem lines (counted).
  - The web overlay's stale-file case did not arise: the files upstream deleted (old haptics module) are absent from
    the beta.2 web image the overlay builds on.
  - CT192 still runs the stack from `/opt/velvet/src/deploy/rc` (an upstream checkout at `v0.1.0-beta.1`): beta.2's
    compose change is one optional webhook variable, so it was not moved. Moving to `deploy/compose` (checkout,
    infrastructure scripts and cron paths) is a separate change.

## Merge drill 2026-11

Done 2026-11-29 to check the process before we need it. A throwaway branch `drill/upstream-main`
from `phase1-own-images` (`96b8926`: `v0.1.0-beta.1` + `ea7a737` + this phase's files) merged
`upstream/main` at `e93d2a1`, 22 commits past the tag. Then deleted; never pushed.

- **Conflicts: none.** Upstream changed 1,098 files, none of them a seam or a Bloem path; the
  sign-out fix and `bloem/` came through unchanged. Had `cross-site-request-guard.js` conflicted,
  the resolution would be: take upstream's version, re-apply the `Origin: null` +
  `Sec-Fetch-Site: same-origin` rule and its test, unless upstream fixed sign-out itself (then
  drop the seam from `seams.md`).
- **`build-images.sh` refused on the schema guard**, as expected:
  `schema changed since v0.1.0-beta.1; Phase 1 images must not change the database schema`.
  Upstream `main` adds migrations `20261129210000` (metadata connection settings) and
  `20261129210100` (metadata scene credits). The stale-release guard passed (`main` has no newer
  tag) and the dependency guard passed (no web dependency changes).
- What the next release will bring, seen in `main`:
  - `deploy/rc/` is renamed `deploy/compose/` (and its `.gitignore` entries with it).
    `smoke.sh` already takes whichever exists; the infrastructure deploy and any notes that name
    `deploy/rc` need the same change.
  - `apps/server/Dockerfile` moves its runtime onto a published `velvet-base` image. The `build`
    stage and its `/out/velvet-*` paths are unchanged, so the server overlay still applies.
  - `run-smoke.sh` is unchanged apart from the move, so `smoke.sh`'s docker shim (below) is
    still needed.

## smoke.sh notes

- It creates a throwaway `.env` with `scripts/generate-secrets.sh` only when the stack directory
  has none, and removes it afterwards; an existing `.env` is used unchanged. It writes
  `release.env` naming our images (and the service images `compose.yaml` pins, with their
  digests) and removes it afterwards; an existing `release.env` stops it.
- It runs upstream's `run-smoke.sh` under `apps/server/scripts/test-postgres.sh run`, which gives
  the Go regression tests a throwaway PostgreSQL and removes it afterwards.
- One synthetic video, not two: Velvet's default preview policy (trickle, 6 an hour) starts the
  second video's preview and sprite only 10 minutes later, past `smoke.mjs`'s 3-minute deadline.
  The published upstream images fail the same way with two.
- A docker shim on PATH, scoped to the smoke's temp directory, bridges two gaps in upstream's
  `run-smoke.sh` on a Linux host: it creates the data root that Compose 2.26 will not create for
  a long-syntax bind, and after `compose down` removes the PostgreSQL and Valkey directories the
  containers own, which `run-smoke.sh`'s own cleanup cannot (it would exit 1 after passing).
