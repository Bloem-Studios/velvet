# Bloem Phase 4: insights, person panel, movie wording, VR library, scan progress, alerts — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Admin insights and per-person pages from the play log, "Movie" wording throughout movie libraries, a proper VR library, a scan progress page, and Pushover alerts for real problems.

**Architecture:** Two new read-only admin endpoints over the Phase 3 play log (insights aggregates, person detail) in `internal/bloem/activity` + `internal/httpapi/bloem_*`; web admin sections/panels under `apps/web/src/bloem/admin/`; a Bloem noun hook swapped into ~10 upstream "Scene" strings; `BLOEM_VR_LIBRARY_IDS` beside the movie setting; a scan progress section over upstream's scan API; an alert watchdog script in the infrastructure repo running on develop.

**Tech Stack:** Go 1.27 + PostgreSQL test lane, OpenAPI + generated TS SDK, React/TanStack Query/Lingui/Tailwind, vitest, bash.

**Spec:** `docs/superpowers/specs/2026-11-29-bloem-libraries-and-admin-activity-design.md`, section "Phase 4" (confirmed 2026-11-30), plus Constraints and Anti-goals.

## Global Constraints

- Minimal seams: Bloem code in `apps/server/internal/bloem/`, `apps/web/src/bloem/`, `apps/web/src/server/bloem/`; new files in upstream packages only where Go needs them (`internal/httpapi/bloem_*.go`); every upstream file touched gets a row in `docs/bloem/seams.md` citing its commit (a `docs(bloem)` follow-up commit is fine).
- No database change to upstream tables; fork schema changes only as a new additive step in `internal/bloem/schema` (none planned).
- **No new dependencies** (server or web). Charts are plain HTML/CSS/SVG.
- Admin endpoints: `readCatalog` + `handler.bloemActivityAdmin` (no audit row per poll), as Phase 3; viewers get 403; no names/emails/IPs in logs.
- New strings use Lingui `t`; locale catalogs are not committed.
- Every new route in `apps/server/api/openapi.yaml` (tag `Bloem`), SDK regenerated with `make sdk-sync` (`VELVET_SKIP_NATIVE_SDK_CHECK=1` if Swift is missing), problem-report route list and fixtures regenerated (commands in that test's comment), gateway route entries (`tier: 'admin', noStore: true`).
- Times: the server takes RFC 3339 instants (`from` inclusive, `to` exclusive); the browser sends local midnights (reuse `localMidnight`, `isDateRangeReversed` from `bloem/admin/activityApi.ts`). Hour-of-day buckets use an IANA `tz` parameter validated with `time.LoadLocation` (default `UTC`).
- Mobile: usable at 360 px, no horizontal page scroll, inputs ≥16 px.
- Commit trailers: `Assisted-by: Claude Code (<model>)`, `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Deploys at will to CT192 (`infrastructure/velvet/deploy-images.sh`, dry run first); afterwards run `/opt/velvet/velvet-scan-queue.sh` once (a restart ends the running scan).

## Decisions

- **Peak concurrent streams** = the maximum number of overlapping viewings in the range, a viewing spanning `[started_at, coalesce(ended_at, last_activity_at)]` (sweep over +1/−1 events in SQL).
- **Completion rate** = completed viewings ÷ viewings with `duration_ms > 0`.
- **Top people** ranks accounts by watch time (ties by plays); **top titles** by plays (ties by watch time); 10 each.
- **GPU share** = transcode viewings whose `executor` is not `software` ÷ all transcode viewings.
- Person totals cover the whole retained log; "recent history" = last 20 viewings; devices and IPs grouped with count, first seen, last seen (from `bloem_play_log`).
- Movie noun: when the resolved library is a movie library, "Scene/Scenes/scene/scenes" become "Movie/Movies/movie/movies"; elsewhere upstream wording is unchanged. Components without a QueryClient keep upstream wording (the `ScenesNavLabel` guard).
- VR format chip text: projection → `180°` (`equirectangular_180`), `360°` (`equirectangular_360`, `cubemap_360`), `Fisheye <n>°` (`fisheye_<n>`), else none; stereo → `SBS` (`side_by_side`), `TB` (`top_bottom`), else none; joined with ` · `. Source: `cardRendition.projection`, else first `presentationFormats` entry.
- Scan ETA only in phase `verifying`: remaining files ÷ files-per-second over the last few polls; otherwise "Counting files…".
- Alert dedupe state lives on develop in `~/.local/state/velvet-watchdog/state.json`.

## Review Focus

1. **Empty or tiny ranges** (no viewings, one viewing, a range before any data): insights render zeros and empty charts, no NaN/∞. Test: Task 1 `TestInsightsEmptyRange`; Task 3 `test_insights_empty_range_renders_zeros`.
2. **Time zones**: a viewing at 23:30 UTC counts in the viewer-local hour/day the admin's browser asked for; DST days don't double or drop an hour. Test: Task 1 `TestInsightsBucketsInRequestedTimeZone`.
3. **Unknown person / unprofiled digest** in insights and the person panel: shows `Unknown (<8 chars>)`, panel still opens. Test: Task 2 `TestPersonDetailWithoutProfile`; Task 4 `test_person_panel_for_unprofiled_account`.
4. **Movie wording leaks**: switching to the Scenes library restores "Scenes" everywhere (no stale noun). Test: Task 5 `test_noun_follows_library_switch`.
5. **Watchdog noise**: a scan cancelled by a deploy restart and resumed by the scan queue is not an alert; a flapping check doesn't send more than one message per 6 hours. Test: Task 8 `test_restart_cancel_is_not_an_alert`, `test_reminder_only_after_six_hours`.

---

### Task 1: Insights query and endpoint (server)

**Files:** Create `apps/server/internal/bloem/activity/insights.go`, `insights_test.go`, `apps/server/internal/httpapi/bloem_insights_routes.go`, `bloem_insights_routes_test.go`. Modify `internal/httpapi/bloem_activity.go` (interface method), `internal/httpapi/bloem_activity_routes.go` (`bloemRoutes()` entry), `apps/server/api/openapi.yaml`, generated SDKs, problem-report route list and fixtures, `docs/bloem/seams.md`.

**Interfaces:**
- Produces `type InsightsQuery struct{ From, To time.Time; LibraryID string; Location *time.Location }`; `type Insights struct{ Plays, Viewers int; WatchedMS int64; CompletionRate float64; PeakConcurrent int; PeakAt *time.Time; Days []InsightsDay; Hours [24]InsightsHour; TopTitles []InsightsTitle; TopPeople []InsightsPerson; Delivery InsightsDelivery; Libraries []InsightsLibrary }` with `InsightsDay{Date string /*YYYY-MM-DD in Location*/; Plays int; WatchedMS int64}`, `InsightsHour{Hour, Plays int}`, `InsightsTitle{SceneID, SceneTitle, LibraryID, LibraryName string; Plays int; WatchedMS int64}`, `InsightsPerson{AccountDigest, DisplayName, Email string; Plays int; WatchedMS int64}`, `InsightsDelivery{Direct, Remux, Transcode, TranscodeGPU, TranscodeSoftware int}`, `InsightsLibrary{LibraryID, LibraryName string; Plays int; WatchedMS int64}`; `(*Store).Insights(ctx, InsightsQuery) (Insights, error)`. `Days` covers every day in the range (zeros included).
- Route `GET /api/v1/bloem/admin/activity/insights?from&to&libraryId&tz` → JSON camelCase of `Insights`; `from`/`to` required (400 otherwise), range ≤ 400 days, `tz` IANA (400 if unknown). operationId `getBloemActivityInsights`.

- [ ] **Step 1: Failing tests** (PostgreSQL lane, play-log rows inserted through `Store.RecordSessionStart`/`RecordActivity` or SQL): `TestInsightsCountsPlaysWatchTimeAndCompletion`, `TestInsightsPeakConcurrent` (three viewings, two overlapping → 2 with its time), `TestInsightsBucketsInRequestedTimeZone` (viewing at 2026-11-30T23:30Z with `Europe/Amsterdam` lands on 2026-12-01 hour 0), `TestInsightsTopTitlesAndPeopleOrder`, `TestInsightsDeliverySplit`, `TestInsightsLibraryFilter`, `TestInsightsEmptyRange` (all zeros, `Days` filled, no NaN); handler tests `TestBloemInsightsRefusesViewers`, `TestBloemInsightsValidatesParams`.
- [ ] **Step 2: Run** `cd apps/server && scripts/test-postgres.sh run go test ./internal/bloem/activity ./internal/httpapi -run 'Insights' -count=1 -timeout 30m` → FAIL.
- [ ] **Step 3: Implement** (SQL aggregates over `bloem_play_log` joined to profiles/scenes/libraries; day/hour bucketing with `AT TIME ZONE $tz`; peak via window sum over UNIONed start/end events), route, openapi, `make sdk-sync`, route-list regeneration.
- [ ] **Step 4: Run** Step 2 command + `./internal/httpapi -run 'RouteTable|RouteVersion|RouteAuthorization'` + `make -C apps/server api-compatibility` → PASS; `git diff --exit-code` clean after a second `make sdk-sync`.
- [ ] **Step 5: Commit** `feat(bloem): activity insights endpoint` + seam rows.

### Task 2: Person detail endpoint (server)

**Files:** Create `apps/server/internal/bloem/activity/person.go`, `person_test.go`; extend `bloem_insights_routes.go` (or a new `bloem_person_routes.go`) and tests; openapi, SDK, route list, seams.

**Interfaces:**
- Produces `type PersonDetail struct{ AccountDigest, DisplayName, Email string; Plays int; WatchedMS int64; CompletionRate float64; FirstPlayedAt, LastPlayedAt *time.Time; Live []LiveSession; Recent []HistoryEntry; Devices []PersonDevice; Addresses []PersonAddress }`, `PersonDevice{Label string; Plays int; FirstSeen, LastSeen time.Time}`, `PersonAddress{IP string; Plays int; FirstSeen, LastSeen time.Time}`; `(*Store).PersonDetail(ctx, accountDigest string) (PersonDetail, error)`; `ErrPersonNotFound` when the digest has neither a profile nor play-log rows.
- Route `GET /api/v1/bloem/admin/activity/accounts/{accountDigest}` → JSON; 404 `person_not_found`; digest must be 64 lowercase hex (400 otherwise). operationId `getBloemActivityPerson`.

- [ ] **Step 1: Failing tests**: `TestPersonDetailTotalsRecentDevicesAddresses`, `TestPersonDetailLiveOnlyOwnSessions`, `TestPersonDetailWithoutProfile` (digest only → empty names, data present), `TestPersonDetailNotFound`; handler `TestBloemPersonRefusesViewers`, `TestBloemPersonValidatesDigest`.
- [ ] **Step 2–4:** as Task 1 (filter `-run 'Person'`).
- [ ] **Step 5: Commit** `feat(bloem): person detail endpoint` + seam rows.

### Task 3: Insights page (web)

**Files:** Create `apps/web/src/bloem/admin/InsightsAdmin.tsx`, `insightsCharts.tsx` (bar/column primitives), `__tests__/InsightsAdmin.test.tsx`; extend `activityApi.ts` (`insightsQueryOptions(filter)`, key `['bloem','activity','insights', filter]`, sends `tz: Intl.DateTimeFormat().resolvedOptions().timeZone`); modify `apps/web/src/app/pages/Admin.tsx` (section `{ id: 'insights', label: () => t\`Insights\`, icon: ChartBarIcon }` after Play History + lazy render), gateway route entry in `velvet-gateway-routes.js`, seams.

**Interfaces:** Consumes Task 1's generated `getBloemActivityInsights`. Range presets: Last 7 / 30 / 90 days (default 30) and Custom (two date inputs); library select (All + libraries).

- [ ] **Step 1: Failing tests**: `test_insights_shows_kpis` (plays, watch time `formatRuntime`, completion %, peak with time, viewers), `test_insights_day_and_hour_charts_render_bars_with_labels` (accessible `role="img"` + `aria-label` per chart; bar heights proportional), `test_insights_top_lists_open_person_panel` (click calls the Task 4 opener; stub it), `test_insights_preset_and_custom_range_reach_request`, `test_insights_library_filter_reaches_request`, `test_insights_empty_range_renders_zeros`.
- [ ] **Step 2: Run** `cd apps/web && npx vitest run src/bloem/admin` → FAIL.
- [ ] **Step 3: Implement.** Bars: CSS heights within a fixed-height flex container; values in `title`/`aria-label`; delivery split as one stacked bar with legend; no chart library.
- [ ] **Step 4: Run** new tests, `npx vitest run src/server`, full `npm test` (known flaky: Collections.navigation, CanonicalScenes.workflow, RestrictedNavigation, appRouterPreload, appRouterMiniPlayer, appRouterScrollDock; known failing on base: VidstackVideoPlayer.controls "drops a slider placement frame…"), `npx tsc -b`, eslint → PASS.
- [ ] **Step 5: Commit** `feat(bloem): Insights admin page` + seam rows.

### Task 4: Person panel (web)

**Files:** Create `apps/web/src/bloem/admin/PersonPanel.tsx`, `personPanelStore.ts` (`openPersonPanel(digest)`, `closePersonPanel()`, `usePersonPanel()`), `__tests__/PersonPanel.test.tsx`; mount the panel once in the three Bloem admin pages' parent (or each page) without touching upstream; make person names clickable buttons in `NowPlayingAdmin.tsx`, `PlayHistoryAdmin.tsx`, `InsightsAdmin.tsx`; gateway route entry; seams for the gateway file only.

**Interfaces:** Consumes Task 2's `getBloemActivityPerson`; key `['bloem','activity','person', digest]`; polls every 10 s while open (live part).

- [ ] **Step 1: Failing tests**: `test_person_panel_shows_totals_live_recent_devices_ips`, `test_clicking_person_in_now_playing_and_history_opens_panel`, `test_person_panel_for_unprofiled_account`, `test_person_panel_closes_with_escape_and_button`, `test_person_panel_404_message`.
- [ ] **Step 2–4:** as Task 3.
- [ ] **Step 5: Commit** `feat(bloem): person panel for admin activity` + seam rows.

### Task 5: Movie wording everywhere in a movie library (web)

**Files:** Create `apps/web/src/bloem/movieNoun.ts(x)` exporting `useSceneNoun(): { isMovies: boolean; one: string; other: string; One: string; Other: string }` (Lingui `t` strings; QueryClient guard as `ScenesNavLabel`), `__tests__/movieNoun.test.tsx`. Modify (one-line seams each, upstream file:line from the Phase 4 recon): `app/pages/CanonicalEntityDetail.tsx` (tab labels :502/:511, heading :1138, error :1144, header counts :664/:689, sub-studio count :1012/:1040, empty :1182), `app/pages/Search.tsx` (:44 kind label, :395 stats), `modules/search/components/SceneResultsList.tsx:45`, `modules/search/components/PerformerResultsList.tsx:79`, `components/SearchAutocomplete.tsx:34`, `modules/search/components/SearchEmptyState.tsx:98`, `components/RelatedSceneRecommendations.tsx:42-43`, `app/pages/CanonicalEntities.tsx:526`, `modules/homepage/components/HomepageFeed.tsx:179`, `app/pages/Favorites.tsx:74/:116/:518`; seams.

- [ ] **Step 1: Failing tests**: `test_noun_movies_in_movie_library`, `test_noun_scenes_elsewhere_and_without_query_client`, `test_noun_follows_library_switch`; per-surface: `test_performer_page_says_movies_in_movie_library`, `test_search_tabs_and_dropdown_say_movies`, `test_related_rail_says_related_movies`; existing upstream tests for those components still pass.
- [ ] **Step 2–4:** as Task 3.
- [ ] **Step 5: Commit** `feat(bloem): movie wording across a movie library` + seam rows.

### Task 6: VR library setting (web + gateway)

**Files:** Modify `apps/web/src/server/bloem/config.js` (`vrLibraryIds` from `BLOEM_VR_LIBRARY_IDS`, same parser), its tests; `apps/web/src/bloem/movieLibraries.ts` (config type gains `vrLibraryIds` defaulting to `[]` when absent; add `useVrLibraryIds()`, `isVrLibrary(ids, id)`); `apps/web/src/bloem/libraryNavItems.tsx` (`CubeTransparentIcon` for VR libraries); create `apps/web/src/bloem/vr/vrFormat.ts` (`vrFormatLabel(item): string` per Decisions) + `VrFormatChip.tsx`; a VR wrapper in `BloemScenesRoute.tsx` that renders upstream `CanonicalScenes` plus a format filter chip row (All/180°/360°/Fisheye, client-side over the loaded page — no server filter exists) when the resolved library is a VR library; the chip overlay on cards via a minimal seam in `components/CanonicalSceneCard.tsx` (render `<VrFormatChip scene={scene} />` next to the existing VR badge); seams.

- [ ] **Step 1: Failing tests**: `test_config_returns_vr_library_ids`, `test_old_gateway_without_vr_ids_is_fine`, `test_vr_tab_uses_vr_icon`, `test_vr_format_label_cases` (180 SBS → `180° · SBS`, 360 TB → `360° · TB`, `fisheye_200` mono → `Fisheye 200°`, rectilinear → ``), `test_vr_card_shows_format_chip`, `test_vr_format_filter_chips`.
- [ ] **Step 2–4:** as Task 3.
- [ ] **Step 5: Commit** `feat(bloem): VR library setting, icon and format chips` + seam rows.

### Task 7: Scan progress page (web)

**Files:** Create `apps/web/src/bloem/admin/ScanProgressAdmin.tsx`, `scanRate.ts` (`scanRate(samples): {bytesPerSecond, filesPerSecond}`, `scanEta(job, rate): number | null`), `__tests__/ScanProgressAdmin.test.tsx`, `__tests__/scanRate.test.ts`; Admin.tsx section `{ id: 'scan-progress', label: () => t\`Scan Progress\`, icon: … }` + lazy render; seams. Uses upstream `libraryScansQuery`/`listLibraryScans` for every library from `librariesQueryOptions()`; polls every 5 s while the section is open.

- [ ] **Step 1: Failing tests**: `test_scan_rate_from_samples` (two samples 10 s apart, +11.4 GB → 1.14 GB/s), `test_eta_only_when_verifying`, `test_scan_progress_lists_every_library_with_phase_files_tb_rate`, `test_counting_files_label_while_discovering`, `test_completed_and_cancelled_states`.
- [ ] **Step 2–4:** as Task 3.
- [ ] **Step 5: Commit** `feat(bloem): scan progress admin page` + seam rows.

### Task 8: Alert watchdog (infrastructure repo, runs on develop)

**Files:** Create `~/projects/infrastructure/velvet/velvet-watchdog.sh`, `velvet-watchdog_test.sh` (bash, fixture-driven: the script takes `--facts <json>` to skip ssh), `velvet-watchdog.cron` (develop user crontab line, every 10 min); modify `velvet/README.md`.

**Interfaces:** `velvet-watchdog.sh [--dry-run] [--facts FILE]`. Facts gathered over ssh (`root@ns18`, `pct exec 192`): latest scan per library (status, error, bytesHashed, updatedAt), CT192 `df` for `/srv/velvet` and `/`, `lvs` data% of `nvme-vg/nvme-thin`, ns18 `/proc/pressure/io` avg300, sidecar log failures in the last run. Problems per Spec/Decisions; state in `~/.local/state/velvet-watchdog/state.json`; sends through `~/.claude/projects/-home-jimcole-projects/scratch/notify-phone.sh "<lines>" "Velvet"` (one grouped message per run with new/reminder/recovered lines); never prints secrets.

- [ ] **Step 1: Failing tests** (`bash velvet-watchdog_test.sh`, fixtures in a temp dir): `test_healthy_sends_nothing`, `test_new_problem_sends_once`, `test_reminder_only_after_six_hours`, `test_recovery_sends_once`, `test_restart_cancel_is_not_an_alert` (latest scan cancelled + a newer queued/running scan, or scan queue will resume), `test_stalled_scan_after_60_minutes`, `test_disk_and_pool_thresholds`, `test_io_pressure_needs_three_checks`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4:** tests PASS; `--dry-run` against the live hosts prints the facts and "no problems" (or the real ones).
- [ ] **Step 5: Commit and push** (infrastructure repo) `velvet: alert watchdog (Pushover via develop)`; install the crontab line on develop in Task 9.

### Task 9: Build, deploy, verify, record

- [ ] **Step 1:** Land on `bloem` (fast-forward, push); `bloem/scripts/build-images.sh --save /tmp/bloem-velvet`; `bloem/scripts/smoke.sh <server> <web>`.
- [ ] **Step 2:** Set `BLOEM_VR_LIBRARY_IDS=765a6454-3917-4c43-801b-74efc24720ee` in CT192 `.env` (backup first) and pass it to velvet-web in `compose.override.bloem.yaml`; `deploy-images.sh --dry-run`, then real; promote the override; run the scan queue once.
- [ ] **Step 3: Live checks** (admin gateway token in the web container): insights for the last 7 days returns KPIs; person endpoint for Jim's digest; `/api/bloem/config` has `vrLibraryIds`; a movie-library performer page shows "Movies" (screenshot via a headless browser is optional); scan progress data for all three libraries.
- [ ] **Step 4:** Install the watchdog crontab line on develop; run it once with `--dry-run`, then once for real (expect no message when healthy).
- [ ] **Step 5: Record**: infrastructure `velvet/README.md` + `OPERATIONS.md`; fork `docs/bloem/README.md` (Phase 4 upstream-merge notes: the movie-noun seams list); push both repos.
