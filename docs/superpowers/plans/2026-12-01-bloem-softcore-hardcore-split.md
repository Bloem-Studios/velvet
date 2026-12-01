# Softcore / Hardcore movie libraries — plan (2026-12-01)

Jim, 2026-11-30: "We should split per library we define..we define the names." "Hardcore would just be HD in this
case, Softcore would just be softcore." "yes to both" (test the re-point first — done 2026-11-30, identity kept — then
switch after the Bloem Admin app work; leftovers removed for real). 2026-12-01: "go it".

## Facts (CT192, 2026-11-30 ~23:50 UTC)

- Movies = Main Library `00000000-0000-4000-8000-000000000001` (DefaultLibraryID, cannot be deleted), source
  `102c4cbe-6059-49fc-8279-044d12a2eccf`, locator `/mnt/sharedrives/zd-storage-ceph/xxx/movies`. 2,542 movies:
  1,464 have a file under `softcore/` (774 of them also under an import folder), 75 only under `hd/`, 1,003 only under
  `softcore-import/` or `softcore-import-4k/` (staging).
- "zz Re-point test" `14845f83-1f91-43ad-b53f-b152fa54772e`, source `232814c4…` on `xxx/movies/hd`: 75 movies. Its
  providers: StashDB, ThePornDB, TMDB (Velvet's defaults); Movies also has "Local NFO".
- A re-pointed source rehashes every file (test: 77 hashed) and keeps scene ids; files outside the new root become
  missing. Hash permits are shared across scans (24), so a second scan beside Scenes adds no storage load: no pause.
- Velvet's `REMOVE_METADATA_ONLY` (`storage.RemoveFileCatalogMetadata`) is the right removal — it excludes a file
  location and deletes the rendition, and the scene when nothing is left — but its API refuses read-only sources
  (`filelifecycle.resolve` → `ErrReadOnly`), and the media share is read-only.

## Steps

1. **Fork: purge missing files** (`apps/server/internal/httpapi/bloem_library_routes.go`, Bloem route list only).
   `POST /api/v1/bloem/admin/libraries/{libraryId}/purge-missing` `{dryRun: bool, limit?}`, `administer`: for each
   file location of the library with `available = false` and `catalog_excluded = false`, call upstream's
   `RemoveFileCatalogMetadata` (same transaction as the API's metadata-only removal; never touches bytes). Answers
   counts: locations, scenes that would be / were deleted. Dry run changes nothing. Refused while a scan of that
   library is queued or running (a scan mid-way has not marked missing yet). Tests with the test PostgreSQL.
2. **Infra scripts** (infrastructure repo):
   - `match-tmdb-ids.sh`: every library in `BLOEM_MOVIE_LIBRARY_IDS` (from `.env`), files by `file_locations.library_id`
     instead of the fixed Movies source.
   - `velvet-scan-queue.sh` / `velvet-watchdog.sh`: label `Movies` → `Softcore`, add `Hardcore` (resume and watch it like
     Softcore).
   - `purge-missing.sh` wrapper (dry run by default).
3. **Build, smoke, deploy** the fork change.
4. **Hardcore**: rename "zz Re-point test" → **Hardcore**, add the "Local NFO" provider as Movies has it, add its id to
   `BLOEM_MOVIE_LIBRARY_IDS` (`.env`, backup first; web restart picks it up).
5. **Softcore**: rename Movies → **Softcore**, re-point its source to `xxx/movies/softcore` (source renamed too), start
   its scan (rehash of ~8.7 TB beside the Scenes scan; ~2.5 h+). Install the updated scan queue / watchdog first so a
   restart mid-scan resumes it.
6. **After the Softcore scan completes**: purge dry run on Softcore (expect ~1,078 movies deleted: 75 hd-only + 1,003
   staging-only; ~774 import copies dropped from kept movies), then apply. Then run the sidecar import and TMDB
   matcher for both libraries.
7. **Check** Softcore ≈ 1,464 movies, Hardcore = 75, Movies tab shows both in the switcher, a movie from each plays;
   record (README, OPERATIONS, fork README, OmniMem).

Rollback: steps 4–5 are renames and a locator change (undo by PATCH). Step 6 deletes catalog rows: covered by the
nightly/pre-deploy `pg_dump`; take a fresh `backup.sh` right before applying the purge.

## Outcome (2026-12-01 09:30–09:40 UTC)

Done on CT192 with image bc68147b8ac0. Softcore rescan `ba68fae2` completed (3,982 files, 9.3 TB, 0 failed). The
first dry run was blocked by `purge_scan_predates_source` from two system-managed performer-gallery sources, which
Velvet writes itself; a quick rescan (`b706cfd6`, all unchanged) cleared it, and `5924415` stops such sources from
blocking. The dry run's 1,078 matched an independent SQL count; after `backup.sh`
(`velvet-20261201T093427Z.dump`), the apply removed 8,751 locations: Softcore 2,544 → 1,466 scenes (1,465 with a file
plus 1 unmanaged). Hardcore: its old test row (1 location, 0 scenes) was purged after rescan `23eeb38a`; 75 movies.
Sidecar import had nothing to do; the TMDB matcher queued 23 + 75. A movie from each library played. Rollback of the
purge: restore that dump (it predates both purges).

Correction (11:10 UTC): the "1 unmanaged" scene above is the redirect left by an earlier StashDB combine, so Softcore
listed 1,465 movies after the purge. Then 17 films whose folder holds two versions were combined into one movie
each (`0ae9e4e`, combine-scenes; matcher combines before matching): Softcore lists 1,448.
