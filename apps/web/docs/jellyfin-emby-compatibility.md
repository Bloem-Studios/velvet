# Jellyfin and Emby compatibility

The bundled Jellyfin/Emby protocol plugin is optional and disabled by default. When enabled, its
catalog reads use Velvet's versioned canonical HTTP API. It does not query Stash GraphQL.

## Client sign-in

Clients sign in with a device token created under Settings → Devices (see
[device-tokens.md](device-tokens.md)).

- Send the username and the code to `POST /Users/AuthenticateByName` as `Username` and `Pw`. A
  pasted `username:code` in `Pw` also works.
- The returned `AccessToken` is that `username:code` credential. Clients send it as
  `X-Emby-Token`, `X-MediaBrowser-Token`, or `Authorization: MediaBrowser Token="..."`.
- Revoking the device token makes the next request return `401`; only catalog reads can outlive it,
  by the 10-second verification cache.
- When device-token storage is unavailable, requests return `503`, not `401`.
- Repeated invalid tokens on any endpoint return `429 {"error":"TooManyRequests"}` with
  `Retry-After` (see "Failed attempts" in [device-tokens.md](device-tokens.md)).
- DeoVR-scoped tokens are rejected.
- The plugin uses the gateway's authentication mode. Until the gateway configures it at startup,
  every authenticated endpoint returns `503`.

The plugin also answers at the bare server origin (`http://host:3000/System/Info/Public`). That
root dispatch handles only the Jellyfin API surface and never shadows Web routes. The in-app
Jellyfin login page keeps the access token in `sessionStorage` only.

## Server-only configuration

- `VELVET_SERVER_URL` is the private Velvet Server origin.
- `VELVET_SERVER_CATALOG_TOKEN` is a server-only bearer credential with catalog-read authority.
  It must never use a `VITE_` prefix or be sent to a protocol client.
- `VELVET_PROTOCOL_SERVICE_TOKEN` is a distinct server-only bearer credential with only
  catalog-read and media-download authority. It authorizes Velvet playback plans, opaque HLS
  resources, revocation, and—when enabled—original downloads. Never reuse the catalog token.
- `VELVET_LIBRARY_ID` optionally selects one canonical library. If it is empty, the first visible
  library is selected.

Legacy numeric Stash scene IDs are accepted only as aliases. Velvet resolves them through the
`stash` alias namespace and all protocol responses use the canonical scene UUID.

## Deliberate protocol fallbacks

The adapter never invents source paths or returns upstream credentials. Fields without a canonical
equivalent use these stable fallbacks:

- Scene descriptions and release dates are empty until canonical scene metadata exposes them.
- Entity images are omitted until canonical entity artwork is available.
- Random and protocol-specific sort modes fall back to Velvet's stable catalog order.
- Name-only genre filters are not applied; clients should use the stable tag ID returned by Velvet.
- Media URLs remain plugin-owned opaque routes backed by owner-bound Velvet HLS sessions. Clients
  cannot submit or discover source paths.
- Original downloads remain disabled unless `JELLYFIN_ENABLE_DOWNLOADS=true`; enabled downloads
  stream through Velvet's separately authorized original-delivery seam with byte-range support.

The disabled plugin does not participate in Core readiness. Enabling it without its server-only
catalog credential fails closed during plugin loading.
