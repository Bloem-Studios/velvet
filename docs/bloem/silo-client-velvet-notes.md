# Velvet facts for the Silo client façade (2026-12-01)

Survey of the gateway, Core auth and Core APIs for `docs/superpowers/specs/2026-12-01-bloem-silo-client-api-design.md`.
Paths under `apps/web/src/server/` (gateway) and `apps/server/internal/` (Core).

## Existing façade (`apps/web/src/server/bloem/silo/`)
- `router.js` (mount, `/api/v1/health` for app clients only, catch-all 404), `authRoutes.js` (Authentik OAuth/PKCE for
  the Bloem Admin apps, admin-only: `hasVelvetAdministratorClaim` at :412 and refresh :471; `requireSiloAdmin` only
  checks the token because "every façade token is an admin"), `tokenStore.js` (opaque tokens in Valkey, hashed keys
  `bloem:silo:`; family `{identity, authentikRefreshTokenSealed, revoked}`; `pickIdentity` keeps subject, issuer,
  accountDigest, displayName, email, username), `core.js` (service-token Core client:
  `Authorization: Bearer <VELVET_SERVER_GATEWAY_TOKEN>`, `Velvet-API-Version: v1`, 10 s, `redirect:'error'`),
  `posters.js` (HMAC-signed anonymous cover links `/api/bloem/silo/poster/<payload>.<sig>`, expiry rounded to 10 min),
  `sessions.js`/`history.js` (admin play log), `wire.js`, `identity.js` (`velvetAccountDigest`), `crypto.js`.
- Mounted at `server.js:378-403`, before the native API proxy (:412) and the browser gateway (:1004). Off unless
  `BLOEM_SILO_TOKEN_KEY`, `BLOEM_SILO_POSTER_KEY`, `BLOEM_SILO_SERVER_ID`, OIDC and `PUBLIC_URL` are set.

## Acting as a user toward Core
Core resolves the principal only from `Authorization` (`authorization.go:158-186`): bootstrap device token, other
device tokens (e.g. `protocol-service`), or an OIDC access token. No principal header, no token exchange.

**Device credential (use this).** Protocol service token (`VELVET_PROTOCOL_SERVICE_TOKEN`, subject
`protocol-service`) + `Velvet-Device-Credential: base64(username:code)` + `Velvet-Device-Protocol` +
`Velvet-Device-Source` → a `user_device` principal that "is its owner" (`device_credentials.go:88-137`;
`principalIdentity` maps it to the owner's `oidc_user`, `authorization.go:77-83`). It is allowed exactly
`CommandReadCatalog` (catalog, playback, the owner's user data: resume, favorites, history, continue — all
catalog reads) and downloads when policy allows (`authorization.go:208-220`). Header helper:
`core-device-credentials.js:79-91` (also sets `Velvet-Device-Class: protocol`). Used by the Jellyfin adapter
(`velvet-playback-client.js:54-57`, `jellyfin-routes.js:170`). Constraints: created with
`POST /api/v1/account/device-credentials` by an OIDC-user principal (`device_credentials.go:213-230`); the code is
shown once; per-account limit (409 `device_credential_limit`); it stops working if the owner has not signed in to
the web (OIDC) for 30 days (`devicecredential/service.go:48-50,378-389`); always role `[user]`.

`Velvet-Acting-Account` with a service token does **not** give per-user data (only scene-open counting).

Two digests: `PrincipalIdentityDigest` = hex SHA-256 `"oidc_user\0"+iss+"\0"+sub` (playback ownership, play log;
the façade's `velvetAccountDigest`); `principalAccount` = SHA-256 `"oidc\0"+iss+"\0"+sub` (`Velvet-Account`
header, `expectedAccount`).

## Core endpoints
- Libraries `GET /api/v1/libraries` → `{items:[{id,name,createdAt,updatedAt}], nextCursor}` (no per-user filter).
  Movie libraries: web env `BLOEM_MOVIE_LIBRARY_IDS`; VR: `BLOEM_VR_LIBRARY_IDS` (`bloem/config.js:24-47`).
- Scenes `GET /api/v1/libraries/{id}/scenes`: `q` (title), `search` (Bloem: every word in title/performer/studio/tag;
  `sort=relevance` offset-only), `sort created_at|updated_at|title|duration|release_date|relevance`, `direction`,
  repeated `performerId`/`studioId`/`tagId` (AND), `anyTagId`, `exclude*Id` (≤50, scenes ≤200), `category`,
  `video=vr|flat`, `ids=` (≤50), `cursor`+`limit` (≤200) or Bloem `offset`+`snapshot`. Answer
  `{items, total, targets, nextCursor, snapshot?}`; item: `id, libraryId, title, description, releaseDate,
  performers[], studios[], tags[] ({id,name}), durationMs, width, height, cardRendition, isVr, interactive,
  artworkState, artworkUrl, …`.
- Scene `GET /api/v1/scenes/{id}` → `library, title, description, releaseDate, studioCode, director, urls,
  editions[] (presentations → renditions with seek assets), artworkState, artworkUrl, numericId, credits[]`;
  relationships `GET /api/v1/scenes/{id}/relationships/{kind}`; summaries `/api/v1/scenes/summaries`.
- Entities `GET /libraries/{id}/entity-directory?kind=performer|studio|tag` (`parent=top|subsidiary` for studios,
  `sort=name|created_at|sceneCount|…`, `limit` ≤500 + `cursor`, `q`), `/entity-directory/summary` →
  `{id,name,sceneCount,artworkUrl,markUrl}`; detail `GET /libraries/{lib}/entities/{id}` → `{entity, parent,
  children[≤200], scenes[≤200], …}`. Studio `parentId`; the `studioId` filter is exact (no roll-up of children).
- Artwork `GET /libraries/{lib}/artwork/{scene|performer|studio|…}/{id}/{cover|portrait|logo|mark|backdrop}` →
  JSON `{status, url}`; bytes at `url` = `/libraries/{lib}/generated-assets/{asset}/content`. Bearer only;
  `readImages` (denied when policy `imagesAllowed=false`).
- Playback `POST /api/v1/scenes/{id}/playback-plans` (request `capabilities` required; optional `renditionId`,
  `startPositionMs`, …) → `{sessionId, masterManifestUrl, intent, rendition, presentation, streamPlan, …}`; the
  owner is the caller; the Bloem play log starts here. Sessions: `GET|HEAD …/playback-sessions/{id}/master.m3u8`,
  `…/resources/{rid}` (Range), `DELETE …/{id}`, `POST …/activity`. All need the owner's bearer. Native players
  cannot add headers → the façade proxies behind its own signed URLs (precedent: Jellyfin
  `jellyfin-routes.js:140-158,1270-1383`, `velvet-playback-client.js`).
- Original file `GET /api/v1/scenes/{id}/renditions/{rid}/media` (Range; needs policy `originalMediaAllowed`).
- Resume `GET|PUT|DELETE /api/v1/libraries/{lib}/scenes/{id}/resume` (`{positionMs, durationMs}`); PUT/DELETE need
  `?clearGeneration=` (428 otherwise; read from `GET /api/v1/user-data` or a `Velvet-Clear-Generations` header).
  503 `user_data_unavailable` without the user-data plugin.
- Continue `GET /api/v1/continue` or `/libraries/{lib}/continue` → `{items:[{positionMs,durationMs,updatedAt,scene}]}`.
- Favorites `PUT|DELETE /libraries/{lib}/scenes/{id}/favorite` (clearGeneration), lists `GET /api/v1/favorites`,
  `/libraries/{lib}/favorites`; entity favorites `/api/v1/favorites/{performers|studios|tags}[/{id}]`.
- History `GET /api/v1/history` (newest 100), `PUT /api/v1/history/{sceneId}` (clearGeneration).
- Markers `GET /api/v1/scenes/{id}/markers` → `{items:[{id,title,startMs,endMs,…}]}`.
- Client policy `GET /api/v1/client-policy`; device class header `Velvet-Device-Class` (`web|ios|android|macos|tv|xr|
  protocol`).
- Content category and blocked entities are web settings (`GET /api/v1/user-settings/visual`), applied by the client
  as `category=` / `exclude*Id=`; Core does not apply them.

## Catalog as built (step 2: `catalog.js`, `catalogData.js`, `catalogBrowse.js`, `catalogCards.js`)
- **Routes**: `GET /api/v2/home/sections`, `…/home/sections/{id}/items`, `…/library/{id}/sections[/{sid}/items]`,
  `PUT|DELETE …/home/dismissals/{kind}/{id}`, `GET /api/v2/catalog`, `POST …/catalog/query`, `GET …/catalog/filters`,
  `…/catalog/items/{id}`, `…/catalog/series/{id}/seasons[/{n}[/episodes]]`, `…/catalog/people/{id}`, `…/watch/{id}`,
  `GET|PUT|DELETE …/favorites/{id}`, `GET …/favorites`, the watchlist equivalents, `POST|DELETE …/watched/{id}`;
  card artwork `GET /api/bloem/silo/image/<payload>.<sig>` (posters.js, service token, scene cover/backdrop with cover
  fallback, performer portrait, studio logo/mark; same key, lifetime and 10-minute rounding as posters).
- **Core reads as the user**: libraries, `user-settings/visual` (content category + blocked entities → `category=`,
  `exclude*Id=` capped at Core's 200/50), scene lists (`offset`+`snapshot` windows, `search`+`sort=relevance`,
  `studioId`/`performerId`), `scenes/summaries` (cards by id across libraries), `scenes/{id}`, `entities/{id}`,
  entity-directory `kind=studio` (whole tree, cached 10 min per library; subsidiaries roll up to their top studio),
  favorites, `favorites/studios`, history, continue, resume, `user-data` (clear generations; 409 → reread, retry once).
- **Caches** (in memory): libraries and visual settings 60 s, personal state (favorites, studio favorites, history,
  continue) 30 s and dropped on the façade's own writes, a series' scenes 2 min.
- **Series**: one Core scene query per studio of the tree (the filter is exact), at most 5000 scenes per series.
- **File ids**: versions in item and watch detail take their file id from `fileIndex.js` (`fileIdFor`), which records
  the rendition's scene and library for playback start.
- **Not applied / not mapped**: the content category on continue, favorites and history (Core lists them unfiltered;
  blocked entities are dropped by the façade); Velvet's VR filter; Silo filter groups (accepted, ignored); watchlist
  (no-op, empty); markers (content markers are not intro/credits: `marker_segments: []`); subtitles (`[]`);
  unwatching cannot remove a history entry, so the façade stores per account the time a scene was marked unwatched
  (Valkey `bloem:silo:unwatched:<hash>`) and ignores older viewings.

## Playback as built (step 3, `playback.js`, `playbackPlan.js`, `playbackCore.js`)
- **Route per start**: the original file (`original_http`, `/api/v2/stream/{sid}`) when the client's
  `client_playback_context.deliveries.original_http` lists the file's container, video and audio codec (or the client
  sends no context); otherwise, when its `hls` delivery is on, Core's HLS package: a Core playback plan with
  HLS-only capabilities (`containers: ['hls']`, so never direct; H.264 first, the client's HLS codecs, AAC,
  `allowRemux`/`allowTranscode`). Core's intent names the plan: `server_remux_hls` or `server_transcode_hls`
  (with `video_to_h264` / `audio_to_aac` transformations when a stream is re-encoded). A policy refusal of the
  original (403) also takes HLS. No HLS route from Core → the original.
- **HLS media**: `GET|HEAD /api/v2/playback/transcode/{sid}/master.m3u8` and `…/segment/{name}` proxy Core's
  `/api/v1/playback-sessions/{core}/master.m3u8` and `…/resources/{id}` as the owner; playlists (by content type)
  have every `/api/v1/playback-sessions/{core}/resources/{id}` rewritten to the segment route, with `?st=` for
  clients without `header_authenticated_media_v1` (Apple accepts only bare URLs there).
- **Timeline**: Core's playlist is on scene time from 0 (gap segments before a later start), so
  `player_start_seconds` is the resume position as for originals.
- **Replan**: a failed original → a new HLS package from the failure position (the direct Core session is
  revoked, Now Playing follows the new one); a failed package (e.g. Core's `playback_restart_required`) → a new
  package, at most twice; a seek before a transcode's start → a new package from there; otherwise the same plan.
