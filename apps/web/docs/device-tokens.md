# Media player credentials (device tokens)

Media player credentials let clients that cannot complete a browser OIDC login use Velvet:
Jellyfin/Emby players and DeoVR. A signed-in user creates them under Settings → Devices. Velvet
Server owns them; the Web gateway stores none.

## Credential

- A credential is a username plus a 12-character code (`xxxx-xxxx-xxxx`, case-insensitive). The
  username is chosen by Velvet Server and shared by every credential of the account; the code is
  shown once at creation.
- Settings → Devices calls `listDeviceCredentials`, `createDeviceCredential` and
  `revokeDeviceCredential` (`/api/v1/account/device-credentials`) through the generated SDK and
  the browser gateway, as the signed-in user. A device credential cannot manage credentials.
- Velvet Server stores a keyed digest only, applies the limits (20 general credentials for up to
  365 days, default 180; 3 DeoVR credentials for up to 30 days), records last use at most once a
  minute, and revalidates the owner on every use. See
  `apps/server/docs/deployment.md` → "Media player credentials" for the security model.
- Players sign in with the username and the code as the password (Jellyfin `AuthenticateByName`,
  DeoVR's login form), or present `username:code` as their token.

## Pairing

Settings → Devices also shows *Pair a device* (`createDevicePairingCode`: a one-time code valid for
15 minutes, entered as the password with any username), *Approve a TV code* (`approveQuickConnect`:
the six digits a player shows after choosing Quick Connect) and *Sign out everywhere*
(`revokeAllDeviceCredentials`). A paired player holds its own token from Velvet Server; Velvet
Server's Jellyfin protocol host (a later release) accepts it, not the gateway adapters. The gateway
budgets approvals per client address (`deviceApproval` admission, 30 per 15 minutes); Velvet Server
budgets them per account. Administration → Media players lists and removes every account's players
(`listAllDeviceCredentials`, `adminRevokeDeviceCredential`).

## How the adapters use it

`src/server/core-device-credentials.js` verifies a player's credential by calling
`GET /api/v1/account/device-credentials/current` with `VELVET_PROTOCOL_SERVICE_TOKEN` and three
headers: `Velvet-Device-Credential` (base64 of `username:code`), `Velvet-Device-Protocol`
(`jellyfin`, `deovr` or `browser`) and `Velvet-Device-Source` (the player's address). Velvet
Server accepts those headers from no other identity.

- The adapters then add the same headers, plus `Velvet-Device-Class: protocol`, to the
  user-scoped calls they make for the player: playback plans, session manifests and resources,
  timed-action scripts, session revocation and scene artwork (Jellyfin, the DeoVR stream, HLS,
  script and artwork routes, and Hub playback for a header-authenticated player). Velvet Server
  runs them as the credential's owner, with the owner's client policy (a `protocol` device-class
  rule and the image rules included) and playback sessions, and checks revocation, expiry and the
  owner on each call. Catalog listings keep the adapters' catalog token.
- Players never download originals: the Jellyfin download route answers `403` to a player even
  with `JELLYFIN_ENABLE_DOWNLOADS=true`, because the protocol service token's download authority
  must not stand in for the owner's (no Core download flow is authorized for a player yet).
- A successful verification is reused for 10 seconds so a burst of image and segment requests
  does not verify each one. User-scoped calls still carry the credential, so revocation stops
  playback at once; only catalog reads can outlive it by those 10 seconds.
- DeoVR media URLs carry a 6-hour HMAC grant (keyed by `VELVET_DEVICE_TOKEN_SECRET`). A grant
  for a player carries its credential sealed with AES-256-GCM, never in the clear; every media
  request opens it and verifies it through Velvet Server again.
- With authentication disabled (development) every protocol resolves to the development user and
  nothing is verified.

## Failed attempts

Two layers throttle wrong credentials.

- Velvet Server's budgets are the authoritative ones: within 15 minutes, 20 wrong guesses from
  one player address, or 10 for one username from one address, block that address; 50 wrong
  guesses for one username from at least 5 addresses refuse further wrong guesses for it while
  valid ones keep working. It audits each exhausted budget with an opaque key.
- Only wrong guesses count. Velvet Server tells the gateway (never the player) when a credential
  exists but cannot be used (`device_credential_unusable`: revoked, expired, owner gone, another
  protocol's) and when it cannot verify at all (`503`); neither is counted anywhere, so a revoked
  player retrying behind a household's address does not lock out the other players there.
- The gateway's Device Identity keeps the same budgets as a pre-filter that spares Velvet Server
  requests from a client already refused, counting only guesses Velvet Server confirmed.
- The player address is derived like the personalization PIN limiter's (`client-address.js`): the
  socket address, IPv4-mapped addresses as IPv4, IPv6 as its /64, and `X-Forwarded-For` only when
  the gateway trusts its peer: any peer with `VELVET_WEB_BEHIND_PROXY=true` (the reverse proxy; set
  it only when Web's port is reachable only by the proxy, since every direct peer is trusted), or
  a peer listed in `VELVET_WEB_TRUSTED_PROXIES`; with `VELVET_WEB_PROXY_SECRET_FILE` set, only on
  a request that carries the proxy's hop value as well. It is read from the right, skipping listed
  addresses (CDN egress ranges), never by hop count, which a client could spoof.
- Blocked requests get `429` with `Retry-After` in each protocol's shape: header API
  `{"code":"device_auth_throttled"}`, Jellyfin/Emby `{"error":"TooManyRequests"}`, DeoVR
  `{"authorized":"-1","scenes":[]}`.

## Availability

Without `VELVET_SERVER_URL` and `VELVET_PROTOCOL_SERVICE_TOKEN`, or while Velvet Server cannot be
reached, player sign-in fails closed: Jellyfin/Emby and header-authenticated requests answer
`503` (not `401`, so clients keep their stored credential) and DeoVR answers `503`. Velvet Server
answers `503 device_credentials_unavailable` to Settings → Devices when it has no
`VELVET_DEVICE_CREDENTIAL_KEY`.

## Upgrading: every player pairs again

The Valkey tokens (`velvet:device-token:*`) are not migrated. After the upgrade each user adds
their players again under Settings → Devices and signs them in with the new username and code.

- `/api/device-tokens*` answer `410 {"code":"device_tokens_replaced"}` with a "pair again"
  message, so an older open tab or a script gets a clear answer.
- `VELVET_REVOKE_DEVICE_TOKENS_ON_LOGOUT=true` keeps its meaning: see below.
- Opening a scene in DeoVR uses Velvet Server's external playback for the DeoVR target (the
  scene page's external playback actions), a short-lived scene-scoped grant, instead of a
  per-browser DeoVR credential. A browser that still holds the old cached credential
  (`velvet.deovr.credential`) keeps an inert value: nothing reads it. (The helper that deleted it
  went with the `/vr` headset pages.)
- The leftover Valkey keys are inert and can be deleted:
  `valkey-cli --scan --pattern 'velvet:device-token:*' | xargs valkey-cli del`.

## OIDC back-channel logout

`POST /auth/backchannel-logout` ends browser sessions. With
`VELVET_REVOKE_DEVICE_TOKENS_ON_LOGOUT=true` a verified token that names a user (`sub`) is also
relayed, exactly as received, to Velvet Server (`revokeDeviceCredentialsOnLogout`, with the
protocol service token). Velvet Server verifies the token itself and revokes the player
credentials of the account its issuer and subject name; the gateway cannot name an account. The
provider must sign logout tokens with a JWKS key (Velvet Server refuses HS256 ones), and Velvet
Server must know the Web client id (`VELVET_OIDC_LOGOUT_CLIENT_ID` when it differs from
`VELVET_OIDC_CLIENT_ID`; see `apps/server/docs/deployment.md`). If Velvet Server does not confirm,
the logout answers `400` so the provider retries; a token Velvet Server already handled counts as
done. With the setting off nothing is relayed. A sid-only token never revokes players. Velvet Server also revokes an owner's
credentials when the owner signs in without a Velvet role, stops them once the owner has not
signed in for `VELVET_DEVICE_OWNER_REVALIDATE_DAYS`, and an administrator can revoke an account's
credentials directly. Every request must carry a `logout_token`
that names the user (`sub`) or provider session (`sid`), was issued within the last 10 minutes,
has a `jti` no gateway instance has claimed (one atomic `SET NX EX` in Valkey, released only by
the instance that owns the claim, with compare-and-delete, when a later step fails; a Valkey error
during the claim refuses the logout and drops the instance's local reservation, so the provider's
retry is not mistaken for a replay; a release on a dropped connection fails safely and leaves the
claim to expire), and verifies against the provider's JWKS or `OIDC_CLIENT_SECRET`
(HS256/384/512); otherwise it answers `400` and touches nothing. A `sub` token ends every browser
session of that user, a `sid` token exactly the sessions signed in under that provider session.
**Authentik:** point the provider's back-channel logout URL to
`https://<velvet-web>/auth/backchannel-logout` and select a signing key (without one Authentik
signs with the client secret, so `OIDC_CLIENT_SECRET` must match it).
