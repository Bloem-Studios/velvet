# Managed artwork storage

Velvet can keep new managed files on its local filesystem (the default) or in a private,
operator-controlled S3-compatible bucket. This does **not** move PostgreSQL or create another
library. Managed storage is separate from the media locations that scanners walk.

## What moves

- Downloaded provider originals, including scene covers and performer/studio artwork.
- Durable generated thumbnails, previews, scrubber sprites/VTT, heatmaps, fingerprints and
  supported generated video outputs.

Provider claims, titles, tags, relationships, job state and storage references remain in SQL.
Original scanned videos, playback-session segments, processing scratch, backups, exports and
plugin-owned models/evidence retain their existing storage. S3 scanning and backup uploads are
not part of this feature.

There is no new Web credential form: this first implementation is server-configured. Web and
native clients keep their existing authenticated Velvet URLs. Objects are streamed through
Velvet, not exposed through public buckets or long-lived presigned links.

## Configuration

| Server variable | Meaning |
| --- | --- |
| `VELVET_ASSET_STORAGE` | `local` (default) or `s3`; selects new writes. |
| `VELVET_S3_BUCKET` | Existing private bucket, required for S3. |
| `VELVET_S3_REGION` | Signing region, required when a bucket is configured. |
| `VELVET_S3_ENDPOINT` | Optional HTTPS endpoint for a compatible service. Empty selects AWS S3. |
| `VELVET_S3_PREFIX` | Optional clean object-key prefix, without leading/trailing slash. |
| `VELVET_S3_PATH_STYLE` | `true` for services requiring path-style requests; default `false`. |
| `VELVET_S3_ALLOW_HTTP` | Default `false`; only opt in on a deliberately trusted private/test network. |

The server uses the AWS SDK credential chain, including instance/workload roles, a protected
shared credentials file, or server-only `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` and optional
`AWS_SESSION_TOKEN`. These are storage credentials, **not** the user's OIDC credentials. Do not
set them in browser-build variables. Generic AWS SDK endpoint overrides do not override Velvet's
validated endpoint setting.

The target identity includes endpoint, region, bucket and prefix. Changing these does not migrate
files: existing references fail closed until the original configuration is restored. One S3
target is supported per server. Demo deployments reject S3 configuration to preserve isolation.

## Compose example

From `apps/server`, use the optional overlay with the normal deployment:

```sh
docker compose -f compose.yaml -f deploy/compose/storage-s3.example.yaml up -d
```

This is an operator command, not a migration step. Set the variables above plus
`VELVET_S3_CREDENTIALS_FILE` to an absolute path to a protected, AWS-format credentials file.
The overlay mounts it only in `velvet-server`. The file must be readable by the configured server
UID; do not make it world-readable. For role-based credentials, use an operator-owned overlay
without the shared-credentials-file mount. Keep connection configuration and secrets backed up
separately from public deployment examples.

Example non-secret configuration for the overlay:

```dotenv
VELVET_ASSET_STORAGE=s3
VELVET_S3_BUCKET=your-private-artwork-bucket
VELVET_S3_REGION=us-east-1
VELVET_S3_PREFIX=velvet
# For compatible services only:
# VELVET_S3_ENDPOINT=https://objects.example.net
# VELVET_S3_PATH_STYLE=true
VELVET_S3_CREDENTIALS_FILE=/secure/velvet/s3-credentials
```

The base `.env` file alone does not enable the overlay. No changes to Web login, reverse-proxy
routing, or published ports are needed. Keep local data mounts: legacy artwork and playback
scratch still use them.

## Bucket permissions and compatibility

Enable public-access blocking and encryption at the storage service. Grant the server
`s3:GetObject` and `s3:PutObject` only on its object prefix, plus `s3:ListBucket` on the bucket.
The latter is needed for `HeadBucket` and to distinguish missing objects from denied access.
Velvet does not require delete or bucket-creation permissions. Add the corresponding KMS
permissions if the bucket requires a customer-managed KMS key.

The service must support SigV4, conditional `PutObject` (`If-None-Match: *`), SHA-256 upload
checksums, object metadata, `HeadObject`, `HeadBucket`, and ETag-pinned ranged `GetObject`.
“S3-compatible” implementations differ: validate the chosen endpoint with a disposable fixture
before enabling it on a production server. The automated tests use an in-process S3 HTTP fixture,
not a live AWS or vendor certification run.

This slice uses single-object uploads: generated objects above **5 GiB** fail explicitly and
are not marked ready. Multipart uploads are future work. Provider-image downloads/materialization
are bounded to at most **64 MiB** (the existing import default is 16 MiB). Processing uses the
existing worker limits and job deadlines. Size the runtime volume for configured concurrency;
temporary materializations are removed on success, failure and cancellation.

## Reliability, switching and backups

Uploads use immutable digest-based keys, server-validated SHA-256 checksums, and a verification
HEAD before committing a ready SQL record. Retries reuse a verified object; conditional writes
handle competing workers. A failed SQL commit never deletes published remote bytes, since the
commit may have succeeded despite a lost response. Unreferenced objects are retained; there is
no automatic garbage collection in this slice.

Reads preserve existing authorization, private caching, range requests and conditional responses.
Network/credential/bucket errors return a retryable delivery-unavailable response without
rewriting ready asset state or treating files as missing. A confirmed missing individual object
retains the existing repair policy; passive hover previews do not enqueue repair work.

Enabling S3 affects **new** publications. Existing local originals and generated assets remain
readable in place. To switch new writes back, set `VELVET_ASSET_STORAGE=local` while retaining the
same S3 connection settings/credentials for previously stored objects. Do not remove either
storage location until a separately verified migration has completed. No automatic migration
or deletion occurs.

SQL and object bytes must both be backed up. Existing Velvet filesystem backup/export workflows
do not include remote object bytes: use bucket replication/versioning/backups as appropriate,
and retain immutable referenced versions long enough to cover database restore points. Do not
apply expiry rules that delete objects still referenced by the catalog.

Implementation references: [AWS SDK endpoint configuration](https://docs.aws.amazon.com/sdk-for-go/v2/developer-guide/configure-endpoints.html),
[PutObject](https://docs.aws.amazon.com/AmazonS3/latest/API/API_PutObject.html), and
[GetObject](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html).
