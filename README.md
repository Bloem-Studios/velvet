# Velvet

Velvet is a self-hosted player for your own video library. You run it on your own hardware, point
it at media you already have, and watch in a browser, on a TV or in a VR headset. Velvet never
hosts, provides or links to content: it only organizes and plays what is already on your disks.

**Status: early pre-release.** Expect rough edges and breaking changes between releases. Testers
are very welcome: see [Contributing](CONTRIBUTING.md) for how to report what you find.

## Features

- Scans your folders and identifies scenes by fingerprint (pHash, OSHash and MD5, compatible with
  Stash), then fills in metadata from providers you enable, such as StashDB and ThePornDB.
- Browses by scene, performer, studio, tag and gallery, with search, saved searches and
  recommendations.
- Plays in the browser with adaptive streaming and on-the-fly conversion, and VR video in the
  DeoVR app.
- Signs in through your own OIDC provider, with administrator and viewer roles.
- Optional hardware acceleration on NVIDIA, AMD, Intel, Apple and ARM GPUs, with software as the
  fallback.
- Plugins for metadata providers and user data, in a sandbox.
- Backups and restores of the whole installation from the command line.

## Requirements

- A Linux host (amd64 or arm64) with Docker Engine and the Compose plugin. Other OCI runtimes with
  Compose support work too.
- An OIDC identity provider you control, such as Authentik, Pocket ID, Authelia, Keycloak or
  Kanidm, and a reverse proxy with HTTPS in front of Velvet (Traefik, Caddy or nginx).
- Your media in a directory the host can read. Velvet only reads it.
- Optional: a GPU for hardware decoding and encoding.

## Quick start

The stack in [`deploy/compose`](deploy/compose/README.md) runs the published images
`ghcr.io/velvet-project/velvet-server` and `ghcr.io/velvet-project/velvet-web` (amd64 and arm64),
with PostgreSQL and Valkey beside them.

1. **Get the stack and generate its secrets.**

   ```sh
   git clone https://github.com/Velvet-Project/velvet.git
   cd velvet
   scripts/generate-secrets.sh
   ```

   This creates `deploy/compose/.env` (mode 600) from `deploy/compose/.env.example` and fills every secret
   with an independent random value. Run it again at any time: it never overwrites a value you set.
   Keep a copy of `.env` somewhere safe; some of its keys cannot be recovered.

2. **Edit `deploy/compose/.env`.** At least:
   - `VELVET_VERSION`: the release to run (`v0.1.0-beta.1`);
   - `VELVET_MEDIA_PATH`: your media directory, and `VELVET_DATA_PATH`: where Velvet keeps its own
     data (neither inside the other), plus `PUID`/`PGID`, the user that owns the data directory;
   - `VELVET_PUBLIC_URL`: the `https://` address people will open;
   - `VELVET_OIDC_ISSUER`, `VELVET_OIDC_CLIENT_ID` and `VELVET_OIDC_CLIENT_SECRET` (next step);
   - how your reverse proxy reaches Velvet: `COMPOSE_FILE=compose.yaml:compose.proxy.yaml` with
     `VELVET_PROXY_NETWORK` for a proxy in Docker, or `compose.yaml:compose.loopback.yaml` for a
     proxy on the host, and `VELVET_WEB_BEHIND_PROXY=true`.

3. **Set up sign-in** in your OIDC provider: a confidential client with the redirect URI
   `<VELVET_PUBLIC_URL>/auth/callback`, and a `roles` claim holding `admin` (or `user` for viewers)
   in **both the access token and UserInfo**. The
   [provider guides](apps/web/docs/oidc-providers.md) cover Authentik, Pocket ID, Authelia,
   Keycloak and Kanidm.

4. **Check and start.**

   ```sh
   cd deploy/compose
   ./preflight.sh
   docker compose pull
   docker compose up -d --wait
   ```

5. **Add a library.** Sign in as an administrator, open **Administration**, create a library, add
   a location under `/media` (your media directory as the container sees it) and press **Scan**.
   Velvet fingerprints the files in the background; to fill in metadata, enable a provider under
   Administration and add its API key.

[`deploy/compose/README.md`](deploy/compose/README.md) is the full reference: reverse proxies and CDNs,
client addresses, custom branding and building the images yourself.

### GPU acceleration (optional)

The stack is software-only by default. For an Intel or AMD GPU, add `compose.gpu.yaml` to
`COMPOSE_FILE` and set `VELVET_RENDER_DEVICE` and `VELVET_RENDER_GID` in `.env`; the comments in
[`deploy/compose/compose.gpu.yaml`](deploy/compose/compose.gpu.yaml) explain how to find them. NVIDIA GPUs use
the NVIDIA Container Toolkit; see
[`apps/server/deploy/compose/accelerators.md`](apps/server/deploy/compose/accelerators.md). Velvet
uses a GPU only after it proves the GPU works, per device, and falls back to software otherwise;
`/api/v1/system/media-capabilities` shows what it found.

### Upgrades

1. Back up (below).
2. Set `VELVET_VERSION` in `deploy/compose/.env` to the new release and read its release notes.
3. Run `scripts/generate-secrets.sh` (it only adds secrets a new release needs) and
   `deploy/compose/preflight.sh`.
4. `docker compose pull && docker compose up -d --wait` in `deploy/compose`. The server migrates its
   database on start.

### Backups

`velvet-server backup create <library-id> --encrypt` writes a checksummed backup of the database,
catalog and installed plugins under `$VELVET_DATA_PATH/backups`, encrypted with
`VELVET_BACKUP_ENCRYPTION_KEY`. Run it with the server image, from `deploy/compose` (`<library-id>` is
the library's ID, as `GET /api/v1/libraries` lists it):

```sh
docker compose run --rm velvet-server backup create <library-id> --encrypt
```

Restores are two-step (plan, then apply). See
[Installation backup and restore](apps/server/docs/deployment.md#installation-backup-and-restore).
Keep `.env` with your backups: without `VELVET_BACKUP_ENCRYPTION_KEY` an encrypted backup cannot
be restored, and without `VELVET_METADATA_CREDENTIAL_KEY` saved provider API keys cannot be read.

## Repository layout

- [`apps/server`](apps/server): the Go server: catalog, scanning, storage, metadata, playback,
  plugins and the API.
- [`apps/web`](apps/web): the browser app, the Node gateway, protocol adapters (DeoVR and Jellyfin clients) and TV mode.
- [`deploy/compose`](deploy/compose): the self-hosting compose stack, preflight and smoke test.

The native apps and the first-party plugins live in their own repositories.

## Building from source

```sh
npm --prefix apps/web install
make check
```

`make check-container` runs the same gate in Debian containers, the way CI does. Use
`make sdk-sync` after changing the OpenAPI contract. `deploy/compose/build-local-images.sh` builds both
images from a clean checkout; the published server image bundles the first-party plugins, and a
build without the plugins repository uses `--build-arg BUNDLED_PLUGINS=optional`, which leaves them
out and changes nothing else.

## Contributing, security and licenses

- [CONTRIBUTING.md](CONTRIBUTING.md): bug reports, questions, building and testing, and the
  [Contributor License Agreement](CLA.md).
- [SECURITY.md](SECURITY.md): report vulnerabilities privately.
- [LICENSING.md](LICENSING.md): the server and Web app are `AGPL-3.0-only`; the API
  specification and SDKs are `Apache-2.0`; documentation is `CC-BY-4.0`; bundled third-party
  components, including FFmpeg, keep their own licenses.
