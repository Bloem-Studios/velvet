# Release checks

## Production (read-only)

Run `node deploy/compose/smoke.mjs` with `SMOKE_BASE_URL`, `SMOKE_SCENE_ID`, and optionally
`SMOKE_LIBRARY_ID` and `SMOKE_AUTH_COOKIE` supplied through the environment. Choose an existing
scene with ready artwork and available media. The default mode only GETs `/healthz`, the scene,
its artwork and the first 64 KiB of its original rendition. It validates image signatures, content
types, byte bounds, HTTP 206 and Content-Range. This checks transport, **not browser decoding**.
It creates no playback sessions, libraries, sources, scans, metadata jobs, or artwork.

`SMOKE_VERIFY_ONLY=true` forces read-only mode even if fixture variables are present. Authentication
is restricted to the configured origin; redirects and cross-origin media are rejected. Error response
bodies and credentials are never logged. Each request/body has a 10-second deadline; JSON is bounded
to 1 MiB, artwork to 4 MiB, original media to 64 KiB. Missing artwork or media fails visibly instead
of silently generating replacements. Direct-original checks need download permission.

## Disposable fixture workflow

`deploy/compose/run-smoke.sh` requires `SMOKE_FIXTURE_MEDIA_PATH` pointing to a dedicated directory
containing only synthetic/rights-cleared video and a `.velvet-smoke-fixture` marker. Do not point this
at a customer's library. It overrides the media mount, uses a fresh temporary data root and unique
Compose project, then removes only those disposable resources on exit.

The workflow first runs isolated provider-candidate and durable-job-recovery regression tests. It then
creates a fixture library, scans synthetic media, generates/binds a scene cover, verifies artwork bytes
and HLS manifest/segment delivery, takes a fixture backup, restarts services, and runs the strictly
read-only check against the same scene. Provider tests use synthetic HTTP responses, not real provider
accounts. Job recovery tests exercise persisted jobs and restart/recovery logic, not a production kill.
The HLS check is transport-level; release browser testing should still verify playback and seeking.

Direct fixture mutations require BOTH `SMOKE_FIXTURE_MODE=isolated` and
`SMOKE_FIXTURE_ACK=disposable-database-and-media`. Never set these on a production verification task.
Failed fixture runs are safely disposable; no automatic restoration of production data is included.

## Proof and rollout

Record commit, schema version, tests, image tags and checks run. This change adds scan counter columns;
take and verify a catalog backup before deployment. Older servers reject the newer schema: rollback
requires a compatible build or an explicitly approved backup restore, never an in-place blind downgrade.
Local synthetic tests do not constitute a production deployment or a passed Docker/browser smoke run.
