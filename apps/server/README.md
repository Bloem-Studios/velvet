# Velvet Server

Velvet Server is the self-hosted media library and playback backend for Velvet. It owns the
customer's library, metadata, source provenance, deduplication decisions, authentication, and
media delivery. Customer media and library data remain on infrastructure controlled by the
customer.

Velvet Server is part of the Velvet monorepo; see the repository root `README.md` to run it with the
Web app, and `LICENSING.md` for its licenses.

## Foundation status

The first slice establishes:

- a small Go service on PostgreSQL, the only database it supports;
- environment-based configuration with validation;
- graceful startup and shutdown;
- versioned database migrations and durable schema history;
- logical libraries containing multiple persisted filesystem, network, or object-store locations;
- deterministic migration of existing source-only databases into a protected default library;
- durable, cancelable filesystem scan jobs with bounded hashing workers and batched persistence;
- a shared durable job and reconnectable-event substrate with idempotency keys, parent/child work,
  bounded subtasks and errors, leases, retries, abandoned-worker recovery, and acknowledged
  cancellation; library scans project through this same lifecycle;
- incremental rescans that skip unchanged files and mark missing locations without deleting catalog data;
- separately bounded FFprobe inspection with durable technical metadata and safe failure records;
- exact-byte MediaBlob identity with source-specific FileLocation provenance;
- a canonical scene/edition/presentation/rendition graph reconciled from scan and inspection
  results, with path-safe availability reads and reviewable projection evidence;
- explainable client-capability playback planning across direct, remux, and transcode intents,
  including replica preference, safe executor fallback, and immersive or 2D VR view modes;
- library-scoped performers, studios, hierarchical tags, ordered groups, ranged scene markers,
  reverse navigation, provenance claims, and audited identity merges;
- private-by-default metadata providers with environment-backed secret references, bounded runs,
  deterministic explainable claim resolution, and reversible operator overrides;
- immutable filename and Auto Tag previews with versioned evidence, conflict review, and
  idempotent metadata-only apply jobs that preserve operator overrides and dedupe decisions;
- two-role OIDC authorization, bounded device-token scopes, immutable redacted command audit,
  correlation-safe structured HTTP logs, and independent component health;
- an OpenAPI contract and generated TypeScript reference SDK;
- an initial CI workflow and architectural invariants.

## Run locally

Go 1.27 or newer is required.

```sh
go run ./cmd/velvet-server
```

The server listens on `:8080` by default.

```sh
curl http://localhost:8080/healthz
curl http://localhost:8080/readyz
curl http://localhost:8080/api/v1/system/info
curl http://localhost:8080/api/v1/health
```

After adding filesystem locations to a library, start and inspect its background inventory through
`POST /api/v1/libraries/{libraryId}/scans`, `GET /api/v1/libraries/{libraryId}/scans/{scanId}`,
and `GET /api/v1/libraries/{libraryId}/files`.

Media managers and scripts trigger selective scans through
`POST /api/v1/libraries/{libraryId}/webhooks/library-change`, authenticated with the dedicated
`VELVET_AUTOMATION_DEVICE_TOKEN`. Send `{"event":"added","paths":["/downloads/Studio/Scene.mp4"]}`;
events are `added`, `upgraded`, `renamed` (send the new paths), `deleted`, `changed` and `test`.
An optional `idempotencyKey` (or `X-Webhook-ID` header) deduplicates repeat deliveries. Radarr,
Sonarr and compatible senders post their own webhook body with `?format=arr`.

Each path must resolve inside an enabled filesystem source. Selective scans do not mark unvisited
library files missing; a `deleted` path that is already gone is skipped until the next full scan.
Use `VELVET_WEBHOOK_PATH_MAPPINGS` when sender and Velvet see different paths, for example
`/downloads=/media,/incoming=/archive`. Each returned job tracks one path; inspection,
fingerprinting, artwork and metadata work continue asynchronously.

`POST …/webhooks/whisparr` and `VELVET_WHISPARR_PATH_MAPPINGS` are deprecated aliases for one
release: the route takes an *arr body and scans its first path; the old variable is read only when
the new one is empty.

Relational catalog identities are managed through
`/api/v1/libraries/{libraryId}/entities`; scene relationships and ranged markers use the bounded
`/api/v1/scenes/{sceneId}` subresources documented in the OpenAPI contract. OIDC identities map to
exactly `user` or `admin`: users can read the catalog, while writes require an admin. Device tokens
use explicit `catalog:read` and optional `catalog:write` scopes instead of human roles.

Administrative commands record an immutable attempt before dispatch and a success or failure result
in `/api/v1/audit/events`. Events retain a one-way identity-subject digest, role, stable route pattern, outcome, request ID, and timestamp;
they never retain request bodies, raw subjects, paths, titles, tokens, or media identifiers.

Metadata providers use `/api/v1/libraries/{libraryId}/metadata/providers`; competing values and
overrides use the selected entity's `/metadata` subresource. Provider API keys are saved encrypted
with `VELVET_METADATA_CREDENTIAL_KEY` or referenced by environment variable names beginning with
`VELVET_METADATA_`; the API never returns key values.
Outbound requests, draft data, and fingerprints are disabled when a provider is created and can
only be enabled through the authenticated, audited policy operation.

Velvet also retains layered duplicate evidence and review decisions. Explicit discovery can
identify exact replicas, likely remuxes, alternate encodes, and normalized logical-scene matches;
future fingerprint producers can append perceptual, audio, timeline, or segment evidence through
the same model. Reviews never delete or move files, and unchanged rediscovery does not reopen a
rejected or keep-separate pair.

Assisted curation is exposed through the bounded
`/api/v1/libraries/{libraryId}/assisted` subresources. Filename parsing and Auto Tag return an
immutable preview containing normalized claims, evidence, conflicts, counts, and explicit
consequences. Applying a reviewed preview creates an idempotent durable job; it can append metadata
claims and relationships but cannot move or delete files or submit data to an external provider.

Long-running operations are polled through `/api/v1/libraries/{libraryId}/jobs`; clients reconnect
to `/jobs/{jobId}/events?after={sequence}` with the last fully processed event sequence. The
bounded `/jobs/synthetic-media` operation exercises the same polling, event, subtask, result, and
cancellation contract used by production workers without reading or changing customer media.

Clients resolve playback through `POST /api/v1/scenes/{sceneId}/playback-plans`. The response keeps
canonical identity and projection/stereo facts intact while returning only opaque replica IDs,
delivery intent, executor fallback, and bounded reason codes. It never returns a source path and
does not execute or begin media delivery.

For the hardened, persistent container deployment, see [docs/deployment.md](docs/deployment.md).
The isolated rights-cleared public demo is documented in
[docs/demo-deployment.md](docs/demo-deployment.md).
The optional, permissioned out-of-process package boundary is documented in
[docs/extensions.md](docs/extensions.md); no extensions or personalization storage ship by default.

## Configuration

| Variable                        | Default     | Purpose                                                             |
| ------------------------------- | ----------- | ------------------------------------------------------------------- |
| `VELVET_HTTP_ADDR`              | `:8080`     | HTTP listen address                                                 |
| `VELVET_SHUTDOWN_TIMEOUT`       | `10s`       | Graceful shutdown deadline                                          |
| `VELVET_DATABASE_DRIVER`        | `postgres`  | Persistence driver: only `postgres` (`sqlite` and `mysql` are refused at startup) |
| `VELVET_DATABASE_DSN`           | `host=localhost port=5432 user=velvet dbname=velvet sslmode=disable` | PostgreSQL connection string, URL or keyword/value |
| `VELVET_REDIS_URL`              | empty       | Optional `redis://host:port` cache for provider search and lookup. `REDIS_URL` is accepted when this is empty. |
| `VELVET_LOG_LEVEL`              | `info`      | Log level: `debug`, `info`, `warn`, or `error`                      |
| `VELVET_FFPROBE_PATH`           | `ffprobe`   | FFprobe executable used only for technical metadata inspection      |
| `VELVET_FFPROBE_CONCURRENCY`    | `2`         | Bounded inspection workers, from 1 through 16                       |
| `VELVET_FFPROBE_TIMEOUT`        | `20s`       | Maximum runtime for one FFprobe inspection                          |
| `VELVET_FFMPEG_PATH`            | `ffmpeg`    | FFmpeg executable used for generated media                          |
| `VELVET_GENERATED_ASSET_DIR`    | `generated-assets` | Persistent generated-media root                           |
| `VELVET_RUNTIME_DIR`            | system temporary directory | Non-persistent staging and archive extraction root      |
| `VELVET_GENERATED_ASSET_TIMEOUT` | `30s`      | Whole-job generated-media deadline                                  |
| `VELVET_GENERATED_TRANSCODE_TIMEOUT` | `6h` | Whole-job cached-rendition deadline (maximum `24h`)                  |
| `VELVET_HARDWARE_DECODE_STALL_TIMEOUT` | `90s` | Longest one GPU-decoded sprite tile, preview or thumbnail may run (pHash frame grabs always decode on the CPU), from `10s` through `10m` and shorter than `VELVET_GENERATED_FINGERPRINT_TIMEOUT` and `VELVET_GENERATED_SEEK_TIMEOUT`; one that outlasts it is killed and redone in software, and hardware decoding on that GPU device pauses for 30 minutes (see the repository's `docs/operations/background-admission.md`) |
| `VELVET_PLAYBACK_FIRST_OUTPUT_DEADLINE` | `10s` | Startup stall window (`5s`–`5m`). Before publication a stalled hardware transcode restarts in software in the same session. If the viewer is already waiting at the end of the first published segment, Core uses the shorter of the startup and mid-stream windows and asks the client to replace the session. |
| `VELVET_PLAYBACK_STALL_WINDOW` | `30s` | Longest a hardware playback transcode may go without a new segment while a viewer waits at its live edge (`5s`-`10m`); a paused or seeked-back viewer is never counted. A stalled one is killed, its GPU paused, and the session ends with 409 `playback_restart_required` so the player starts a new session at its position |
| `VELVET_PLAYBACK_SOFTWARE_VR_MAX_WIDTH` | `2880` | Longer-edge cap of a software VR playback transcode, which is also held to the area of a 2:1 frame that wide (`960`-`8192`); flat video and derived 2D eyes are unchanged |
| `VELVET_PLAYBACK_SOFTWARE_PRESET` | `superfast` | x264 preset of a software playback transcode: `ultrafast`, `superfast`, `veryfast`, `faster` or `fast` |
| `VELVET_PLAYBACK_SOFTWARE_THREADS` | `0` | Thread budget of a software playback transcode, shared between decoder and encoder (`0`-`256`); `0` is every CPU the server may use |
| `VELVET_FINGERPRINT_LOW_PRIORITY` | `true`    | Runs every software FFmpeg a pHash starts (Stash's frame grabs, its accurate-seek fallback, the one-thread check on VR sources) at the lowest CPU priority through `nice -n 19` (and the idle I/O class through `ionice -c 3 -t` where present, which only BFQ honors), FFmpeg's arguments unchanged, so playback and other work go first; GPU decodes are unchanged. Without `nice` on the host the decodes run at normal priority (logged once); `false` restores normal priority. Give the server container a CPU weight (for example `cpu_shares`) rather than a hard `cpus` cap: under a hard cap low-priority decodes still use up the group's quota and playback is throttled with them (see `docs/media-fingerprints.md`). No pHash value changes either way (see `docs/media-fingerprints.md`) |
| `VELVET_FINGERPRINT_SLOW_SEEK_BUDGET` | `10m` | Longest the software accurate-seek fallback of one pHash may run, from `1m` through `1h`, and never past 15 seconds before the job's own deadline (one left less than a minute of that ends as the retryable `fingerprint_fallback_starved`, and the third such attempt in a row is deferred); a fallback still running then is killed and the pHash deferred as `fingerprint_deferred_slow_seek`, keeping any older value and retried after 6 hours, doubling up to 7 days |
| `VELVET_FINGERPRINT_WORKERS`    | `2`         | Concurrent pHash fingerprint jobs, from 1 through 16                |
| `VELVET_SOFTWARE_FINGERPRINT_WORKERS` | `1`   | How many of those may decode frames at once, from 1 through `VELVET_FINGERPRINT_WORKERS`; pHash frames always decode in software, and each job can use every CPU core |
| `VELVET_GENERATED_ASSET_WORKERS` | `4`        | Concurrent background thumbnail, preview, and caption jobs, from 1 through 16 |
| `VELVET_SPRITE_WORKERS`         | `2`         | Concurrent background sprite jobs, from 1 through 16; each decodes a whole video |
| `VELVET_STEREO_PREVIEW_EYE_SIZE` | `480`      | Width and height of each eye of a stereo VR scene's 3D preview, an even number from 128 through 960 |
| `VELVET_STEREO_PREVIEW_CROP_DEGREES` | `90`   | Angle, across and down, each eye's center crop covers in a 3D preview, from 30 through 180 |
| `VELVET_STEREO_PREVIEW_BACKLOG` | `8`         | 3D preview jobs the background walk keeps queued or running at once, from 0 (off) through 64 |
| `VELVET_STEREO_PREVIEW_WORKERS` | `1`         | 3D preview jobs that render at once, from 1 through 16, in their own lane so covers, previews and captions keep their workers |
| `VELVET_SEEK_VIDEO_WORKERS`     | `1`         | Concurrent seek video jobs (the full-length scrub preview DeoVR shows), from 1 through 4; each reads a whole video's keyframes, in its own background lane behind resource admission |
| `VELVET_PHASH_BACKFILL_WORKERS` | `4`        | pHash backfill jobs (recomputing stored pHashes under a newer recipe) that run at once while no media is streaming, from 1 through 16; the processing mode caps them at 1, 2 or 4 |
| `VELVET_PHASH_BACKFILL_STREAMING_WORKERS` | `1` | pHash backfill jobs that run at once while any media is streaming, from 0 (paused) through `VELVET_PHASH_BACKFILL_WORKERS` |
| `VELVET_PHASH_BACKFILL_DISCOVERY_INTERVAL` | `30s` | Per provider, the spacing between the metadata discoveries a changed backfilled pHash enrolls, from `1s` through `1h` |
| `VELVET_VR_TAG_NAMES` | `Virtual Reality,180°` | Comma-separated tag names (matched by name or alias, on the name match key) that make a scanner-managed scene VR when its frame is 2:1 or square; set it empty to turn the tag rule off |
| `VELVET_METADATA_WORKERS`       | `2`         | Concurrent background scene matching and refreshes, from 1 through 8; with the people workers and 2 interactive refreshes it must fit the provider plugin's `maxConcurrentTasks`. These pools, not the processing intensity or the GPU/CPU pause, bound metadata lookups |
| `VELVET_PEOPLE_METADATA_WORKERS` | `2`        | Concurrent background performer and studio refreshes, from 1 through 8 |
| `VELVET_JOB_RETENTION_DAYS`     | `30`        | Days finished jobs and per-run metadata provider history are kept; `0` keeps them indefinitely |
| `VELVET_BOOTSTRAP_DEVICE_TOKEN` | empty       | Optional 32+ character bootstrap device credential                  |
| `VELVET_BOOTSTRAP_DEVICE_TOKEN_SCOPES` | empty | Comma-separated `catalog:read`/`catalog:write`; read-only by default |
| `VELVET_AUTOMATION_DEVICE_TOKEN` | empty | Dedicated 32+ character webhook token with only `scan:trigger` access |
| `VELVET_WEBHOOK_PATH_MAPPINGS` | empty | Comma-separated absolute sender-to-Velvet `source=destination` prefixes (deprecated alias: `VELVET_WHISPARR_PATH_MAPPINGS`) |
| `VELVET_PERSONALIZATION_PIN`    | empty       | Optional deployment-wide personalization PIN (1-64 printable characters) clients ask for before switching personalization back on; a deterrent, not access control. Only a keyed digest stays in memory |
| `VELVET_PERSONALIZATION_PIN_FILE` | empty     | Absolute path to a file holding the PIN instead (a container secret, for example); surrounding whitespace is ignored. Setting both, or an empty file, fails startup. Preferred: the plain variable is removed from the process environment once read, but the file never enters it |
| `VELVET_WEB_GATEWAY_PEERS`      | empty       | IP addresses, CIDR prefixes or DNS names of the Velvet Web gateway as this server sees it; its requests are not charged to the per-address personalization PIN budget (the gateway limits each browser). Forwarded headers are never trusted |
| `VELVET_OIDC_ISSUER`            | empty       | HTTPS issuer; loopback HTTP is accepted only for local development  |
| `VELVET_OIDC_CLIENT_ID`         | empty       | OIDC audience; required together with `VELVET_OIDC_ISSUER`          |
| `VELVET_OIDC_ADDITIONAL_CLIENTS` | `[]` | Server-only JSON array of additional `{ "issuer": "https://...", "client_id": "..." }` pairs; every pair is verified independently and must share the primary subject namespace |
| `VELVET_DEPLOYMENT_MODE`        | `production` | Runtime identity: `production` or explicitly isolated `demo`       |
| `VELVET_DEPLOYMENT_ID`          | empty       | Required public-safe instance ID in demo mode                        |
| `VELVET_DEMO_DATA_ROOT`         | empty       | Isolated mutable root containing the demo database socket and generated data |
| `VELVET_DEMO_CORPUS_MANIFEST`   | empty       | Absolute approved rights-manifest path; demo mode only               |
| `VELVET_DEMO_CORPUS_ROOT`       | empty       | Absolute read-only corpus root; demo mode only                        |

Velvet Core requires PostgreSQL and migrates it automatically. SQLite and MySQL support have been
removed: `VELVET_DATABASE_DRIVER=sqlite` or `mysql`, or a DSN naming an SQLite file, fails at
startup with how to move. [Moving an SQLite installation](docs/deployment.md#moving-an-sqlite-installation)
covers existing SQLite data. Migrations hold a transaction-scoped advisory lock, so replicas sharing
one database never race schema changes.

## Verify

```sh
make check
```

This verifies the Go server, exercises the TypeScript SDK against a real local server, and compiles
generated Swift and Kotlin clients against one shared scene fixture. The tests need PostgreSQL:
`make test`, `make sdk-check` and `make check` start a throwaway PostgreSQL 18 container (`scripts/test-postgres.sh`, pinned by digest)
(Docker is required) unless `VELVET_TEST_POSTGRES_ADMIN_DSN` already names a server. Every test
gets its own database, cloned from a migrated template and dropped when it ends. To run `go test`
directly against the same container:

```sh
./scripts/test-postgres.sh run go test ./internal/storage/...
```

## API and SDK

The public contract lives in `api/openapi.yaml`. The first generated reference client is in
`sdk/typescript`:

```sh
npm --prefix sdk/typescript install
npm --prefix sdk/typescript run check
```

Official clients should consume the generated contract instead of copying request and response
models by hand.

Swift, Kotlin, and C# generation and the API compatibility policy are documented in
[docs/sdk.md](docs/sdk.md).

Deleting a library source removes only Velvet's source configuration record. It never deletes
files or objects from the configured source location. A library must be empty before it can be
deleted, and the compatibility default library is retained for older clients.

## License

Velvet Server is licensed under the GNU Affero General Public License v3.0 only
(`AGPL-3.0-only`). The public API schema, SDKs, and example extensions are licensed under
Apache 2.0; documentation is CC BY 4.0; and demo-corpus assets retain the per-asset licenses
recorded in the corpus manifest (CC0 and CC BY 3.0). See
[LICENSING.md](LICENSING.md) for the controlling path-level policy and third-party exclusions.
