# Bloem Velvet Phase 2 — Library Switcher and Movies View Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Scenes | Movies | VR switcher that every browse view follows, and a Movies view (poster grid and movie page) for movie libraries, deployed to CT192.

**Architecture:** Web-first. A Bloem-owned current-library store feeds Velvet's existing library resolution, so every view follows the switch through one upstream seam. Movie libraries come from gateway config (`BLOEM_MOVIE_LIBRARY_IDS`), with no schema. The `/scenes` and `/scene/$id` routes render Bloem wrappers that pick the movie layout or Velvet's own page. On the server, the only change is allowing a second scene artwork role, `backdrop`. Plot, poster and backdrop for movies come from the folders' `.nfo`, `poster.jpg` and `fanart.jpg`, through an ops script on CT192 that uses Velvet's existing per-scene local-metadata and artwork-upload APIs.

**Tech Stack:** React + TanStack Router/Query + Lingui + Vitest/Testing Library (apps/web), Node gateway (apps/web/src/server), Go (apps/server), bash and Node on CT192.

**Spec:** `docs/superpowers/specs/2026-11-29-bloem-libraries-and-admin-activity-design.md` (Phase 2, including "Movies view").

## Global Constraints

- Branch work off `bloem` in a worktree; land by fast-forward into `bloem`; deploy with `infrastructure/velvet/deploy-images.sh` (Jim, 2026-11-30: "deploy as needed at will").
- **No database schema change** (`build-images.sh` schema guard). **No web dependency change** (dependency guard). New npm packages are not allowed.
- Minimal seams: new code in Bloem-owned files under `apps/web/src/bloem/`, `apps/web/src/server/bloem/` and `apps/server/internal/bloem/`. Every upstream file touched is listed with its reason in `docs/bloem/seams.md`, in the same commit that touches it.
- UI copy: everything visible in a movie library says "Movie"/"Movies", never "Scene"/"Scenes". New strings use Lingui `t` like upstream. `src/locales/*/messages.po` changes produced by `lingui extract` are part of the commit.
- Movie libraries are the IDs in gateway env `BLOEM_MOVIE_LIBRARY_IDS` (comma-separated UUIDs; empty = none). On CT192: `00000000-0000-4000-8000-000000000001` (Movies).
- Switcher entries are the libraries from `GET /api/v1/libraries` in API order, labelled with the library name, shown only when there are 2 or more.
- The current library is persisted per browser in localStorage key `bloem.currentLibraryId`. An unknown or deleted ID falls back to the first library. A `?library=` URL parameter sets it.
- Poster grid: 2:3 frames, `object-cover`, title, year (from `releaseDate`) and runtime (from `durationMs`, as `1h 03m`). Sort options: Title, Year (server sort `release_date`), Date added (`created_at`), Duration (`duration`).
- Movie page shows: backdrop (artwork role `backdrop`; if absent, a blurred cover), poster, title, year, runtime, plot (`description`), director (`director` when set), cast (performers), studio, a "TMDB" link when a `tmdb` external alias exists (`https://www.themoviedb.org/movie/<id>`), Play, and file details (container, resolution, video and audio codec, size). **No rating** (there is no field; adding one needs schema).
- Commit trailers: `Assisted-by: Claude Code (Claude Opus 5.5)` and `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. **A view that ignores the switch**, e.g. header search or home performers still showing the first library. Test: Task 2, `test_every_default_follows_current_library` (search, home feed and `getDefaultLibraryId`).
2. **A stale or deleted saved library ID** after an admin deletes a library: the app must fall back, not show an empty or erroring app. Test: Task 2, `test_unknown_saved_library_falls_back_to_first`.
3. **A movie with no artwork, plot or release date** (not yet matched, or scan still running): the poster grid and movie page must render cleanly with placeholders. Test: Task 4 and Task 5 fixtures with null `releaseDate`, empty `description`, no cover and no backdrop.
4. **Gateway config fetch failing or unauthenticated:** movie layout off, app still works. Test: Task 3, `test_config_failure_means_no_movie_libraries`.
5. **Upstream scene page or edit still reachable for movies** (`/scene/$id/edit` must keep working; only `/scene/$id` switches layout). Test: Task 5, `test_edit_route_uses_upstream_editor`.

---

### Task 1: Scene `backdrop` artwork role (server)

**Files:**
- Modify: `apps/server/internal/storage/artwork.go` (role map near line 34; `validArtworkRole` near line 188)
- Modify: `apps/server/api/openapi.yaml` (only if it enumerates artwork roles; then also run `make sdk-sync`)
- Test: `apps/server/internal/storage/artwork_bloem_backdrop_test.go` (new)
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Produces: artwork role `"backdrop"` for target kind `scene`. It is accepted by `POST /api/v1/libraries/{libraryId}/artwork/scene/{sceneId}/backdrop/upload` and served by `GET …/artwork/scene/{sceneId}/backdrop`, fitted into 1920×1080. `cover` behaviour is unchanged.

- [ ] **Step 1: Write the failing tests.**
  - `TestSceneBackdropRoleIsValid` asserts `validArtworkRole(ArtworkTargetScene, "backdrop")`.
  - `TestSceneBackdropUploadIsStoredAlongsideCover`: upload a cover and a backdrop for one scene (PostgreSQL test lane, as the neighbouring artwork tests do), then assert both artwork reads return their own assets and the cover is untouched.
- [ ] **Step 2: Run them to see them fail.** `go test ./internal/storage -run 'Backdrop' -count=1` (with the test DB env the neighbouring tests use). Expected: FAIL (invalid role).
- [ ] **Step 3: Add the role.** Add `backdrop` to the scene roles with a 1920×1080 fit. Check that the artwork-upload and get handlers take the role from the path and need no further change.
- [ ] **Step 4: Run the tests and the package suite.** `go test ./internal/storage ./internal/httpapi -count=1` → PASS, and `make -C apps/server check` passes (or name the pre-existing failures).
- [ ] **Step 5: Commit** `feat(bloem): scenes accept a backdrop artwork role`, with the seam ledger entry.

### Task 2: Current-library store, switcher and library fallback (web)

**Files:**
- Create: `apps/web/src/bloem/currentLibrary.ts`, `apps/web/src/bloem/LibrarySwitcher.tsx`
- Modify: `apps/web/src/platform/velvet/librarySelection.ts` (`resolveLibraryId`, `getDefaultLibraryId`)
- Modify: `apps/web/src/components/Layout.tsx` (mount the switcher beside `VideoTypeDropdown`, around lines 245–255; `MobileTabBar.tsx` gets it too if the header cluster is hidden on mobile)
- Modify: `apps/web/src/platform/query/keys.ts` (add `libraryId` to `homepagePerformers` and `searchResults`) and their callers
- Test: `apps/web/src/bloem/__tests__/currentLibrary.test.ts`, `apps/web/src/bloem/__tests__/LibrarySwitcher.test.tsx`
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Produces:
  - `getCurrentLibraryId(): string | null`, `setCurrentLibraryId(id: string): void`, `subscribeCurrentLibrary(listener: () => void): () => void`, `useCurrentLibraryId(): string | null` (useSyncExternalStore), all in `apps/web/src/bloem/currentLibrary.ts`.
  - `resolveLibraryId(libraries, ...preferred)` now returns the first non-empty preferred ID, otherwise the current library if it is in `libraries`, otherwise `libraries[0]`. `getDefaultLibraryId` does the same.
- Consumes: nothing from earlier tasks.

- [ ] **Step 1: Write the failing tests.** Exact names:
  - `test_set_persists_and_notifies`
  - `test_unknown_saved_library_falls_back_to_first`
  - `test_url_library_param_sets_current`
  - `test_every_default_follows_current_library`: `getDefaultLibraryId`, home feed's library and header search's library all equal the current library after a switch.
  - `test_switcher_hidden_with_one_library`
  - `test_switcher_lists_libraries_in_api_order_and_switches`: clicking "VR" sets the current library and invalidates library-scoped queries.
- [ ] **Step 2: Run them to see them fail.** `npx vitest run src/bloem src/platform/velvet/__tests__/librarySelection.test.tsx` → FAIL.
- [ ] **Step 3: Implement the store, the fallback in `librarySelection.ts`, the switcher and the query-key changes.** Switching calls `queryClient.invalidateQueries` for keys that embed a library ID, or relies on keys changing; say which in the report. Use upstream's dropdown/pill styling (reuse `VideoTypeDropdown`'s pattern).
- [ ] **Step 4: Run the tests, then `npm test`, `npm run typecheck` and `npx eslint` on the changed files** → PASS.
- [ ] **Step 5: Commit** `feat(bloem): library switcher that every view follows`.

### Task 3: Movie-library config (gateway + client)

**Files:**
- Create: `apps/web/src/server/bloem/config.js` (Express router: `GET /api/bloem/config` behind `requireAuth`, returning `{ movieLibraryIds: string[] }` from `BLOEM_MOVIE_LIBRARY_IDS`; invalid entries dropped)
- Modify: `apps/web/src/server/server.js` (one line to mount it, next to `/api/config`)
- Create: `apps/web/src/bloem/movieLibraries.ts` (`useMovieLibraryIds(): ReadonlySet<string>`, `isMovieLibrary(id)`; query key `['bloem','config']`; on error, an empty set)
- Test: `apps/web/src/server/bloem/__tests__/config.test.js`, `apps/web/src/bloem/__tests__/movieLibraries.test.ts`
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Produces: `GET /api/bloem/config` → `200 {"movieLibraryIds":[…]}` when signed in, `401` otherwise; `useMovieLibraryIds()`.

- [ ] **Step 1: Write the failing tests.**
  - `test_parses_env_ids_and_drops_invalid`
  - `test_requires_auth`
  - `test_config_failure_means_no_movie_libraries`
- [ ] **Step 2: Run to see them fail.**
- [ ] **Step 3: Implement.** If gateway routes must be listed somewhere for the cross-site guard or the route table, follow how `/api/config` is mounted.
- [ ] **Step 4: Run the tests and `npm test`** → PASS.
- [ ] **Step 5: Commit** `feat(bloem): movie libraries from gateway config`.

### Task 4: Movies browse page (poster grid)

**Files:**
- Create: `apps/web/src/bloem/movies/MoviesPage.tsx`, `apps/web/src/bloem/movies/MoviePosterCard.tsx`, `apps/web/src/bloem/movies/formatRuntime.ts`, `apps/web/src/bloem/BloemScenesRoute.tsx` (renders `MoviesPage` when the current library is a movie library, else upstream `CanonicalScenes`)
- Modify: `apps/web/src/platform/router/appRouter.tsx` (`/scenes` component → `BloemScenesRoute`)
- Modify: `apps/web/src/platform/velvet/canonicalScenesSdk.ts:51` and `apps/web/src/modules/browse/canonicalSceneBrowseQuery.ts:41-44` (allow `release_date` sort) only if `MoviesPage` reuses them; otherwise call the generated SDK directly
- Modify: `apps/web/src/components/PillNav.tsx`, `MobileTabBar.tsx` (nav label "Movies" when the current library is a movie library)
- Test: `apps/web/src/bloem/movies/__tests__/MoviesPage.test.tsx`, `formatRuntime.test.ts`
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Consumes: `useCurrentLibraryId()` (Task 2), `useMovieLibraryIds()` (Task 3), upstream `canonicalScenesQueryOptions` or the SDK list call.
- Produces: `formatRuntime(ms: number | null): string` (`3780000` → `"1h 03m"`, `null` → `""`); `MoviePosterCard({ scene })`.

- [ ] **Step 1: Write the failing tests.**
  - `formatRuntime`: 3,780,000 → `"1h 03m"`; 2,700,000 → `"45m"`; null → `""`.
  - `test_movie_library_shows_poster_grid_with_title_year_runtime`, using a fixture with `releaseDate "1988-12-23"`, `durationMs 3780000` and an artwork URL.
  - `test_missing_metadata_renders_placeholders`: null `releaseDate`, no artwork, `durationMs 0`.
  - `test_sort_options_title_year_added_duration`: choosing Year requests `sort=release_date`.
  - `test_non_movie_library_renders_upstream_scenes`.
  - `test_nav_label_says_movies`.
  - `test_no_scene_wording_in_movie_library`: no text matching `/\bscenes?\b/i` on the page.
- [ ] **Step 2: Run to see them fail.**
- [ ] **Step 3: Implement.**
  - Reuse upstream pieces where they fit: paging, `LoadErrorState`, `BrowsePageHeader`, the skeleton pattern with `aspect-[2/3]`, the performer-card frame `aspect-[2/3]` + `object-cover`. Cards link to `/scene/$id`.
  - Keep search, filters and pagination behaviour like upstream's Scenes page, but only the controls that make sense for movies: search, sort, paging.
- [ ] **Step 4: Run the tests, `npm test`, typecheck and lint** → PASS.
- [ ] **Step 5: Commit** `feat(bloem): Movies poster grid`.

### Task 5: Movie page

**Files:**
- Create: `apps/web/src/bloem/movies/MoviePage.tsx`, `apps/web/src/bloem/BloemSceneRoute.tsx` (reads the cached `canonicalSceneQueryOptions(id)`; renders `MoviePage` for a movie library, else upstream `SceneDetail`)
- Modify: `apps/web/src/platform/router/appRouter.tsx` (`/scene/$id` component → `BloemSceneRoute`; `/scene/$id/edit` unchanged)
- Test: `apps/web/src/bloem/movies/__tests__/MoviePage.test.tsx`
- Modify: `docs/bloem/seams.md`

**Interfaces:**
- Consumes: Tasks 2–4; Task 1's backdrop role via `GET /api/v1/libraries/{libraryId}/artwork/scene/{sceneId}/backdrop` (404 or empty → blurred cover); upstream `CanonicalPlaybackPlayer` and `sceneDetailSections` exports (`StarringLine`, `ClampedDescription`, `SceneSpecGrid` as useful).

- [ ] **Step 1: Write the failing tests.**
  - `test_movie_page_shows_backdrop_title_year_runtime_plot_cast_play`.
  - `test_tmdb_link_from_external_alias`: alias `{namespace:"tmdb",externalId:"264467"}` → link `https://www.themoviedb.org/movie/264467`.
  - `test_missing_backdrop_uses_blurred_cover`.
  - `test_missing_plot_and_director_hidden_cleanly`.
  - `test_file_details_from_renditions`: container, 1920×1080, codecs, size.
  - `test_play_starts_upstream_player`.
  - `test_edit_route_uses_upstream_editor`.
  - `test_non_movie_scene_renders_upstream_page`.
- [ ] **Step 2: Run to see them fail.**
- [ ] **Step 3: Implement.** Play uses upstream's player component and playback flow unchanged, so resume, progress reports and sign-out behaviour are Velvet's own.
- [ ] **Step 4: Run the tests, `npm test`, typecheck and lint** → PASS.
- [ ] **Step 5: Commit** `feat(bloem): movie page`.

### Task 6: Sidecar import script (infrastructure repo)

**Files:**
- Create: `~/projects/infrastructure/velvet/import-movie-sidecars.sh`, `~/projects/infrastructure/velvet/velvet-movie-sidecars.cron`
- Modify: `~/projects/infrastructure/velvet/README.md` (Files list)

**Interfaces:**
- Consumes: Task 1's backdrop upload route; Velvet's existing `POST /api/v1/libraries/{libraryId}/scenes/{sceneId}/local-metadata` (preview, then apply with `expectedDigest`).
- Produces: `import-movie-sidecars.sh [--dry-run] [--limit N] [--skip-backdrop]` on CT192, run every 30 minutes with a flock, logging to `/var/log/velvet-movie-sidecars.log`. For each movie in the movie libraries (`BLOEM_MOVIE_LIBRARY_IDS` from the CT's `.env`) that lacks a description, a cover or a backdrop:
  1. Run NFO preview, then apply. This fills title, plot, date, studio, cast, tags and `poster.jpg` as cover, without overriding manual edits, as Velvet guarantees.
  2. If the movie has no backdrop and the folder (the same path inside the CT) has `fanart.jpg`, upload it as `backdrop`.
- Idempotent; at most 4 requests per second; never prints secrets.

- [ ] **Step 1: Dry-run design first.** `--dry-run` lists what would be imported (counts and the first five). Test it on CT192 with read-only SQL. It must not use `find` on Ceph: use the scene's known location path and test the two sibling files directly.
- [ ] **Step 2: Implement.** Before Task 7's deploy, the backdrop upload is refused (the role doesn't exist yet), so test only the NFO path live (`--limit 3 --skip-backdrop`). Show the three movies gained a description and cover (API reads). The backdrop path is tested live in Task 7 Step 4.
- [ ] **Step 3: Commit and push the infrastructure repo.** Installing the script and cron on CT192 happens in Task 7.

### Task 7: Build, smoke, deploy

- [ ] **Step 1: Land.** Fast-forward `bloem` and push it. On develop, run `bloem/scripts/build-images.sh --save /tmp/bloem-velvet` and `bloem/scripts/smoke.sh <server> <web>` → success line.
- [ ] **Step 2: Add `BLOEM_MOVIE_LIBRARY_IDS` to velvet-web's environment.** In `infrastructure/velvet/compose.override.bloem.yaml`, set `BLOEM_MOVIE_LIBRARY_IDS: ${BLOEM_MOVIE_LIBRARY_IDS:-}`, then copy the file to `compose.override.yaml`. Set `BLOEM_MOVIE_LIBRARY_IDS=00000000-0000-4000-8000-000000000001` in CT192's `.env`. `deploy-images.sh` must keep working: its drift check accepts the repo's current override. If the change makes the check refuse, update the check's expected files in the same commit.
- [ ] **Step 3: Deploy.** `deploy-images.sh --dry-run <tar>`, then the real run → all post-checks OK.
- [ ] **Step 4: Install the sidecar script and cron.** First run it with `--limit 3` and show backdrops arrived (API reads), then run it in full.
- [ ] **Step 5: Live checks.**
  - `/api/bloem/config` returns the Movies ID when signed in.
  - The movie page for "Brain Sex" shows its backdrop, plot and TMDB link.
  - The Scenes and VR libraries still use upstream pages.
- [ ] **Step 6: Record.** Runbook and OPERATIONS entry, the seam ledger complete, push both repos.
