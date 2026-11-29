# Bloem Velvet Phase 1 — Own Images Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build `velvet-server` and `velvet-web` images from the Bloem fork's `bloem` branch, prove them with Velvet's fixture smoke test, and replace the published images on CT192 (deploy only on Jim's go).

**Architecture:** Overlay images. Each image starts from the published upstream release image (pinned by digest), which already carries FFmpeg, the Intel media stack and the bundled plugins, and replaces only Velvet's own code: the server's three static Go binaries, the web app's `dist/`, `src/` and start scripts. The compile steps are upstream's own Dockerfile stages (`--target build` / `--target builder`), so our build follows upstream's exactly. Images move to CT192 with `docker save | docker load` (no registry), like Pollen.

**Tech Stack:** Docker (BuildKit, develop: Docker 26.1.5 / buildx 0.13.1), Go 1.27.3 and Node 26 inside upstream's build stages, POSIX sh scripts, Docker Compose v5 on CT192.

**Spec:** `docs/superpowers/specs/2026-11-29-bloem-libraries-and-admin-activity-design.md` (Phase 1).

## Global Constraints

- Branch: all work on `bloem` (= `v0.1.0-beta.1` + `ea7a737` sign-out fix + design docs). Merge upstream only from release tags; no rebase or force-push.
- Minimal seams: Bloem files live under `bloem/` (repo root) and `docs/bloem/`; every upstream file a Bloem commit touches is listed in `docs/bloem/seams.md`.
- Upstream release pinned in `bloem/upstream-release.env`, exactly:
  - `UPSTREAM_TAG=v0.1.0-beta.1`
  - `UPSTREAM_SERVER_IMAGE=ghcr.io/velvet-project/velvet-server@sha256:4ddaf85d6b6b83bff0230896b61b2a246e1fc7ad0dd1e989da6b2686920aefe0`
  - `UPSTREAM_WEB_IMAGE=ghcr.io/velvet-project/velvet-web@sha256:3a812ba02fafb0a18c01efc5097abbcbfe7b69592917ce0f26b972eec2a7c143`
- Image names: `bloem/velvet-server:<sha12>` and `bloem/velvet-web:<sha12>`, both from the same fork commit (`git rev-parse --short=12 HEAD`).
- Server version string: `v0.1.0-beta.1+bloem.<sha12>`; `COMMIT` = full fork commit. Web gets the same `VERSION`/`COMMIT` build args (upstream's release passes only these two to the web build; no `VITE_*` args).
- Labels on both images: `org.opencontainers.image.revision=<full fork commit>`, `org.opencontainers.image.source=https://github.com/Bloem-Studios/velvet`, `org.bloem-studios.upstream-release=v0.1.0-beta.1`.
- Phase 1 changes no database schema: `apps/server/internal/storage/migrations_registry.go` must equal the upstream tag's.
- Secrets never printed or committed. CT192 deploys only after Jim says go; each deploy starts with `/opt/velvet/backup.sh`.
- Deployment files live in the infrastructure repo (`~/projects/infrastructure/velvet/`), not the fork.

## Review Focus

1. **Overlay base older than the fork's code** (after merging a newer upstream tag but forgetting to bump `upstream-release.env`): the build must refuse, naming both tags. Test: Task 3, `test_refuses_stale_upstream_release`.
2. **Web dependencies changed since the tag** (a later phase adds an npm package): the overlay keeps the old `node_modules`, so the build must refuse and say to bump or rebuild fully. Test: Task 3, `test_refuses_changed_web_dependencies`.
3. **Server and web from different commits** deployed together: the deploy must refuse unless both images' revision labels match. Test: Task 5, `--dry-run` with mismatched images.
4. **Deploy stopped half-way** (after `docker load`, before `compose up`): re-running must be safe and the rollback files must exist before the first change. Test: Task 5, dry-run order check plus re-run.
5. **Sign-out patch mount left in place, or removed while the image lacks the fix**: the deploy removes the mount only after `check-image.sh web` confirms the fix, and post-checks the null-Origin case live. Test: Task 2 check plus the Task 6 post-check.

---

### Task 1: Server overlay image

**Files:**
- Create: `bloem/upstream-release.env` (values in Global Constraints)
- Create: `bloem/docker/server.Dockerfile`
- Create: `bloem/scripts/check-image.sh`

**Interfaces:**
- Produces: `bloem/scripts/check-image.sh server|web <image> <full-commit>` → exit 0 when every check passes, else prints the failing check and exits 1.
- Produces: `bloem/docker/server.Dockerfile`, built with build args `BUILD_IMAGE` (the image from upstream's `--target build`), `UPSTREAM_SERVER_IMAGE`, `COMMIT`.

- [ ] **Step 1: Write `check-image.sh` with the server checks** (the test for this task). For `server`, it asserts:
  - label `org.opencontainers.image.revision` = `<full-commit>`;
  - label `org.bloem-studios.upstream-release` = `UPSTREAM_TAG` from `bloem/upstream-release.env`;
  - `docker run --rm <image> version` JSON has `version` = `v0.1.0-beta.1+bloem.<first 12 of commit>` and `commit` = `<full-commit>`;
  - `/usr/share/velvet/plugins/index.json` and `/opt/velvet-media/bin/ffmpeg` exist in the image, checked by `docker create` + `docker cp` (the image has no shell).
- [ ] **Step 2: Run it against the published image to see it fail.** Run `bloem/scripts/check-image.sh server ghcr.io/velvet-project/velvet-server:v0.1.0-beta.1 $(git rev-parse HEAD)`. Expected: FAIL on the revision label (`663fa06…` ≠ HEAD).
- [ ] **Step 3: Write `bloem/docker/server.Dockerfile`.** Stage 1 `FROM ${BUILD_IMAGE} AS build`. Final stage `FROM ${UPSTREAM_SERVER_IMAGE}`, then `COPY --from=build` `/out/velvet-server`, `/out/velvet-performer-identity` and `/out/velvet-scene-match-transfer` to `/`, with the same paths and ownership as upstream (`apps/server/Dockerfile` lines 204–206 at the tag), plus the three labels.
- [ ] **Step 4: Build by hand and check.**
  - Build the compile stage: `docker build --target build --build-arg VERSION=v0.1.0-beta.1+bloem.$(git rev-parse --short=12 HEAD) --build-arg COMMIT=$(git rev-parse HEAD) -t bloem/velvet-server-build:$(git rev-parse --short=12 HEAD) apps/server`.
  - Build the overlay: `docker build -f bloem/docker/server.Dockerfile` with the three build args, tagged `bloem/velvet-server:<sha12>`.
  - Run `check-image.sh server …`. Expected: PASS.
- [ ] **Step 5: Commit.** `git add bloem/upstream-release.env bloem/docker/server.Dockerfile bloem/scripts/check-image.sh && git commit` with message `build(bloem): server overlay image on the upstream release`. End every commit message with `Assisted-by: Claude Code (Claude Opus 5.5)` and `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

### Task 2: Web overlay image

**Files:**
- Create: `bloem/docker/web.Dockerfile`
- Modify: `bloem/scripts/check-image.sh` (add the `web` checks)

**Interfaces:**
- Consumes: `check-image.sh` from Task 1.
- Produces: `bloem/docker/web.Dockerfile`, built with build args `BUILDER_IMAGE` (the image from upstream's `--target builder`), `UPSTREAM_WEB_IMAGE`, `COMMIT`.

- [ ] **Step 1: Add the web checks.** They assert:
  - the same two labels as the server;
  - `/app/src/server/cross-site-request-guard.js` contains `origin === 'null' && req.headers['sec-fetch-site'] === 'same-origin'`;
  - `/app/dist/index.html` exists;
  - `/app/package.json` `version` equals the upstream tag's `apps/web/package.json` version, which proves node_modules match.
- [ ] **Step 2: Run against the published web image to see it fail.** Expected: FAIL on the revision label and on the guard-fix check.
- [ ] **Step 3: Write `bloem/docker/web.Dockerfile`.** `FROM ${BUILDER_IMAGE} AS builder`. Final stage `FROM ${UPSTREAM_WEB_IMAGE}`, then `COPY --from=builder --chown=1000:1000` `/app/dist`, `/app/src` and `/app/package.json` to `/app/`, and `scripts/plugin-startup.mjs` and `scripts/start-server.mjs` to `/app/scripts/`, as upstream's production stage does (`apps/web/Dockerfile` lines 156–160 at the tag). Add the labels. Keep upstream's `node_modules`, `/plugins`, `/usr/local/bin` and `/app/data` untouched.
- [ ] **Step 4: Build by hand and check.**
  - Build the compile stage: `docker build --target builder --build-arg VERSION=… --build-arg COMMIT=… -t bloem/velvet-web-builder:<sha12> apps/web`.
  - Build the overlay.
  - Run `check-image.sh web …`. Expected: PASS.
- [ ] **Step 5: Commit** with message `build(bloem): web overlay image on the upstream release`.

### Task 3: One build script with guards

**Files:**
- Create: `bloem/scripts/build-images.sh`
- Create: `bloem/scripts/build-images.test.sh`

**Interfaces:**
- Consumes: both Dockerfiles and `check-image.sh`.
- Produces: `bloem/scripts/build-images.sh [--save <dir>]` → builds both images for HEAD. Prints `server=bloem/velvet-server:<sha12> web=bloem/velvet-web:<sha12>` on its last line. With `--save`, it also writes `<dir>/velvet-images-<sha12>.tar` (`docker save` of both images) and a `.sha256` file next to it.

- [ ] **Step 1: Write the failing tests** in `build-images.test.sh`. Each test runs the script in a temporary `git worktree` and checks the exit code and a message substring:
  - `test_refuses_dirty_tree`: an uncommitted file → exit 1, message contains `uncommitted changes`.
  - `test_refuses_stale_upstream_release`: a local tag `v0.1.0-beta.2` on a commit the branch contains, with `UPSTREAM_TAG` still beta.1 → exit 1, message contains `upstream-release.env says v0.1.0-beta.1 but the branch contains v0.1.0-beta.2`. Tags are shared by every worktree, so create it under a name only the test uses (`v0.1.0-beta.2`) and delete it in a `trap` (`git tag -d`); never push it.
  - `test_refuses_changed_web_dependencies`: a commit changing `apps/web/package-lock.json` → exit 1, message contains `web dependencies changed since v0.1.0-beta.1`.
  - `test_refuses_schema_change`: a commit changing `apps/server/internal/storage/migrations_registry.go` → exit 1, message contains `schema changed since v0.1.0-beta.1`.
  - Each test reaches its guard before any `docker build`, so they run fast.
- [ ] **Step 2: Run the tests to see them fail.** `sh bloem/scripts/build-images.test.sh`. Expected: FAIL (the script does not exist).
- [ ] **Step 3: Implement `build-images.sh`.**
  - The guards, in the order the tests name. The newest tag the branch contains is `git describe --tags --abbrev=0 --match 'v*'`. The dependency guard is `git diff --quiet $UPSTREAM_TAG -- apps/web/package.json apps/web/package-lock.json apps/web/patches`. The schema guard is the same for `migrations_registry.go`.
  - Then the two-stage builds from Tasks 1–2, and `check-image.sh` for both.
  - Then the optional `--save`.
- [ ] **Step 4: Run the tests, then a real build.** `sh bloem/scripts/build-images.test.sh` → all PASS. Then `bloem/scripts/build-images.sh --save /tmp/bloem-velvet` → last line `server=… web=…`, and the tar plus its `.sha256` exist.
- [ ] **Step 5: Commit** with message `build(bloem): build-images.sh with release, dependency and schema guards`.

### Task 4: Fixture smoke with our images, plus fork docs and the upstream-merge drill

**Files:**
- Create: `bloem/scripts/smoke.sh`
- Create: `docs/bloem/README.md`
- Create: `docs/bloem/seams.md`

**Interfaces:**
- Consumes: the images from Task 3.
- Produces: `bloem/scripts/smoke.sh <server-image> <web-image>` → runs Velvet's disposable fixture smoke against our images. Exit 0 prints upstream's success line.

- [ ] **Step 1: Write `smoke.sh`.**
  - It makes synthetic media in a fresh temp dir: two 10-second test videos (`testsrc2` + `sine`, H.264/AAC, 1280×720) made with the upstream image's own FFmpeg (`docker run --rm --entrypoint /opt/velvet-media/bin/ffmpeg -v <dir>:/out <UPSTREAM_SERVER_IMAGE> …`), plus the `.velvet-smoke-fixture` marker.
  - It writes a temporary `deploy/rc/.env` with generated throwaway secrets if none exists, using `scripts/generate-secrets.sh deploy/rc`. Remove it afterwards if the script created it.
  - It writes `deploy/rc/release.env` naming our two images and every other variable `preflight.sh` requires for local images (see `preflight.sh` at the tag).
  - It runs `SMOKE_FIXTURE_MEDIA_PATH=<dir> deploy/rc/run-smoke.sh`.
  - If upstream's Go regression tests in `run-smoke.sh` need PostgreSQL, start it with `scripts/test-postgres.sh` as upstream CI does, and stop it at the end.
- [ ] **Step 2: Run it.** `bloem/scripts/smoke.sh bloem/velvet-server:<sha12> bloem/velvet-web:<sha12>`. Expected last line: `Fixture automatic artwork, clean-install, scan, media delivery, backup, restart, unchanged-rescan deduplication, and read-only persistence smoke passed.`
- [ ] **Step 3: Write `docs/bloem/README.md`.** Cover:
  - **Branch model:** `bloem` follows upstream release tags.
  - **How to take a new upstream release:** `git fetch upstream --tags`, `git merge <tag>`, bump `bloem/upstream-release.env` (tag plus both digests from the published images), `build-images.sh`, `smoke.sh`, then the infrastructure deploy.
  - **The overlay approach**, and when to build fully instead: the dependency or schema guard trips.
  - **The migration-track rule from the spec.**
- [ ] **Step 4: Write `docs/bloem/seams.md`.** List every upstream file Bloem changed, with the commit and why: `apps/web/src/server/cross-site-request-guard.js` and its test (`ea7a737`). Note that `bloem/` and `docs/bloem/` are Bloem-only.
- [ ] **Step 5: Do the upstream-merge drill.**
  - Create a throwaway branch `drill/upstream-main` from `bloem`, `git merge upstream/main`, and record conflicts and guard results in `docs/bloem/README.md` under "Merge drill 2026-11". `build-images.sh` is expected to refuse on the schema guard, since upstream main adds two migrations.
  - Delete the drill branch; never push it.
- [ ] **Step 6: Commit** with message `docs(bloem): fork README, seam ledger, fixture smoke and merge drill`.

### Task 5: Deploy and rollback scripts (infrastructure repo)

**Files:**
- Create: `~/projects/infrastructure/velvet/deploy-images.sh`
- Create: `~/projects/infrastructure/velvet/rollback-images.sh`
- Modify: `~/projects/infrastructure/velvet/compose.override.yaml` (a variant without the patch mount, written by the deploy)

**Interfaces:**
- Consumes: `build-images.sh --save` output: a tar, its `.sha256`, and the image names.
- Produces: `deploy-images.sh [--dry-run] <tar>` and `rollback-images.sh [--dry-run] <stamp>`.

- [ ] **Step 1: Write `deploy-images.sh --dry-run` first.** It prints the plan without changing anything, in this exact order:
  1. Verify the tar against `.sha256`.
  2. Read both image names and revision labels from the tar (`docker load` into develop's local daemon, or `tar -xO manifest.json`). Refuse if the server and web revisions differ.
  3. Stream the tar to CT192 (`ssh root@ns18 pct exec 192 -- docker load`).
  4. Run `/opt/velvet/backup.sh`.
  5. Save the rollback files `.env.before-bloem-<sha12>` and `compose.override.yaml.before-bloem-<sha12>` in `/opt/velvet/src/deploy/rc`.
  6. Set `VELVET_SERVER_IMAGE` and `VELVET_WEB_IMAGE` in `.env`.
  7. Install the override without the patch volume.
  8. Run `sh preflight.sh` and `docker compose up -d --wait`.
  9. Post-checks:
     - `velvet-server version` shows `+bloem.<sha12>`;
     - public `/healthz` 200;
     - server log has `hardware graph probe passed` for `qsv`;
     - `POST /auth/logout` with `Origin: null` and `Sec-Fetch-Site: same-origin` gives 303, and with `Sec-Fetch-Site: cross-site` gives 403.
- [ ] **Step 2: Test the dry run.**
  - `deploy-images.sh --dry-run /tmp/bloem-velvet/velvet-images-<sha12>.tar` → prints steps 1–9 and exits 0.
  - With a tar whose two images have different revision labels → exits 1 with `server and web images come from different commits`.
- [ ] **Step 3: Implement the real run.** Each step is idempotent: loading an image again, a backup, and rollback files that are kept if they already exist for this sha.
- [ ] **Step 4: Write `rollback-images.sh <sha12>`.** It restores both `before-bloem-<sha12>` files and runs `docker compose up -d --wait`. Its `--dry-run` prints that. Test the dry run.
- [ ] **Step 5: Commit in the infrastructure repo** with message `velvet: deploy-images.sh and rollback-images.sh for Bloem images`. Push to `origin main`, as the infrastructure repo does for runbook changes.

### Task 6: Deploy to CT192 (checkpoint: only after Jim says go)

**Files:**
- Modify: `~/projects/infrastructure/velvet/README.md`, `velvet/patches/README.md`, `OPERATIONS.md`

- [ ] **Step 1: Report to Jim.** Send the fork commit, image names, smoke result and dry-run output, and wait for "go".
- [ ] **Step 2: Deploy.** Run `deploy-images.sh /tmp/bloem-velvet/velvet-images-<sha12>.tar`. Expected: every post-check passes.
- [ ] **Step 3: Check the running stack.** All four services are healthy, the Movies scan continues (`unchangedFiles` does not reset), and there are no new ERROR lines in 10 minutes.
- [ ] **Step 4: Update the runbook.**
  - Images, how to take an upstream release, rollback.
  - The patch mount is gone from the running override, but `/opt/velvet/patches` on CT192 (and `velvet/patches` in
    the infrastructure repo) stays until the rollback window closes, that is until no rollback to the pre-bloem files
    can be needed any more: the restored `compose.override.yaml.before-bloem-<sha12>` bind-mounts
    `/opt/velvet/patches/cross-site-request-guard.js`, and `rollback-images.sh` refuses to run if that bind source is
    missing.
  - The OPERATIONS entry.
- [ ] **Step 5: Hand back to Jim.** Ask him to play a video and sign out in his browser. Commit and push the infrastructure repo, and push the fork's `bloem` branch.
