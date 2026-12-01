# Silo client API survey (2026-12-01)

What Silo's client apps (silo-apple, silo-android, silo-roku at their checked-out `main`) need from a server for
normal viewing, with evidence. Paths: A=`~/projects/silo/silo-apple/iosApp/iosApp`, D=`~/projects/silo/silo-android`,
Dn=`D/shared/src/commonMain/kotlin/org/siloserver/silo/network`, R=`~/projects/silo/silo-roku`,
S=`~/projects/silo/silo-server` (contract `S/contracts/api/v2/openapi.json`). Design:
`docs/superpowers/specs/2026-12-01-bloem-silo-client-api-design.md`.

## Summary
1. No native OAuth: Apple/Android/Roku sign in with `POST /api/v2/auth/login` (password) or device code
   (`/api/v2/auth/device/start` + `poll`); the approval page is the server's (`verification_uri_complete`).
2. Discovery gates: `GET /api/v2/system/setup` (`needs_setup:false`) and `GET /api/v2/system/info` (`api_major:2`).
3. Any `/api/v2/*` 404 whose body is Go's `404 page not found` flips Apple/Android into "server too old". Every 404 is
   problem+json.
4. Headers on every request: `Authorization: Bearer`, `X-Profile-Id` (Apple sends `""` before a profile is chosen:
   treat as none), `X-Profile-Token` for PIN profiles; `X-Silo-Client*`/`X-Silo-Device-*` informational.
5. Refresh `POST /api/v2/auth/refresh {refresh_token}` → `{access_token, refresh_token, expires_in}`, rotating.
6. Ids: `content_id` opaque string; `file_id`, library `id`, person `id` decimal strings of positive integers (file and
   library ≤ int32; person int64), JSON strings never numbers; `session_id` lowercase canonical UUID.
7. Home `GET /api/v2/home/sections` → `{sections:[{id, section_type, title, items:[card]}]}`; continue watching is
   `section_type: continue_watching` with `position_seconds`, `duration_seconds`, `progress_updated_at` on cards.
8. Browse and search: `GET /api/v2/catalog` (cursor paging) and `POST /api/v2/catalog/query` (Android with filters).
   Page answers carry `items, page{has_more, next_cursor?}, total, total_exact, window_cursor`.
9. Detail: `/catalog/items/{id}`, `/catalog/series/{id}/seasons`, `/catalog/series/{id}/seasons/{n}/episodes`,
   `/catalog/people/{id}`, `/watch/{id}` (versions/files, needed to play).
10. Playback protocol v3: `GET /playback/capabilities` → `POST /playback/start` (201) → `POST /playback/{sid}/progress`
    → `DELETE /playback/{sid}` (JSON body).
11. Simplest working delivery: `original_http`, `stream.protocol "http_progressive"`, `stream.url "/api/v2/stream/{sid}"`
    with Range. Apple (own FFmpeg player), Android (ExoPlayer), Roku (mp4/mkv) all play it.
12. Media auth: Apple and Android send the bearer header on same-origin media; Apple rejects any media query parameter
    other than `seek` when header auth was negotiated (`header_authenticated_media_v1` in `client_features`); Android
    and Roku get `?st=<signed>`.
13. Images are fetched anonymously by all clients: URLs absolute or root-relative (origin only), self-authorizing.
14. Favorites/watchlist `PUT|DELETE /api/v2/favorites|watchlist/{id}` and `POST|DELETE /api/v2/watched/{id}` → 204.
15. WebSockets optional.

## Prioritized routes

### P0 (app cannot function)
| Route | Apple | Android | Roku |
|---|---|---|---|
| `GET /api/v2/system/setup` | AuthService.swift:142, RestoredSessionValidator.swift:94-123 | ServerSetupViewModel.kt:136-153 | server.bs:10, signin.bs:52-56 |
| `GET /api/v2/system/info` | APIv2Probe.swift:35-73 (only legacy 404 blocks) | ApiV2Probe.kt:66-133 | hard gate integer `api_major`==2 (server.bs:72-90) |
| `POST /api/v2/auth/login` | APIv2Client.swift:1118-1130 (200) | AuthApi.kt:24-29 (200) | sign-in flow |
| `POST /api/v2/auth/refresh` | HTTPClient.swift:2121-2179, 2220 | AuthInterceptorImpl.kt:184, AuthApi.kt:31-36 | yes |
| `GET /api/v2/account/me` | RestoredSessionValidator.swift:97-99, APIv2Client.swift:130-144 | AuthApi.kt:116-117; before every playback start (SequencedPlayback.kt:200) | yes |
| `GET /api/v2/profiles` | APIv2Client.swift:362-367 (strict) | ProfileApi.kt:50-52 | yes |
| `POST /api/v2/profiles/{id}/verify-pin` (PIN profiles only) | APIv2Client.swift:380-384 | ProfileApi.kt:84-88 | auth/profiles.bs |
| `GET /api/v2/user/libraries` | APIv2Client.swift:147-163 | PersonalDataApi.kt:59, UserLibrariesV2.kt:9-24 | catalog/requests.bs:66 |
| `GET /api/v2/home/sections[?image_size=]` | APIv2Client.swift:799-820 | HomeSectionsV2Api.kt:41-44 | requests.bs:72 |
| `GET /api/v2/catalog` | APIv2Client.swift:512-561, SearchViewModel.swift:127-131 | CatalogV2Api.kt:29-82 | 6 call sites |
| `GET /api/v2/catalog/items/{id}` | APIv2Client.swift:878-917 | CatalogV2Api.kt:141-147 | catalog/detail.bs |
| `GET /api/v2/catalog/series/{id}/seasons` | APIv2Client.swift:962-985 | CatalogV2Api.kt:149-155 | yes |
| `GET /api/v2/catalog/series/{id}/seasons/{n}/episodes` | APIv2Client.swift:938-960 | CatalogV2Api.kt:157-163 | yes |
| `GET /api/v2/watch/{id}` | PlaybackSessionBridge.swift:813, ItemDetailViewModel.swift:583 | WatchDetailV2Api.kt:14-56 | 6 call sites |
| `GET /api/v2/playback/capabilities` | PlaybackSessionBridge.swift:206; APIv2PlaybackModels.swift:200-219 | PlaybackV2Api.kt:97-100; SequencedPlayback.kt:192-196 | worker.bs:306-310 |
| `POST /api/v2/playback/start` (201) | APIv2Client+Playback.swift:12-20 | PlaybackV2Api.kt:107-113 | session.bs:521 |
| `POST /api/v2/playback/{sid}/progress` (200) | APIv2Client+Playback.swift:55-66 | PlaybackV2Api.kt:137-145; SequencedPlayback.kt:389-397 | session.bs:702 |
| `DELETE /api/v2/playback/{sid}` JSON body (200) | APIv2Client+Playback.swift:73-86 | PlaybackV2Api.kt:148-164 (404 = stopped) | session.bs:1921 |
| `GET/HEAD /api/v2/stream/{sid}` (Range) or HLS `/api/v2/playback/transcode/{sid}/master.m3u8` + `/segment/{name}` | StreamRequest.swift:209-223 | URL must start `/api/v2/` or `http(s)://` (SequencedPlayback.kt:492-499) | media.bs:21-30 |
| artwork GETs (anonymous) | ArtworkURL.swift:5-24 | ArtworkUrls.kt:10-17 | catalog/art.bs:30-55 |
| `GET /api/v2/auth/providers` (Roku P0: non-200 → unavailable; reads `password_login` if present) | – | – | signin.bs:43-48 |

### P1 (feature degrades)
- `POST /api/v2/auth/device/start` (201), `/auth/device/poll` (200), `GET /auth/device/capability` (Roku/Apple TV).
- `POST /api/v2/auth/logout` (204).
- `GET /api/v2/library/{id}/sections` (library landing rows).
- `POST /api/v2/catalog/query` (Android with filter groups), `GET /api/v2/catalog/filters`.
- `GET /api/v2/catalog/people/{id}`, `catalog?source=person&person_id=`.
- `PUT|DELETE /api/v2/favorites/{id}`, `/watchlist/{id}` (204); `GET /api/v2/favorites/{id}` 200 `{item_id, added_at}` or
  404 problem with `type` ending `/not_found`; `GET /api/v2/favorites|watchlist` (Apple lists);
  `catalog?source=favorites|watchlist` (Android).
- `POST|DELETE /api/v2/watched/{id}` (204).
- `POST /api/v2/playback/{sid}/replan` (200), `POST /api/v2/sync/progress`.
- `PUT /api/v2/home/dismissals/{continue_watching|next_up}/{id}` (204), `GET /api/v2/home/sections/{id}/items`.
- Health: Apple `GET /api/v1/health` `{status}` (any HTTP answer = reachable); Android `GET /health`
  `{status, server_name?, server_id?}`.

### P2
`/theme/branding` (`server_name`), `/system/identity` (`server_id`), `/system/connections`, `/images/capabilities`
(404 = off), `/catalog/search/capabilities`, `/auth/signup` (false), `/onboarding/state`, settings, capabilities,
requests, subtitles, notifications, recommendations, calendar, collections, `/progress`, `/history`, downloads,
`POST /playback/route-events` → 202 `{event_id, outcome:"accepted"}`, playback control socket
(`GET /api/v2/playback/sessions/control/capabilities` → `{available:false, protocol:"", revision, state:"not_configured",
allowed:false}`), events socket (Android only, optional).

## Decoders
- Apple: `JSONDecoder` `.convertFromSnakeCase`, RFC 3339 dates (fractional or whole); unknown keys ignored; every
  non-optional field required; a present-but-unparseable Date throws even when optional (HTTPClient.swift:197-212).
- Android: kotlinx `ignoreUnknownKeys`, `isLenient`, `coerceInputValues`, `explicitNulls=false`; fields without
  defaults required (SiloHttpClientImpl.kt:17-23).
- Roku: dynamic JSON, checks specific fields.

## Wire shapes (`*` contract-required; A/D/R = which client fails without it)

### Discovery
- `GET /api/v2/system/info` → `{server_version*, api_major*: int, contract_digest*, links*: {openapi*, capabilities*,
  identity*}, request_origin?}`. A and D require `server_version, api_major, contract_digest, links.openapi,
  links.capabilities` (APIv2Models.swift:41-51, ApiV2Models.kt:21-32). R: integer `api_major == 2`; `request_origin`
  (`scheme://host[:port]`) optional, must match if present.
- `GET /api/v2/system/setup` → `{needs_setup*: bool, wizard_completed*}`; return `needs_setup:false`.
- Branding `{server_name*, login_subtitle*, storage_available*}`; identity `{server_id*}`; health `{status:"ok"}`.

### Sign-in
- `POST /api/v2/auth/login {username, password, provider?}` → 200 `{access_token*, refresh_token*, expires_in*: int,
  user*: Account}`. Account `{id*: string, username*, email*, role*: "admin"|"user", permissions*: [string],
  download_allowed*: bool, impersonation?}`. A requires all six plus non-empty tokens and `user.id`
  (APIv2Models.swift:77-86, APIv2Client.swift:1127-1128); D requires `id` (JSON string), `username, email, role`.
- `POST /api/v2/auth/refresh {refresh_token}` → 200 `{access_token, refresh_token, expires_in}` (A and D require all).
- `POST /api/v2/auth/logout` bearer only (no `X-Profile-Id` from Apple) → 204.
- `POST /api/v2/auth/device/start {device_name?, device_platform?, client_purpose?, temporary?}` → **201**
  `{device_code, user_code, match_code, verification_uri, verification_uri_complete, expires_at: RFC3339, expires_in,
  interval, device_name, device_platform, client_purpose, temporary}` (A requires all: APIv2AuthModels.swift:56-75).
- `POST /api/v2/auth/device/poll {device_code}` → 200 `{status: pending|approved|denied|expired|consumed,
  poll_after: int, profile_id: string, profile_token: string, temporary: bool, tokens?: TokenPair,
  session_expires_at?}`; A and D require `status, poll_after, profile_id, profile_token, temporary` on every poll
  (`""` when n/a); `tokens` only on approved (APIv2AuthModels.swift:10-35, AuthWireV2.kt:43-56).
- `GET /api/v2/auth/device/capability` → `{revision, state:"available", remote_playback_handoff: bool,
  protocol_versions:[int], allowed?}` (Roku reads `state`).
- `GET /api/v2/auth/providers` → `{items:[{id, display_name, mode, default}], page?}`; Roku reads `password_login`.
- `GET /api/v2/profiles` → `{items*: [Profile], avatar_upload_enabled*, page?}`. A requires every Profile field:
  `id, name, avatar, avatar_source, has_pin, is_child, is_primary, max_content_rating, quality_preference, language,
  preferred_metadata_language, subtitle_language, subtitle_mode, auto_skip_intro, auto_skip_credits, auto_skip_recap,
  auto_play_next_preview, show_forced_subtitles, library_restrictions_enabled, allowed_library_ids: [string],
  max_playback_quality, created_at: Date, updated_at: Date` (`avatar_url` optional); strings `""` not null; unique ids;
  `page.has_more` never true (APIv2Models.swift:208-233). D requires `id, name, created_at, updated_at`.
- `POST /api/v2/profiles/{id}/verify-pin {pin}` → 200 `{valid, profile_token?, expires_at?}` (wrong PIN = 200 false).

### Home, libraries, cards
- `GET /api/v2/user/libraries` → `{items: [{id:"7", name, type, sort_order:int, poster_url?}], page?}`; A and D require
  `id, name, type, sort_order`; `id` decimal positive-integer string. Types both accept: `movies`, `series`.
- `GET /api/v2/home/sections` (and `/library/{id}/sections`) → `{sections:[Section]}`; Section `{id*, section_type*,
  title*, featured*, item_limit*, total_count*, is_custom*, customized*, items*: [CatalogItem]}`; A requires
  `id, section_type, title` (ids non-empty, unique); D requires those plus `items` array. Special `section_type`s:
  `continue_watching`, `in_progress`, `next_up`, `recently_added` (Roku: landscape cards with progress for
  continue/next_up). Apple drops cards whose `type` is not movie/series/episode/audiobook.
- CatalogItem: required `content_id, type, title` (A, D, R). Optional: `year:int, poster_url, poster_thumbhash,
  backdrop_url, backdrop_thumbhash, logo_url, overview, runtime:int (minutes), genres, content_rating, rating_imdb,
  added_at, series_id, series_title, season_number, episode_number`; continue cards `position_seconds,
  duration_seconds, progress_updated_at` (echoed on dismissal); `user_state: {played*, is_favorite*, in_watchlist*}`
  (A requires all three if present).
- `GET /api/v2/catalog` query: Apple always `source` (default `query`), `limit` (1-100), `match` (`all|any`); optional
  `library_id, type (movie|series), q, name_prefix, sort (field or -field: title, added_at, year, rating_imdb, runtime,
  resolution), groups (JSON), image_size, cursor, person_id, collection_id`. Android also `skip_total=false`; its
  `POST /catalog/query` body: `source, library_id, type, q, match, groups, sort, order, limit, skip_total, cursor`
  (`image_size` in the query). Sources: `query, person, history, favorites, watchlist, library_collection,
  user_collection`.
- Catalog page: `{items*, page: {has_more*, next_cursor?}, total*: int, total_exact*: bool, window_cursor*: string,
  effective_sort?}`; A and D require `page`; `has_more` true ⇒ non-empty, never-repeating `next_cursor`; false ⇒
  absent/empty (APIv2Client.swift:551-559, CatalogV2Api.kt:207-212).
- Search = `GET /api/v2/catalog?source=query&q=…`.
- Apple lists: `GET /api/v2/favorites|watchlist?limit=&image_size=&cursor=` → `{items, page}` (both required).

### Detail
- `GET /api/v2/catalog/items/{id}`: response `content_id` must equal the requested id (A). A requires `content_id, type,
  title, status, genres:[string], keywords:[string], cast:[CastCredit], crew:[CrewCredit], versions:[FileVersion],
  subtitles:[SubtitleInfo]`; D requires `content_id, type, title, cast, crew, versions, subtitles`.
  CastCredit: A requires `name, character (string), order:int`; optional `person_id, photo_url, photo_thumbhash`.
  CrewCredit: A requires `name, job`. FileVersion (catalog): A requires `file_id (decimal), resolution, codec_video,
  codec_audio, container, file_size:int, duration:int, bitrate:int, hdr:bool, added_at:RFC3339`; D requires
  `file_id` (≤ int32). Omit track arrays. SubtitleInfo: A requires `source, language, forced, hearing_impaired`.
  Optional: `user_data` (WatchRollup: A requires `played, watched_count, unplayed_count, in_progress_count` ints;
  optional `position_seconds, duration_seconds, last_file_id`), `user_state`, `series_id, season_number,
  episode_number, season_count, poster_url, backdrop_url, logo_url, overview, runtime, year`; markers `intro/credits`
  `{start, end}` here.
- Seasons `GET /api/v2/catalog/series/{series_id}/seasons` → `{items:[Season], page?}`; A requires `content_id,
  season_number:int, episode_count:int, title`; D `content_id, season_number`; never `has_more:true`.
- Episodes `GET …/seasons/{n}/episodes` → `{items:[Episode]}`; A requires `content_id, season_number, episode_number,
  runtime:int (non-null), title`; D `content_id, season_number, episode_number`; optional `still_url, overview,
  air_date, user_data, files:[{file_id*, file_size*:int, hdr*:bool, resolution?}]`.
- Person `GET /api/v2/catalog/people/{id}` → `{id*, name*, bio?, birth_date?, death_date?, birthplace?, photo_url?,
  photo_thumbhash?}`; `id` must equal request; D requires decimal int64 `id`. Filmography:
  `catalog?source=person&person_id={id}&sort=-year`.
- Watch `GET /api/v2/watch/{id}` → `{content_id*, type*, title*, versions*: [WatchFileVersion], subtitles*:
  [WatchSubtitle], user_data?, intro?, credits?, series_id?, season_number?, episode_number?, year?,
  marker_segments:[{kind,start_seconds,end_seconds}]}`; D requires `content_id ==` request and each version
  `file_id` (decimal) + numeric `duration_seconds ≥ 0`; A WatchFileVersion requires `added_at (Date), bitrate,
  codec_audio, codec_video, container, duration_seconds (integer), file_id, file_size, hdr, resolution`.

### Images
`*_url` absolute or root-relative signed paths; clients prepend the API origin only, add no auth. `image_size`
(`small|medium|large|original`) may be ignored. Thumbhash optional.

### Playback
- `GET /api/v2/playback/capabilities` → `{installation_id (non-empty), revision*, state*:"available", allowed*:true,
  protocol_versions*:[3], features*:[…], deliveries*:[…]}`; `features` must contain `playback_plan_v3,
  neutral_playback_v3_contract_v1, header_authenticated_media_v1, sequenced_progress_v1`.
- `POST /api/v2/playback/start` request (lenient): `installation_id, protocol_version:3, client_features, file_id:"123",
  profile_id, playback_attempt_id (UUID, idempotency), quality_preference, subtitle_fidelity_preference,
  progress_persistence?, start_position? (absent = server decides resume), audio/subtitle track ids/indices, metered,
  bandwidth hints, client_capabilities, client_playback_context, allow_alternate_versions`.
- Response **201** `{protocol_version:3, server_features:[…], outcome:"playable", session_id:"<lowercase uuid>",
  playback_plan:{…}, terminal?}`; A: `server_features` ∋ `playback_plan_v3`; D: ∋ `playback_plan_v3` and
  `neutral_playback_v3_contract_v1`, top-level `session_id` required; R: `session_id` + object `playback_plan`.
- PlaybackPlan (★ Apple-required): `protocol_version:3★, plan_id★, plan_attempt_key★ (non-blank), session_id,
  delivery★ ("original_http"), decision_reason★, subtitle_fidelity_policy★, requested_media_file_id★,
  effective_media_file_id★ (decimal ≤ int32), stream★ {url★ "/api/v2/stream/<sid>", protocol★ "http_progressive",
  container ("mp4"/"mkv"), mime_type?, headers★ {}, header_refresh★ "none"}, timeline★ {source_start_seconds:0,
  stream_origin_seconds:0, player_start_seconds:<resume>, timeline_offset_seconds:0, can_seek_anywhere:true,
  seek_restoration:"player_position"}, selected_tracks★ {}, effective_recipe★ {}, claims★ {video:{hdr10, hdr10_plus,
  hlg, dolby_vision}, audio:{passthrough, atmos_preserved}, subtitles:{ass_styling_preserved, bitmap_overlay,
  bitmap_sidecar}} (all bools), subtitle★ {mode:"off", inventory:[]}, transformations★ [], applied_quirks★ [],
  runtime_corrections★ [] (non-empty rejected by Apple), degradation_warnings★ [], available_qualities★ [],
  source★ {media_file_id★, hdr10_plus:false★, dv_enhancement_layer:""★, duration_seconds?, container?,
  video_codec?, audio_codec?, width?, height?}`.
- Progress `POST /api/v2/playback/{sid}/progress {installation_id, sequence (int64, increasing), position (seconds),
  is_paused}` → 200 `{outcome: applied|replayed|stale_sample, accepted:{sequence, position, is_paused}}` (D requires
  `accepted`, `accepted.sequence ≥ sent`, same position/paused when equal).
- Stop `DELETE /api/v2/playback/{sid} {installation_id, stop_id, sequence?, position?, is_paused?}` → 200
  `{outcome:"stopped", stop_id, accepted?, history_id?}` (`replayed` for repeats).
- Media `GET|HEAD /api/v2/stream/{sid}`: Range/206, `Accept-Ranges`, `ETag`; 410 after the session ended. Auth: bearer
  header (Apple, Android same-origin), `?st=` signed when the client lacks `header_authenticated_media_v1`.
  Apple: only `/api/v2/stream/{sid}` exactly or `/api/v2/playback/transcode/{sid}/master.m3u8` with children
  `…/{sid}/segment/{name}`; only query parameter `seek`. Containers: Apple nearly all; Android
  mp4/m4v/mov/webm/mkv/avi/ts/m2ts; Roku hls or progressive mp4/mkv.

### Favorites, watched, progress
- `GET /api/v2/favorites/{id}` → 200 `{item_id, added_at}` (A: `item_id == id`) or 404 problem (`type` ends
  `/not_found`, `detail` present).
- `POST /api/v2/sync/progress {items:[{media_item_id, position_ms, duration_ms, force_overwrite, updated_at?}]}` → 200
  `{items:[{index, media_item_id, status, failure?}], summary:{total, succeeded, failed}}`.
- `GET /api/v2/progress` → `{items:[{media_item_id, position_seconds, duration_seconds, completed, updated_at}], page}`.

### Errors
RFC 9457 `application/problem+json` `{type, title, status, detail, instance?, errors?}`; Apple needs `type, title,
status, detail`; Android takes the last segment of `type`. Codes: `invalid_cursor`, `not_found`,
`client_upgrade_required` (only with 410), `profile_verification_required` (403).

## Gotchas
1. Never `404 page not found` text on `/api/v2`.
2. Exact statuses: login/refresh/poll 200; device start, signup, playback start 201; progress/stop/replan 200;
   route-events 202; favorites/watchlist/watched/dismissal/logout 204.
3. Ids are JSON strings; file/library/person ids canonical decimals (no leading zeros, > 0, file/library ≤ int32).
4. `session_id` lowercase canonical UUID.
5. Apple media URL rules (above).
6. Integers as JSON integers (`duration_seconds` on watch versions, `runtime`, `file_size`, `bitrate`, `order`,
   `sort_order`, `season_number`).
7. Dates RFC 3339 UTC; malformed (even `""`) fails Apple: omit or null instead.
8. Ids round-trip unchanged on items, watch, people.
9. Strict Apple decoders: Account `permissions`, `download_allowed`; Profile all 23 fields; detail `keywords, genres,
   status`; catalog page `page, total, total_exact, window_cursor`; qualities `bitrate_kbps`; source `hdr10_plus,
   dv_enhancement_layer`.
10. `X-Profile-Id: ""` = none.
11. Login/device/setup are never retried after 401; 401 on login = bad credentials.
12. Refresh must rotate; a rejected refresh signs the user out.
13. Stop is DELETE with a JSON body.
14. Capability features are hard gates (Apple: the four; Android: `sequenced_progress_v1`, and
    `neutral_playback_v3_contract_v1` in the decision's `server_features`).
15. Cursors never repeat; no `next_cursor` when `has_more` false; hierarchy reads unpaged.
16. Images anonymous.
17. Be lenient about unknown query parameters (`skip_total`, `match`, `image_size`, `include_artwork`,
    `skip_technical`, `library_id`, `cursor`…).
18. The device-code approval page is the server's.
