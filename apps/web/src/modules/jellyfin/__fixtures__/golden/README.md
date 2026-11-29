# Jellyfin/Emby golden fixtures

These files are the contract for the `protocol-jellyfin` plugin. They were recorded from the
Node adapter (`../../server/jellyfin-routes.js`) before the protocol untangle (piece 1) changed
anything. The plugin's `go test` loads them, answers its broker calls from `core-dataset.json`
with a fake broker, and must produce the same response for every case. Each difference is either
fixed or listed as intended.

The Node suite replays them on every Web test run
(`../../server/jellyfin-velvet-fixture.test.js`). A difference there is a bug, unless it fixes a
case marked `knownBroken`; then the fixture is re-recorded in the commit that fixes it, and the
commit says why.

## Files

- `core-dataset.json`: the Velvet Core state every case runs against: one library, two scenes
  (one with artwork, people, a studio, a tag and a marker; one with none), their renditions, the
  entities, a legacy numeric scene alias, and the playback answers (session IDs per intent, the
  HLS resource, segment, original and artwork bytes). `playback.mediaRule` says exactly how Core
  answers media: per kind (HLS master, HLS resource, original, artwork) the headers Core sets,
  whether Core answers `If-None-Match` itself first, and then Go's `http.ServeContent` rules
  (preconditions and 304/412, `Range` with its 206, multipart and 416 answers and its fallbacks,
  and the headers `serveError` removes from a 416). The Node fake Core runs a port of
  `ServeContent` (`../../server/__tests__/go-serve-content.js`, tested against answers measured
  from Go); the plugin's fake broker should serve media with Go's own `ServeContent`. It holds no
  user data.
- `index.json`: every case, in run order, with its profile and route.
- `<area>/<case>.json`: one case. Areas: `system`, `auth`, `browse`, `items`, `search`,
  `playback`, `hls`, `sessions`, `userdata`, `playlists`, `images`, `preferences`, `streamyfin`,
  `development`.

## A case

```json
{
  "id": "hls/resource-range",
  "profile": "player",
  "route": "GET /Playback/:sessionId/resources/:resourceId",
  "knownBroken": { "reason": "…" },
  "note": "…",
  "intended": { "reason": "…", "response": { "headers": { "etag": "\"<sha256:body>\"" } } },
  "dependsOn": ["playback/playback-info-direct", "hls/master-from-play-session"],
  "bindings": [
    {
      "from": "hls/master-from-play-session",
      "extract": { "manifestLinePrefix": "/jellyfin/Playback/" },
      "into": "{{resourceUrl}}"
    }
  ],
  "request": { "method": "GET", "path": "{{resourceUrl}}", "headers": {}, "body": {} },
  "response": { "status": 206, "headers": {}, "body": {} },
  "coreCalls": [{ "method": "GET", "path": "/api/v1/…", "credential": "protocol+owner" }]
}
```

- `profile`: `player` cases act as a signed-in media player (`X-Emby-Token: viewer:golden-code`,
  user ID `0123456789abcdef0123456789abcdef`); `development` cases run with authentication
  disabled, the only way the Node adapter serves originals and Sync jobs today.
- `dependsOn`: every case replays in isolation, on a fresh adapter with empty state. A case that
  needs another case's answer (a play-session ID, a manifest's resource URL) or state (display
  preferences written by `preferences/display-update`) lists those cases, complete and in order.
  A case without `dependsOn` needs nothing before it. See "Replay order".
- `bindings`: how a case takes values from the answers of cases in its `dependsOn`. Each binding
  names the case it reads (`from`, which must be in `dependsOn`), what it reads (`extract`), and
  the placeholder it fills (`into`, written `{{name}}` in the request's path, header values or
  body strings). `extract` holds exactly one of:
  - `jsonPointer`: an RFC 6901 pointer into the JSON body (`/PlaySessionId`);
  - `header`: a response header, by its lowercase name;
  - `manifestLinePrefix`: the first body line that starts with this text (a rewritten manifest's
    resource URL);

  and optionally `urlPart: "pathname"`, which keeps only the URL path of the value. With
  `encode: "uriComponent"` the value is percent-encoded as JavaScript's `encodeURIComponent` does
  (Go: `url.QueryEscape` with `+` as `%20`) before it is written; without it, it is written as is.
  Every placeholder in a request has a binding, and every binding's placeholder is in the
  request. The Node suite sends every request through these bindings, and checks that the
  bindings filled from the dependencies' fixtures give the request it sent.

- `request.body` is JSON; `request.bodyText` is a raw text body.
- `response` keeps only the protocol's headers (`accept-ranges`, `cache-control`,
  `content-disposition`, `content-range`, `content-type`, `location`, `retry-after`). Media and
  resource responses (video, HLS manifests, artwork, `multipart/byteranges`) and every 304 also
  keep `content-length`, `etag` and `last-modified`, which the adapter copies from Core. The body
  is `body` (JSON), `bodyText` (text, YAML or an HLS manifest) or `bodyBase64` (bytes), and is
  absent when empty.
- `coreCalls` are the Velvet Core requests the Node adapter made, sorted by path. `credential` is
  `catalog` (the gateway's catalog token), `protocol` (the protocol service token) or
  `protocol+owner` (the protocol service token plus the player's credential headers, so Core ran
  the call as the player's owner). `actingAccount` marks a catalog read that named the owner. They
  document what the plugin must ask its brokers for; the plugin is not expected to make the same
  HTTP calls.

## Replay order

To replay a case:

1. Start a fresh adapter (the plugin with a fresh fake broker) with empty state.
2. Run each case in `dependsOn`, in the order listed, on that adapter. Fill each one's own
   `bindings` from the answers of the dependencies already run. Do not compare their answers,
   and do not run their own `dependsOn`: the list is already complete and ordered.
3. Fill the case's `bindings` from the dependencies' answers, send its request, and compare the
   answer with `response` (normalized as below).

Before each case the Node suite empties the gateway key-value store (display preferences,
playback lifecycle tails) and the dependency answers. It does not reset the router's
configuration, its connected-client counters (`/_stats`), or the in-memory playback lifecycle
sequences and queues in `src/modules/playback/server/protocol-playback.js`; no recorded answer
depends on them, since every case replays the same alone and in order. The fake Core keeps no state
between calls.

## Normalized values

- The clock is fixed at `2026-03-04T05:06:07.000Z` and appears as `<now>`.
- A play-session ID is `<Core session ID>.<proof>`: the Node adapter signs the session ID with an
  HMAC, and the proof appears as `<proof>`.
- A multi-range answer's random multipart boundary appears as `<boundary>`, in the
  `content-type` header and in the body bytes (before they are base64-encoded). Its
  `content-length` is the real one; Go's boundary is always 60 characters.
- A UUID the dataset does not define (Sync job IDs) appears as `<uuid-N>`, numbered by first
  appearance within the case.
- The server ID is the MD5 of `velvet`, with `JELLYFIN_SERVER_ID`, `JELLYFIN_SERVER_NAME`,
  `VITE_CUSTOM_APP_NAME`, `PUBLIC_URL` and `LOCAL_ADDRESS` unset.

## Known broken

`knownBroken` marks a case that records what the Node adapter does now although it is wrong, so
the plugin can deliberately differ. All of them are the user-data problem from the design: since
user data moved to Core, the adapter's favorites, resume, played state, playlists and Streamyfin
config read stores that fall back to no-ops (`src/server/storage-boundary.js`). Every other case
also runs with no user data, so each item's `UserData` is empty there; the plugin's fake broker
holds no user data for those cases either.

For the writes (progress reports, played, favorites) the recorded answer is already the one a
fixed plugin gives; only the persisted state differs, which the later read cases show.

Other decided differences are in a case's `intended` field.

## Intended differences

`intended` lists, field by field, what the plugin answers instead of the recorded Node answer,
where the design or a project decision says it must differ. The replay uses each listed value in
place of the recorded one and compares every other field exactly as recorded; nothing else is
loosened.

```json
"intended": {
  "reason": "why, and which decision",
  "response": {
    "status": 404,
    "headers": { "content-length": "242", "etag": "\"<sha256:get-body>\"", "x-removed": null },
    "body": {}
  },
  "rules": { "body": "A JSON object; its members are not fixed yet." }
}
```

- `reason` (required): the decision behind the difference.
- `response.status`: replaces the recorded status.
- `response.headers`: each named header (lowercase) replaces the recorded one; `null` means the
  plugin sends no such header. Headers not named keep their recorded values.
- `response.body`, `bodyText`, `bodyBase64`: replace the whole recorded body; `noBody: true`
  means no body. At most one of them.
- `rules`: for a field the design and the decisions leave open (`status`, `body` or
  `headers.<name>`), the rule the replay checks instead of comparing it with the recorded value.
  A field never has both an exact intended value and a rule.

`pluginResponse` in `../../server/__tests__/jellyfin-golden-harness.js` applies `intended.response`
to a fixture's response, and the Node suite checks the format.

### The rewritten HLS master's ETag and length

The adapter rewrites every HLS master: its resource URLs point at the protocol's own
`/Playback/…` path with the play session. The plugin computes the answer's `Content-Length` and
`ETag` from the rewritten bytes, on GET and HEAD alike (by design):

- `Content-Length` is the rewritten manifest's length in bytes. A play-session proof is always 43
  characters, so the length is fixed (242 bytes in these fixtures).
- `ETag` is a strong ETag in Core's format: `"`, the lowercase hex SHA-256 of the exact rewritten
  bytes, `"`. The bytes hold the play-session proof, which depends on the plugin's signing key, so
  the fixture cannot hold the hex. `"<sha256:body>"` stands for the SHA-256 of the body this
  answer carries; `"<sha256:get-body>"` (on HEAD) for the SHA-256 of the body the same request
  answers as GET, which the replay sends right after the HEAD on the same adapter.
- `Last-Modified`, `Cache-Control`, `Accept-Ranges` and `Content-Type` stay as recorded.

Node keeps Core's ETag (which describes the manifest before the rewrite) on GET, and Core's length
and ETag on HEAD. The cases: `hls/master-from-play-session`, `hls/master-without-play-session`,
`hls/master-with-play-session`, `hls/master-emby`, `hls/direct-play-url-with-format` (GET) and
`hls/master-head`, `hls/direct-play-url-head-with-format` (HEAD). The Node suite fails if any
other case answers a 200 HLS master without this `intended` field.

### Other intended differences

- `system/unknown-route`: 404 with an empty JSON body `{}` (design, Limits and failures). Node
  answers 501.
- `items/scene-unknown`: 404 with an empty JSON body `{}`, the same as an unknown route (lead
  decision). Node answers 500.
- `playlists/image`: served by the plugin's playlist image route, which Node's generic image route
  shadows (by design). With no playlists in the dataset the playlist has no first scene, so
  the answer is 404 `{"error":"No image available"}`. Its `knownBroken` reason still applies.

## Recording

Re-record only for a deliberate change, and explain it in the commit:

```sh
JELLYFIN_GOLDEN_UPDATE=1 npx vitest run src/modules/jellyfin/server/jellyfin-velvet-fixture.test.js
```

The cases live in `../../server/__tests__/jellyfin-golden-cases.js`, the recorder and the fake Core in
`../../server/__tests__/jellyfin-golden-harness.js`.

The route-coverage check reads the live Express router's stack, and the stacks of any routers it
mounts under their mount paths, so RegExp routes and array paths count too (RegExp routes are
labelled in the harness, for example `/Videos/:itemId/stream.:format`). It fails when:

- the router serves a `METHOD path` no case is labelled with. `GET /_stats` is excluded by
  design, as the route object that answers `GET /_stats` (which must be a route of its own, not
  the catch-all); root-level dispatch lives in `src/server/server.js`, outside this router;
- a route uses `all()` alongside other methods;
- a case's `route` is not the route that answered its recorded request (placeholders filled from
  the dependencies' recorded answers), the first match in the router's stack as Express picks it.
  `playlists/image` is the one listed exception: it must be labelled
  `GET /Items/playlist-:playlistId/Images/:imageType`, and the earlier generic image route
  answers it, which its `knownBroken` reason and `intended` answer record.
