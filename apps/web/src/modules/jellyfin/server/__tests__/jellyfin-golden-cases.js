// The golden cases: every route jellyfin-routes.js serves except `/_stats` and root-level
// dispatch, in the order they run. See ../../__fixtures__/golden/README.md.
//
// `player` cases act as a signed-in media player (a Core device credential, so Core calls carry
// the owner's credential headers); `development` cases run with authentication disabled, the
// only way the Node adapter serves originals and Sync jobs today.

import crypto from 'node:crypto';

import {
  GOLDEN_PLAYER,
  GOLDEN_PLAYLIST_ID,
  GOLDEN_UNKNOWN_SCENE_ID,
  loadGoldenDataset,
} from './jellyfin-golden-harness.js';

const LIBRARY = '11111111-1111-4111-8111-111111111111';
const SCENE = '22222222-2222-4222-8222-222222222222';
const SECOND_SCENE = '22222222-2222-4222-8222-222222222223';
const PERFORMER = '33333333-3333-4333-8333-333333333333';
const STUDIO = '44444444-4444-4444-8444-444444444444';
const TAG = '55555555-5555-4555-8555-555555555555';
const USER = GOLDEN_PLAYER.userId;
const { playback: PLAYBACK } = loadGoldenDataset();
// Core's ETag for the HLS segment the manifests point at (core-dataset.json mediaRule).
const SEGMENT_ETAG = `"${crypto
  .createHash('sha256')
  .update(Buffer.from(PLAYBACK.segmentBytesBase64, 'base64'))
  .digest('hex')}"`;

// Why a case records broken behaviour on purpose; the plugin is expected to differ there.
const NO_OP_USER_DATA =
  'User data reaches a no-op store: the adapter reads favorites, resume and played state from the gateway user-data provider, and none is registered since user data moved to Core (design, Problem 2). Nothing is read or kept.';
// For writes the answer itself is right: it is the success answer a fixed plugin gives too.
const NO_OP_USER_DATA_WRITE =
  'Only the persisted state is wrong: the answer is the success answer a fixed plugin also gives, but the write reaches a no-op gateway user-data store since user data moved to Core (design, Problem 2), so nothing is kept and later reads (resume, favorites, played state) do not see it.';
const NO_OP_GATEWAY_STORES =
  'Reads the gateway userDataStore/playbackStore, which fall back to no-op stores since user data moved to Core (storage-boundary.js; design, Problem 2).';

const PLAYER_HEADERS = { Accept: 'application/json', 'X-Emby-Token': GOLDEN_PLAYER.token };
const ANONYMOUS_HEADERS = { Accept: 'application/json' };

const get = (path, headers = PLAYER_HEADERS) => ({ method: 'GET', path, headers });
const head = (path, headers = PLAYER_HEADERS) => ({ method: 'HEAD', path, headers });
const del = (path, headers = PLAYER_HEADERS) => ({ method: 'DELETE', path, headers });
const post = (path, body, headers = PLAYER_HEADERS) => ({ method: 'POST', path, headers, body });

const profile = (name, cases) => cases.map((item) => ({ profile: name, ...item }));

const deviceProfile = (directPlay, transcoding = []) => ({
  DeviceProfile: { DirectPlayProfiles: directPlay, TranscodingProfiles: transcoding },
});
const HLS_TRANSCODING = [
  { Container: 'mp4', VideoCodec: 'h264', AudioCodec: 'aac', Protocol: 'hls' },
];

// Intended differences (README, "Intended differences"): what the plugin answers instead of
// the recorded Node answer, for exactly the fields listed.
const REWRITTEN_MASTER_REASON =
  "The plugin computes Content-Length and ETag from the rewritten manifest, on GET and HEAD alike. Node keeps Core's ETag, which describes the manifest before the rewrite, and on HEAD also Core's Content-Length.";
const REWRITTEN_MASTER_GET = {
  reason: REWRITTEN_MASTER_REASON,
  response: { headers: { etag: '"<sha256:body>"' } },
};
// The rewritten manifest a HEAD would get as GET is 242 bytes (see the GET twin's bodyText).
const REWRITTEN_MASTER_HEAD = {
  reason: REWRITTEN_MASTER_REASON,
  response: { headers: { 'content-length': '242', etag: '"<sha256:get-body>"' } },
};
const DESIGN_404 =
  'The plugin answers 404 as the design says; Node is not changed.';

// Bindings (README, "Bindings"): a value a case takes from the answer of a case in its
// `dependsOn`, written into its request where the placeholder stands.
const PLAY_SESSION_IN_URL = {
  from: 'playback/playback-info-direct',
  extract: { jsonPointer: '/PlaySessionId' },
  into: '{{playSessionId}}',
  encode: 'uriComponent',
};
const PLAY_SESSION_IN_BODY = {
  from: 'playback/playback-info-direct',
  extract: { jsonPointer: '/PlaySessionId' },
  into: '{{playSessionId}}',
};
// The resource URL the rewritten manifest points at, with its play-session query.
const RESOURCE_URL = {
  from: 'hls/master-from-play-session',
  extract: { manifestLinePrefix: '/jellyfin/Playback/' },
  into: '{{resourceUrl}}',
};
// The same URL's path alone, for a request that brings its own query.
const RESOURCE_PATH = {
  from: 'hls/master-from-play-session',
  extract: { manifestLinePrefix: '/jellyfin/Playback/', urlPart: 'pathname' },
  into: '{{resourcePath}}',
};
const RESOURCE_DEPENDENCIES = ['playback/playback-info-direct', 'hls/master-from-play-session'];

const PLAYER_CASES = profile('player', [
  // System and discovery.
  {
    id: 'system/info-public',
    route: 'GET /System/Info/Public',
    request: get('/jellyfin/System/Info/Public', ANONYMOUS_HEADERS),
  },
  {
    id: 'system/info-public-emby',
    route: 'GET /System/Info/Public',
    note: 'The /emby prefix serves the same router.',
    request: get('/emby/System/Info/Public', ANONYMOUS_HEADERS),
  },
  { id: 'system/info', route: 'GET /System/Info', request: get('/jellyfin/System/Info') },
  {
    id: 'system/ping-get',
    route: 'GET /System/Ping',
    request: get('/jellyfin/System/Ping', ANONYMOUS_HEADERS),
  },
  {
    id: 'system/ping-post',
    route: 'POST /System/Ping',
    request: { method: 'POST', path: '/jellyfin/System/Ping', headers: ANONYMOUS_HEADERS },
  },
  {
    id: 'system/branding-configuration',
    route: 'GET /Branding/Configuration',
    request: get('/jellyfin/Branding/Configuration', ANONYMOUS_HEADERS),
  },
  {
    id: 'system/activity-log',
    route: 'GET /System/ActivityLog/Entries',
    request: get('/jellyfin/System/ActivityLog/Entries'),
  },
  { id: 'system/plugins', route: 'GET /Plugins', request: get('/jellyfin/Plugins') },
  {
    id: 'system/prefix-root',
    route: 'GET /',
    note: 'The prefix root only; the header-sniffing redirect and root-level dispatch are not carried over (design, Decisions).',
    request: get('/jellyfin/', ANONYMOUS_HEADERS),
  },
  {
    id: 'system/web-redirect',
    route: 'GET /web',
    request: get('/jellyfin/web', ANONYMOUS_HEADERS),
  },
  {
    id: 'system/web-redirect-path',
    route: 'GET /web/{*splat}',
    request: get('/jellyfin/web/index.html', ANONYMOUS_HEADERS),
  },
  {
    id: 'system/unknown-route',
    route: 'ALL /{*splat}',
    note: 'Node answers 501.',
    intended: {
      reason: `${DESIGN_404} The design (Limits and failures): unknown routes return 404 with an empty JSON body.`,
      response: { status: 404, body: {} },
    },
    request: get('/jellyfin/LiveTv/Channels'),
  },

  // Authentication.
  {
    id: 'auth/users-public',
    route: 'GET /Users/Public',
    request: get('/jellyfin/Users/Public', ANONYMOUS_HEADERS),
  },
  {
    id: 'auth/quick-connect-enabled',
    route: 'GET /QuickConnect/Enabled',
    request: get('/jellyfin/QuickConnect/Enabled', ANONYMOUS_HEADERS),
  },
  {
    id: 'auth/authenticate-by-name',
    route: 'POST /Users/AuthenticateByName',
    request: post(
      '/jellyfin/Users/AuthenticateByName',
      { Username: GOLDEN_PLAYER.username, Pw: GOLDEN_PLAYER.code },
      {
        Accept: 'application/json',
        'X-Emby-Authorization':
          'MediaBrowser Client="Golden", Device="Golden TV", DeviceId="golden-device", Version="1.0"',
      }
    ),
  },
  {
    id: 'auth/authenticate-by-name-pasted',
    route: 'POST /Users/AuthenticateByName',
    note: 'A full `username:code` in the password field.',
    request: post(
      '/jellyfin/Users/AuthenticateByName',
      { Username: 'anything', Pw: GOLDEN_PLAYER.token },
      ANONYMOUS_HEADERS
    ),
  },
  {
    id: 'auth/authenticate-by-name-wrong-code',
    route: 'POST /Users/AuthenticateByName',
    request: post(
      '/jellyfin/Users/AuthenticateByName',
      { Username: GOLDEN_PLAYER.username, Pw: 'wrong-code' },
      ANONYMOUS_HEADERS
    ),
  },
  {
    id: 'auth/authenticate-by-name-missing-fields',
    route: 'POST /Users/AuthenticateByName',
    request: post('/jellyfin/Users/AuthenticateByName', { Username: '' }, ANONYMOUS_HEADERS),
  },
  { id: 'auth/users-me', route: 'GET /Users/Me', request: get('/jellyfin/Users/Me') },
  {
    id: 'auth/users-me-mediabrowser-header',
    route: 'GET /Users/Me',
    note: 'The token in an `Authorization: MediaBrowser Token="…"` header.',
    request: get('/jellyfin/Users/Me', {
      Accept: 'application/json',
      Authorization: `MediaBrowser Client="Golden", Device="Golden TV", DeviceId="golden-device", Version="1.0", Token="${GOLDEN_PLAYER.token}"`,
    }),
  },
  {
    id: 'auth/users-me-missing-token',
    route: 'GET /Users/Me',
    request: get('/jellyfin/Users/Me', ANONYMOUS_HEADERS),
  },
  {
    id: 'auth/users-me-invalid-token',
    route: 'GET /Users/Me',
    request: get('/jellyfin/Users/Me', {
      Accept: 'application/json',
      'X-Emby-Token': 'viewer:not-the-code',
    }),
  },
  { id: 'auth/user-by-id', route: 'GET /Users/:userId', request: get(`/jellyfin/Users/${USER}`) },
  {
    id: 'auth/user-configuration',
    route: 'GET /Users/:userId/Configuration',
    request: get(`/jellyfin/Users/${USER}/Configuration`),
  },
  {
    id: 'auth/user-grouping-options',
    route: 'GET /Users/:userId/GroupingOptions',
    request: get(`/jellyfin/Users/${USER}/GroupingOptions`),
  },

  // Libraries and browsing.
  {
    id: 'browse/virtual-folders',
    route: 'GET /Library/VirtualFolders',
    request: get('/jellyfin/Library/VirtualFolders'),
  },
  {
    id: 'browse/user-views',
    route: 'GET /Users/:userId/Views',
    request: get(`/jellyfin/Users/${USER}/Views`),
  },
  { id: 'browse/user-views-short', route: 'GET /UserViews', request: get('/jellyfin/UserViews') },
  {
    id: 'browse/user-items',
    route: 'GET /Users/:userId/Items',
    request: get(`/jellyfin/Users/${USER}/Items?Limit=20`),
  },
  {
    id: 'browse/user-items-page',
    route: 'GET /Users/:userId/Items',
    request: get(`/jellyfin/Users/${USER}/Items?StartIndex=1&Limit=1`),
  },
  {
    id: 'browse/user-items-studios-library',
    route: 'GET /Users/:userId/Items',
    request: get(`/jellyfin/Users/${USER}/Items?ParentId=studios-library`),
  },
  {
    id: 'browse/user-items-tags-library',
    route: 'GET /Users/:userId/Items',
    request: get(`/jellyfin/Users/${USER}/Items?ParentId=tags-library`),
  },
  {
    id: 'browse/user-items-performer-parent',
    route: 'GET /Users/:userId/Items',
    request: get(`/jellyfin/Users/${USER}/Items?ParentId=performer-${PERFORMER}`),
  },
  {
    id: 'browse/user-items-studio-filter',
    route: 'GET /Users/:userId/Items',
    request: get(`/jellyfin/Users/${USER}/Items?StudioIds=studio-${STUDIO}&IncludeItemTypes=Movie`),
  },
  {
    id: 'browse/user-items-genre-filter-vr',
    route: 'GET /Users/:userId/Items',
    request: get(`/jellyfin/Users/${USER}/Items?GenreIds=tag-${TAG}&video=flat`),
  },
  {
    id: 'browse/user-items-latest',
    route: 'GET /Users/:userId/Items/Latest',
    request: get(`/jellyfin/Users/${USER}/Items/Latest?Limit=5`),
  },
  { id: 'browse/items-latest', route: 'GET /Items/Latest', request: get('/jellyfin/Items/Latest') },
  {
    id: 'browse/items-suggestions',
    route: 'GET /Items/Suggestions',
    request: get('/jellyfin/Items/Suggestions?Limit=1'),
  },
  {
    id: 'browse/items-search-term',
    route: 'GET /Items',
    request: get('/jellyfin/Items?SearchTerm=Second&Recursive=true'),
  },
  {
    id: 'browse/items-entity-library',
    route: 'GET /Items',
    request: get('/jellyfin/Items?ParentId=studios-library'),
  },
  { id: 'browse/genres', route: 'GET /Genres', request: get('/jellyfin/Genres') },
  {
    id: 'browse/genre-by-name',
    route: 'GET /Genres/:genreName',
    request: get('/jellyfin/Genres/drama'),
  },
  {
    id: 'browse/genre-not-found',
    route: 'GET /Genres/:genreName',
    request: get('/jellyfin/Genres/Comedy'),
  },
  {
    id: 'browse/studios',
    route: 'GET /Studios',
    request: get('/jellyfin/Studios?SortOrder=Descending'),
  },
  {
    id: 'browse/studio-by-name',
    route: 'GET /Studios/:studioName',
    request: get('/jellyfin/Studios/Studio%20One'),
  },
  {
    id: 'browse/persons',
    route: 'GET /Persons',
    request: get('/jellyfin/Persons?StartIndex=0&Limit=10'),
  },
  {
    id: 'browse/shows-next-up',
    route: 'GET /Shows/NextUp',
    request: get('/jellyfin/Shows/NextUp'),
  },
  {
    id: 'browse/shows-upcoming',
    route: 'GET /Shows/Upcoming',
    request: get('/jellyfin/Shows/Upcoming'),
  },

  // Items.
  { id: 'items/scene', route: 'GET /Items/:itemId', request: get(`/jellyfin/Items/${SCENE}`) },
  {
    id: 'items/scene-user-prefixed',
    route: 'GET /Users/:userId/Items/:itemId',
    request: get(`/jellyfin/Users/${USER}/Items/${SCENE}`),
  },
  {
    id: 'items/scene-without-artwork-or-people',
    route: 'GET /Items/:itemId',
    request: get(`/jellyfin/Items/${SECOND_SCENE}`),
  },
  {
    id: 'items/scene-legacy-numeric-id',
    route: 'GET /Items/:itemId',
    note: 'A legacy numeric scene alias, resolved through Core.',
    request: get('/jellyfin/Items/42'),
  },
  {
    id: 'items/scene-unknown',
    route: 'GET /Items/:itemId',
    note: 'Core answers 404; Node answers 500.',
    intended: {
      reason: `${DESIGN_404} The body is an empty JSON object, the same as an unknown route (by design).`,
      response: { status: 404, body: {} },
    },
    request: get(`/jellyfin/Items/${GOLDEN_UNKNOWN_SCENE_ID}`),
  },
  {
    id: 'items/invalid-id',
    route: 'GET /Items/:itemId',
    request: get('/jellyfin/Items/not..an-id'),
  },
  {
    id: 'items/library-folder',
    route: 'GET /Items/:itemId',
    request: get('/jellyfin/Items/library-scenes'),
  },
  {
    id: 'items/performer',
    route: 'GET /Items/:itemId',
    request: get(`/jellyfin/Items/performer-${PERFORMER}`),
  },
  {
    id: 'items/studio',
    route: 'GET /Items/:itemId',
    request: get(`/jellyfin/Items/studio-${STUDIO}`),
  },
  { id: 'items/tag', route: 'GET /Items/:itemId', request: get(`/jellyfin/Items/tag-${TAG}`) },
  {
    id: 'items/playlist',
    route: 'GET /Items/:itemId',
    request: get(`/jellyfin/Items/playlist-${GOLDEN_PLAYLIST_ID}`),
  },
  {
    id: 'items/similar',
    route: 'GET /Items/:itemId/Similar',
    request: get(`/jellyfin/Items/${SCENE}/Similar`),
  },
  {
    id: 'items/similar-user-prefixed',
    route: 'GET /Users/:userId/Items/:itemId/Similar',
    request: get(`/jellyfin/Users/${USER}/Items/${SECOND_SCENE}/Similar?Limit=5`),
  },
  {
    id: 'items/intros',
    route: 'GET /Items/:itemId/Intros',
    request: get(`/jellyfin/Items/${SCENE}/Intros`),
  },
  {
    id: 'items/intros-user-prefixed',
    route: 'GET /Users/:userId/Items/:itemId/Intros',
    request: get(`/jellyfin/Users/${USER}/Items/${SCENE}/Intros`),
  },

  // Search.
  {
    id: 'search/hints',
    route: 'GET /Search/Hints',
    request: get('/jellyfin/Search/Hints?SearchTerm=Canonical'),
  },
  {
    id: 'search/hints-camel-case',
    route: 'GET /Search/Hints',
    request: get('/jellyfin/Search/Hints?searchTerm=scene&Limit=1'),
  },
  {
    id: 'search/hints-too-short',
    route: 'GET /Search/Hints',
    request: get('/jellyfin/Search/Hints?SearchTerm=c'),
  },

  // Playback info: Core picks the intent from the device profile.
  {
    id: 'playback/playback-info-direct',
    route: 'POST /Items/:itemId/PlaybackInfo',
    request: post(
      `/jellyfin/Items/${SCENE}/PlaybackInfo`,
      deviceProfile([{ Container: 'mp4', VideoCodec: 'h264', AudioCodec: 'aac' }], HLS_TRANSCODING)
    ),
  },
  {
    id: 'playback/playback-info-remux',
    route: 'POST /Items/:itemId/PlaybackInfo',
    request: post(
      `/jellyfin/Items/${SCENE}/PlaybackInfo`,
      deviceProfile([{ Container: 'mkv', VideoCodec: 'h264', AudioCodec: 'aac' }], HLS_TRANSCODING)
    ),
  },
  {
    id: 'playback/playback-info-transcode',
    route: 'POST /Items/:itemId/PlaybackInfo',
    request: post(`/jellyfin/Items/${SCENE}/PlaybackInfo`, {
      ...deviceProfile(
        [{ Container: 'avi', VideoCodec: 'mpeg2video', AudioCodec: 'mp3' }],
        HLS_TRANSCODING
      ),
      MaxStreamingBitrate: 4000000,
    }),
  },
  {
    id: 'playback/playback-info-no-compatible-stream',
    route: 'POST /Items/:itemId/PlaybackInfo',
    request: post(
      `/jellyfin/Items/${SCENE}/PlaybackInfo`,
      deviceProfile([{ Container: 'mkv', VideoCodec: 'hevc', AudioCodec: 'ac3' }])
    ),
  },
  {
    id: 'playback/playback-info-get',
    route: 'GET /Items/:itemId/PlaybackInfo',
    note: 'No body: the adapter plans with its fallback device profile.',
    request: get(`/jellyfin/Items/${SECOND_SCENE}/PlaybackInfo`),
  },
  {
    id: 'playback/playback-info-user-prefixed-post',
    route: 'POST /Users/:userId/Items/:itemId/PlaybackInfo',
    request: post(
      `/jellyfin/Users/${USER}/Items/${SCENE}/PlaybackInfo`,
      deviceProfile([{ Container: 'mp4' }])
    ),
  },
  {
    id: 'playback/playback-info-user-prefixed-get',
    route: 'GET /Users/:userId/Items/:itemId/PlaybackInfo',
    request: get(`/jellyfin/Users/${USER}/Items/${SCENE}/PlaybackInfo`),
  },

  // HLS and direct-play URLs: every stream URL is Core's HLS master for the play session.
  {
    id: 'hls/master-from-play-session',
    route: 'GET /Videos/:itemId/stream.:format',
    intended: REWRITTEN_MASTER_GET,
    dependsOn: ['playback/playback-info-direct'],
    bindings: [PLAY_SESSION_IN_URL],
    request: get(`/jellyfin/Videos/${SCENE}/stream.m3u8?playSessionId={{playSessionId}}`),
  },
  {
    id: 'hls/master-without-play-session',
    route: 'GET /Videos/:itemId/stream',
    intended: REWRITTEN_MASTER_GET,
    note: 'Without a play session the adapter plans one with its fallback profile.',
    request: get(`/jellyfin/Videos/${SCENE}/stream`),
  },
  {
    id: 'hls/master-head',
    route: 'HEAD /Videos/:itemId/stream',
    intended: REWRITTEN_MASTER_HEAD,
    dependsOn: ['playback/playback-info-direct'],
    note: "Node answers Core's Content-Length (154) and ETag, which describe the manifest before the rewrite; GET answers the rewritten manifest's length (242) with Core's ETag. The plugin answers the rewritten manifest's on both (intended).",
    bindings: [PLAY_SESSION_IN_URL],
    request: head(`/jellyfin/Videos/${SCENE}/stream?playSessionId={{playSessionId}}`),
  },
  {
    id: 'hls/direct-play-url-with-format',
    route: 'GET /Videos/:itemId/stream.:format',
    intended: REWRITTEN_MASTER_GET,
    dependsOn: ['playback/playback-info-direct'],
    bindings: [PLAY_SESSION_IN_URL],
    request: get(`/jellyfin/Videos/${SCENE}/stream.mp4?playSessionId={{playSessionId}}`),
  },
  {
    id: 'hls/direct-play-url-head-with-format',
    route: 'HEAD /Videos/:itemId/stream.:format',
    intended: REWRITTEN_MASTER_HEAD,
    dependsOn: ['playback/playback-info-direct'],
    bindings: [PLAY_SESSION_IN_URL],
    request: head(`/jellyfin/Videos/${SCENE}/stream.mp4?playSessionId={{playSessionId}}`),
  },
  {
    id: 'hls/master-with-play-session',
    route: 'GET /Videos/:itemId/stream',
    intended: REWRITTEN_MASTER_GET,
    dependsOn: ['playback/playback-info-direct'],
    note: 'The stream URL without a format, for the play session PlaybackInfo returned.',
    bindings: [PLAY_SESSION_IN_URL],
    request: get(`/jellyfin/Videos/${SCENE}/stream?playSessionId={{playSessionId}}`),
  },
  {
    id: 'hls/master-emby',
    route: 'GET /Videos/:itemId/stream',
    intended: REWRITTEN_MASTER_GET,
    dependsOn: ['playback/playback-info-direct'],
    note: 'Under /emby the manifest points its resources at /emby/Playback/….',
    bindings: [PLAY_SESSION_IN_URL],
    request: get(`/emby/Videos/${SCENE}/stream?playSessionId={{playSessionId}}`),
  },
  {
    id: 'hls/resource-range',
    route: 'GET /Playback/:sessionId/resources/:resourceId',
    dependsOn: RESOURCE_DEPENDENCIES,
    bindings: [RESOURCE_URL],
    request: { ...get('{{resourceUrl}}'), headers: { ...PLAYER_HEADERS, Range: 'bytes=0-3' } },
  },
  {
    id: 'hls/resource-range-unsatisfiable',
    route: 'GET /Playback/:sessionId/resources/:resourceId',
    dependsOn: RESOURCE_DEPENDENCIES,
    bindings: [RESOURCE_URL],
    request: { ...get('{{resourceUrl}}'), headers: { ...PLAYER_HEADERS, Range: 'bytes=100-' } },
  },
  {
    id: 'hls/resource-range-invalid',
    route: 'GET /Playback/:sessionId/resources/:resourceId',
    dependsOn: RESOURCE_DEPENDENCIES,
    note: 'A range whose first byte is after its last is invalid: 416 without Content-Range.',
    bindings: [RESOURCE_URL],
    request: { ...get('{{resourceUrl}}'), headers: { ...PLAYER_HEADERS, Range: 'bytes=5-3' } },
  },
  {
    id: 'hls/resource-multi-range',
    route: 'GET /Playback/:sessionId/resources/:resourceId',
    dependsOn: RESOURCE_DEPENDENCIES,
    note: 'Two ranges: 206 multipart/byteranges, one part per range.',
    bindings: [RESOURCE_URL],
    request: { ...get('{{resourceUrl}}'), headers: { ...PLAYER_HEADERS, Range: 'bytes=0-1,4-5' } },
  },
  {
    id: 'hls/resource-multi-range-too-large',
    route: 'GET /Playback/:sessionId/resources/:resourceId',
    dependsOn: RESOURCE_DEPENDENCIES,
    note: 'Ranges adding up to more bytes than the resource has are ignored: 200 with the whole body.',
    bindings: [RESOURCE_URL],
    request: {
      ...get('{{resourceUrl}}'),
      headers: { ...PLAYER_HEADERS, Range: 'bytes=0-10,5-15' },
    },
  },
  {
    id: 'hls/resource-not-modified',
    route: 'GET /Playback/:sessionId/resources/:resourceId',
    dependsOn: RESOURCE_DEPENDENCIES,
    note: "If-None-Match with the resource's ETag: Core answers 304 itself, before ServeContent.",
    bindings: [RESOURCE_URL],
    request: {
      ...get('{{resourceUrl}}'),
      headers: { ...PLAYER_HEADERS, 'If-None-Match': SEGMENT_ETAG },
    },
  },
  {
    id: 'hls/resource-head',
    route: 'HEAD /Playback/:sessionId/resources/:resourceId',
    dependsOn: RESOURCE_DEPENDENCIES,
    bindings: [RESOURCE_URL],
    request: head('{{resourceUrl}}'),
  },
  {
    id: 'hls/resource-tampered-session',
    route: 'GET /Playback/:sessionId/resources/:resourceId',
    dependsOn: RESOURCE_DEPENDENCIES,
    bindings: [RESOURCE_PATH],
    request: get('{{resourcePath}}?playSessionId=invalid'),
  },
  {
    id: 'hls/resource-head-tampered-session',
    route: 'HEAD /Playback/:sessionId/resources/:resourceId',
    dependsOn: RESOURCE_DEPENDENCIES,
    note: 'HEAD errors have an empty body.',
    bindings: [RESOURCE_PATH],
    request: head('{{resourcePath}}?playSessionId=invalid'),
  },
  {
    id: 'hls/download-refused-for-players',
    route: 'GET /Items/:itemId/Download',
    note: 'Originals need Core download authority the player credential does not carry.',
    request: get(`/jellyfin/Items/${SCENE}/Download`),
  },
  {
    id: 'hls/sync-jobs-refused-for-players',
    route: 'GET /Sync/Jobs',
    request: get('/jellyfin/Sync/Jobs'),
  },

  // Sessions and progress reports.
  {
    id: 'sessions/capabilities-full',
    route: 'POST /Sessions/Capabilities/Full',
    request: post('/jellyfin/Sessions/Capabilities/Full', {
      PlayableMediaTypes: ['Video'],
      SupportsMediaControl: false,
    }),
  },
  {
    id: 'sessions/playing',
    route: 'POST /Sessions/Playing',
    knownBroken: NO_OP_USER_DATA_WRITE,
    request: post('/jellyfin/Sessions/Playing', {
      ItemId: SCENE,
      PositionTicks: 50000000,
      PlayMethod: 'DirectStream',
    }),
  },
  {
    id: 'sessions/playing-progress',
    route: 'POST /Sessions/Playing/Progress',
    knownBroken: NO_OP_USER_DATA_WRITE,
    request: post('/jellyfin/Sessions/Playing/Progress', {
      ItemId: SCENE,
      PositionTicks: 300000000,
      RunTimeTicks: 900000000,
      IsPaused: false,
    }),
  },
  {
    id: 'sessions/playing-stopped',
    route: 'POST /Sessions/Playing/Stopped',
    dependsOn: ['playback/playback-info-direct'],
    knownBroken: NO_OP_USER_DATA_WRITE,
    note: 'The play session is still revoked in Core; only the progress is lost.',
    bindings: [PLAY_SESSION_IN_BODY],
    request: post('/jellyfin/Sessions/Playing/Stopped', {
      ItemId: SCENE,
      PositionTicks: 450000000,
      RunTimeTicks: 900000000,
      PlaySessionId: '{{playSessionId}}',
    }),
  },

  // User data: played, favorites, resume.
  {
    id: 'userdata/mark-played',
    route: 'POST /Users/:userId/PlayedItems/:itemId',
    knownBroken: NO_OP_USER_DATA_WRITE,
    request: {
      method: 'POST',
      path: `/jellyfin/Users/${USER}/PlayedItems/${SCENE}`,
      headers: PLAYER_HEADERS,
    },
  },
  {
    id: 'userdata/mark-unplayed',
    route: 'DELETE /Users/:userId/PlayedItems/:itemId',
    knownBroken: NO_OP_USER_DATA_WRITE,
    request: del(`/jellyfin/Users/${USER}/PlayedItems/${SCENE}`),
  },
  {
    id: 'userdata/add-favorite',
    route: 'POST /Users/:userId/FavoriteItems/:itemId',
    knownBroken: NO_OP_USER_DATA_WRITE,
    request: {
      method: 'POST',
      path: `/jellyfin/Users/${USER}/FavoriteItems/${SCENE}`,
      headers: PLAYER_HEADERS,
    },
  },
  {
    id: 'userdata/favorite-items',
    route: 'GET /Users/:userId/FavoriteItems',
    knownBroken: NO_OP_USER_DATA,
    note: 'Recorded after add-favorite: the favorite is not kept.',
    request: get(`/jellyfin/Users/${USER}/FavoriteItems`),
  },
  {
    id: 'userdata/items-is-favorite-filter',
    route: 'GET /Users/:userId/Items',
    knownBroken: NO_OP_GATEWAY_STORES,
    request: get(`/jellyfin/Users/${USER}/Items?Filters=IsFavorite`),
  },
  {
    id: 'userdata/scene-after-favorite',
    route: 'GET /Items/:itemId',
    knownBroken: NO_OP_USER_DATA,
    note: 'UserData.IsFavorite stays false after add-favorite.',
    request: get(`/jellyfin/Items/${SCENE}`),
  },
  {
    id: 'userdata/remove-favorite',
    route: 'DELETE /Users/:userId/FavoriteItems/:itemId',
    knownBroken: NO_OP_USER_DATA_WRITE,
    request: del(`/jellyfin/Users/${USER}/FavoriteItems/${SCENE}`),
  },
  {
    id: 'userdata/resume',
    route: 'GET /Users/:userId/Items/Resume',
    knownBroken: NO_OP_USER_DATA,
    note: 'Recorded after progress reports: no resume point is kept.',
    request: get(`/jellyfin/Users/${USER}/Items/Resume?Limit=12&MediaTypes=Video`),
  },
  {
    id: 'userdata/resume-short',
    route: 'GET /UserItems/Resume',
    knownBroken: NO_OP_USER_DATA,
    request: get('/jellyfin/UserItems/Resume'),
  },

  // Playlists.
  {
    id: 'playlists/list',
    route: 'GET /Users/:userId/Playlists',
    knownBroken: NO_OP_GATEWAY_STORES,
    request: get(`/jellyfin/Users/${USER}/Playlists`),
  },
  {
    id: 'playlists/items',
    route: 'GET /Users/:userId/Playlists/:playlistId/Items',
    knownBroken: NO_OP_GATEWAY_STORES,
    request: get(`/jellyfin/Users/${USER}/Playlists/playlist-${GOLDEN_PLAYLIST_ID}/Items`),
  },
  {
    id: 'playlists/image',
    route: 'GET /Items/playlist-:playlistId/Images/:imageType',
    knownBroken: `${NO_OP_GATEWAY_STORES} The generic image route also matches first and asks Core to resolve "playlist-…" as a scene alias.`,
    intended: {
      reason:
        'The plugin serves this route (in Node the generic image route shadows it). The dataset has no playlists, so the playlist has no first scene, and the route answers 404 with {"error":"No image available"}. The recorded Core calls are the shadowing route\'s; the plugin asks the user-data broker for the playlist instead.',
      response: { status: 404, body: { error: 'No image available' } },
    },
    request: get(`/jellyfin/Items/playlist-${GOLDEN_PLAYLIST_ID}/Images/Primary`),
  },

  // Images: scene artwork goes to Core as the player's owner.
  {
    id: 'images/scene-primary',
    route: 'GET /Items/:itemId/Images/:imageType',
    request: get(`/jellyfin/Items/${SCENE}/Images/Primary?maxWidth=400`, {
      'X-Emby-Token': GOLDEN_PLAYER.token,
    }),
  },
  {
    id: 'images/scene-primary-range',
    route: 'GET /Items/:itemId/Images/:imageType',
    request: get(`/jellyfin/Items/${SCENE}/Images/Primary`, {
      'X-Emby-Token': GOLDEN_PLAYER.token,
      Range: 'bytes=0-1',
    }),
  },
  {
    id: 'images/scene-primary-not-modified-since',
    route: 'GET /Items/:itemId/Images/:imageType',
    note: "If-Modified-Since at the artwork's modification time: ServeContent answers 304.",
    request: get(`/jellyfin/Items/${SCENE}/Images/Primary`, {
      'X-Emby-Token': GOLDEN_PLAYER.token,
      'If-Modified-Since': PLAYBACK.lastModified,
    }),
  },
  {
    id: 'images/scene-primary-indexed',
    route: 'GET /Items/:itemId/Images/:imageType/:imageIndex',
    request: get(`/jellyfin/Items/${SCENE}/Images/Backdrop/0`, {
      'X-Emby-Token': GOLDEN_PLAYER.token,
    }),
  },
  {
    id: 'images/scene-without-artwork',
    route: 'GET /Items/:itemId/Images/:imageType',
    request: get(`/jellyfin/Items/${SECOND_SCENE}/Images/Primary`),
  },
  {
    id: 'images/performer',
    route: 'GET /Items/:itemId/Images/:imageType',
    request: get(`/jellyfin/Items/performer-${PERFORMER}/Images/Primary`),
  },

  // Display preferences (kept in the gateway key-value store, Valkey in production).
  {
    id: 'preferences/display-defaults',
    route: 'GET /DisplayPreferences/:displayPrefsId',
    request: get('/jellyfin/DisplayPreferences/usersettings?client=emby'),
  },
  {
    id: 'preferences/display-update',
    route: 'POST /DisplayPreferences/:displayPrefsId',
    request: post('/jellyfin/DisplayPreferences/usersettings', {
      SortBy: 'SortName',
      SortOrder: 'Ascending',
      CustomPrefs: { homesection0: 'resume' },
    }),
  },
  {
    id: 'preferences/display-after-update',
    route: 'GET /DisplayPreferences/:displayPrefsId',
    dependsOn: ['preferences/display-update'],
    request: get('/jellyfin/DisplayPreferences/usersettings'),
  },
  {
    id: 'preferences/display-invalid-id',
    route: 'GET /DisplayPreferences/:displayPrefsId',
    request: get('/jellyfin/DisplayPreferences/bad.id'),
  },

  // Streamyfin.
  {
    id: 'streamyfin/config',
    route: 'GET /streamyfin/config',
    knownBroken: NO_OP_GATEWAY_STORES,
    request: get('/jellyfin/streamyfin/config'),
  },
  {
    id: 'streamyfin/config-yaml',
    route: 'GET /streamyfin/config/yaml',
    knownBroken: NO_OP_GATEWAY_STORES,
    request: get('/jellyfin/streamyfin/config/yaml'),
  },
  {
    id: 'streamyfin/config-yaml-update',
    route: 'POST /streamyfin/config/yaml',
    knownBroken: `${NO_OP_GATEWAY_STORES} The design keeps this file in the plugin's /data and edits it in Admin → Plugins.`,
    request: {
      method: 'POST',
      path: '/jellyfin/streamyfin/config/yaml',
      headers: { ...PLAYER_HEADERS, 'Content-Type': 'text/yaml' },
      bodyText: 'playback:\n  autoPlayNext: true\n',
    },
  },
  {
    id: 'streamyfin/config-schema',
    route: 'GET /streamyfin/config/schema',
    request: get('/jellyfin/streamyfin/config/schema', ANONYMOUS_HEADERS),
  },
  {
    id: 'streamyfin/config-default',
    route: 'GET /streamyfin/config/default',
    request: get('/jellyfin/streamyfin/config/default'),
  },
]);

const DEV_HEADERS = { Accept: 'application/json', 'X-Emby-Token': 'development:local-device' };

const DEVELOPMENT_CASES = profile('development', [
  {
    id: 'development/authenticate-by-name',
    route: 'POST /Users/AuthenticateByName',
    request: post(
      '/jellyfin/Users/AuthenticateByName',
      { Username: 'User', Pw: 'development:local-device' },
      ANONYMOUS_HEADERS
    ),
  },
  {
    id: 'development/users-me',
    route: 'GET /Users/Me',
    request: get('/jellyfin/Users/Me', DEV_HEADERS),
  },
  {
    id: 'development/image-with-catalog-credential',
    route: 'GET /Items/:itemId/Images/:imageType',
    note: 'Without a player credential artwork is read with the catalog credential.',
    request: get(`/jellyfin/Items/${SCENE}/Images/Primary`, DEV_HEADERS),
  },
  {
    id: 'development/playback-info',
    route: 'POST /Items/:itemId/PlaybackInfo',
    request: post(
      `/jellyfin/Items/${SCENE}/PlaybackInfo`,
      deviceProfile([{ Container: 'mp4' }]),
      DEV_HEADERS
    ),
  },
  {
    id: 'development/download',
    route: 'GET /Items/:itemId/Download',
    request: get(`/jellyfin/Items/${SCENE}/Download`, DEV_HEADERS),
  },
  {
    id: 'development/download-range',
    route: 'GET /Items/:itemId/Download',
    request: {
      ...get(`/jellyfin/Items/${SCENE}/Download`, DEV_HEADERS),
      headers: { ...DEV_HEADERS, Range: 'bytes=0-3' },
    },
  },
  {
    id: 'development/sync-jobs',
    route: 'GET /Sync/Jobs',
    request: get('/jellyfin/Sync/Jobs', DEV_HEADERS),
  },
  {
    id: 'development/sync-jobs-create',
    route: 'POST /Sync/Jobs',
    request: post(
      '/jellyfin/Sync/Jobs',
      { ItemIds: [SCENE], Name: 'Offline', Quality: 'Original' },
      DEV_HEADERS
    ),
  },
  {
    id: 'development/sync-job-items',
    route: 'GET /Sync/JobItems',
    request: get(
      `/jellyfin/Sync/JobItems?JobId=job-1&ItemIds=${SCENE},${SECOND_SCENE}`,
      DEV_HEADERS
    ),
  },
  {
    id: 'development/sync-job-items-empty',
    route: 'GET /Sync/JobItems',
    request: get('/jellyfin/Sync/JobItems', DEV_HEADERS),
  },
  {
    id: 'development/sync-job-delete',
    route: 'DELETE /Sync/Jobs/:jobId',
    request: del('/jellyfin/Sync/Jobs/job-1', DEV_HEADERS),
  },
  {
    id: 'development/sync-options',
    route: 'GET /Sync/Options',
    request: get('/jellyfin/Sync/Options', DEV_HEADERS),
  },
]);

export const GOLDEN_CASES = [...PLAYER_CASES, ...DEVELOPMENT_CASES];
export const GOLDEN_LIBRARY_ID = LIBRARY;
