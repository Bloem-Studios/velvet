# Velvet for Silo's client apps (Silo client API) — design

Jim, 2026-12-01: "I'm going to want to make it Silo client compatible so you might as well build that now."
Chosen: Velvet's libraries look like `silo-plugin-adult` maps them (movie libraries are movies; in scene
libraries a studio is a series and its scenes are episodes; performers are people). Which web UI Velvet uses
(Silo's own web client against this API, or Velvet's restyled web) is decided later, side by side.

Sources: client survey of silo-apple, silo-android, silo-roku and Silo's `contracts/api/v2/openapi.json`
(≈20 P0 routes, strict Apple/Android decoders); Velvet survey of the gateway, Core auth and Core APIs.

## Shape

The Silo-shaped `/api/v2` façade already in Velvet's Node gateway (`apps/web/src/server/bloem/silo/`, built for
the Bloem Admin apps) grows the client routes. Everything stays in the gateway: no Core (Go) change.

### Who the app is

Silo's native apps never use OAuth: they sign in with **username + password** (`POST /api/v2/auth/login`) or a
**device code** (tvOS/Android TV/Roku: `/auth/device/start` + `/poll`, approved on a web page). Velvet users have
no Velvet password (Authentik signs them in), so:

- **App passwords.** The password is a Velvet *device credential* — the per-user credential Velvet's Jellyfin and
  DeoVR support already use (`username:code`, made in Velvet's web settings, shown once). Core turns the protocol
  service token + `Velvet-Device-Credential` into a `user_device` principal that "reads the catalog, plays, and
  keeps its owner's user data": per-user resume, favorites, history and client policy are the owner's.
- **Device code.** `verification_uri` is `https://<velvet>/activate`: a page behind Velvet's normal web sign-in
  (Authentik) where the user enters the code; approving creates a device credential for that app with the
  user's session and hands the façade tokens to the polling device.
- The façade issues its own opaque tokens (Valkey, hashed; 1 h access, 30 d rotating refresh, the device
  credential sealed with AES-GCM). Every Core call for the user carries the credential; the gateway service
  token is used only for admin routes and anonymous images.
- One profile per account (`id "1"`, no PIN), with every field Apple decodes.
- The admin apps keep their Authentik OAuth sign-in; `auth/providers` lists both.

### What the app sees

| Silo | Velvet |
|---|---|
| library `type: movies` | Softcore, Hardcore (`BLOEM_MOVIE_LIBRARY_IDS`) |
| library `type: series` | Scenes, VR |
| movie `movie-<sceneId>` | a scene of a movie library |
| series `series-<studioId>` | a studio of a scene library (top studios; subsidiaries roll up) |
| season `season-<studioId>-<year>` | that studio's scenes released in one year (newest season first; "Unknown" = 0) |
| episode `episode-<sceneId>` | a scene; `episode_number` = order of release within the season |
| person `"<n>"` | a performer (decimal id mapped in Valkey) |
| file `"<n>"` | a rendition (decimal id ≤ int32 mapped in Valkey) |
| library `"1".."4"` | Velvet libraries in a fixed order |

Seasons by year keep episode lists short (a single synthetic season, as the plugin, would put a thousand
Brazzers scenes in one unpaged list). Cards: title, poster (cover), backdrop, year, runtime, studio, overview,
progress; detail: cast (performers with portraits), genres = tags, versions (renditions).

### Playback

- `GET /api/v2/playback/capabilities` advertises protocol v3 with the four features the apps require.
- `POST /api/v2/playback/start` asks Core for a playback plan as the user (so Velvet's Now Playing, history and
  client policy see it), then answers an **`original_http`** plan: `stream.url = /api/v2/stream/<session>`,
  `http_progressive`, which the façade serves from Core's rendition media with Range. Every Silo client plays
  the original file this way (Apple's own FFmpeg player plays almost anything; Android mp4/mkv/webm/…; Roku
  mp4/mkv). Clients that do not send `header_authenticated_media_v1` get a signed `?st=` URL; the bearer header
  is accepted too.
- Progress and stop write Velvet's resume position (`clearGeneration` handled) and Velvet's playback activity;
  near the end the scene counts as watched.
- HLS (Velvet's transcodes, 2026-12-02): a file the client's playback context says it cannot play (container or
  codecs), or whose original the policy refuses, plays from Core's HLS package (`server_remux_hls` /
  `server_transcode_hls`, `/api/v2/playback/transcode/{sid}/master.m3u8` + `/segment/{name}`); a failed original is
  replanned onto HLS. Details in `docs/bloem/silo-client-velvet-notes.md`.

### Wire rules

Every rule the client survey found: problem+json errors (never Go's `404 page not found`), exact 200/201/202/204
statuses, ids as strings (file/library/person ids canonical decimals), lowercase UUID session ids, RFC 3339 UTC
dates with milliseconds, integers as JSON integers, `page` on every catalog answer, cursors that never repeat,
unpaged hierarchy reads, anonymous self-signed image URLs, lenient about unknown query parameters and body
members, `X-Profile-Id: ""` treated as none.

## Order of work (each deployed and checked)

1. Discovery, sign-in (app password, device code + `/activate`), account, profile, libraries.
2. Home sections, catalog browse/search/query, item/series/season/episode/person detail, watch detail, images,
   favorites, watched.
3. Playback v3 (original_http), progress, stop, resume and history.
4. Checks with the real Silo Android app (emulator) and contract tests pinned to the apps' decoders; then HLS
   transcodes, `/library/{id}/sections`, and the Silo web client trial.
