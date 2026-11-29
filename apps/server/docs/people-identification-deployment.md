# Optional people-identification deployment

People Identification is a first-party plugin, but it is not installed or enabled by default. It processes
biometric-derived data and remains fail-closed until an administrator installs the signed plugin, accepts its
privacy policy, installs its pinned model artifacts, and enables its required Core brokers.

The local inference worker uses YuNet for detection and SFace for embeddings. It receives image bytes over a
Unix socket; it receives no media paths, database credentials, catalog credentials, or network access. The
worker image and both model artifacts must be pinned by digest. The plugin repository's `models.json` is the
model identity and checksum contract.

## Prepare models

From the `velvet-plugins` repository, run:

```sh
node scripts/fetch-people-models.mjs
install -d -m 0750 ../velvet-server/data/velvet/extension-models/people-identification
install -m 0440 artifacts/people-identification/models/*.onnx \
  artifacts/people-identification/models/*.LICENSE \
  ../velvet-server/data/velvet/extension-models/people-identification/
```

Build or acquire the reviewed worker image, then set its immutable reference in
`VELVET_PEOPLE_INFERENCE_IMAGE`. For PostgreSQL, set `VELVET_PGVECTOR_IMAGE` to a reviewed immutable image
that includes pgvector. Existing PostgreSQL volumes must have `CREATE EXTENSION vector` applied by an
authorized database administrator; the init script only runs for a fresh volume.

Start the optional profile with both Compose files:

```sh
docker compose -f compose.yaml -f deploy/compose/people-identification.example.yaml up -d
```

The worker has no network namespace, runs read-only with all capabilities dropped, and is CPU/memory/PID
bounded. `/media` remains read-only. Models are mounted read-only from `/data`'s host-side deployment tree;
the only shared writable object is the Unix-socket volume. SQLite deployments use Core's embedded sqlite-vec
broker instead and do not need pgvector.

People Identification declares its owned state as sensitive. General installation backups omit its package
and biometric state. An administrator must use the extension-specific protected export and explicitly set
`includeSensitiveData=true`; protect that archive separately. Restoring that archive uses the matching
extension-specific restore operation with the same explicit `includeSensitiveData=true` confirmation. The
host validates the ZIP and restores both the installed extension's isolated workspace and its Core-brokered
vector namespace. A partial vector import is erased before the restore fails, and the plugin does not expose
another resource operation that can bypass the host-controlled confirmation.

Disabling the plugin stops new analysis. Uninstall must offer protected retention or permanent erasure of all
plugin-owned embeddings, clusters, models, and review evidence. Accepted Core catalog relationships remain
under human authority and are never silently removed.
