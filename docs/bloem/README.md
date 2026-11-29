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
5. Deploy with the infrastructure repository's Velvet deploy, only after Jim says go; every deploy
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
