# Scan timing baseline

`cmd/velvet-scan-baseline` measures how long scanning and fingerprinting take, on PostgreSQL, against a generated fixture library. It writes a JSON result recording the host, the FFmpeg build and the settings, so scan and matching changes can show before and after numbers from the same harness. It is a measurement tool only: it runs the unmodified server and changes no server behavior.

Fingerprint parity still comes first (see [Media fingerprints](media-fingerprints.md)). A faster run is only an improvement if the stored pHash, OSHash, MD5 and SHA-256 values are unchanged. The harness checks that on every run (see [Fingerprint parity guard](#fingerprint-parity-guard)).

## Running it

```sh
make scan-baseline                                   # from the repository root
make scan-baseline ARGS="-compare .tmp/scan-baseline/<earlier>.json"
scripts/perf/scan-baseline.sh -reps 5 -files 32       # flags pass straight through
go run ./cmd/velvet-scan-baseline compare a.json b.json   # compare two results, no run
```

It needs Go, FFmpeg and FFprobe. For PostgreSQL the script uses `VELVET_TEST_POSTGRES_ADMIN_DSN` when that is set. Otherwise it starts a disposable PostgreSQL 18 container (pinned by digest) through Docker and removes it afterwards. Each repetition gets a fresh database, which is dropped afterwards. With no administrator DSN and no Docker, the result records PostgreSQL as `skipped`, with the reason, rather than leaving it out silently. `VELVET_SCAN_BASELINE_POSTGRES=none` skips the container.

The result is written to `.tmp/scan-baseline/<host>-<UTC time>.json`, which is ignored by Git, unless `-out` names another path. A table of medians and ranges is printed at the end. With `-compare`, the harness exits with status 3 when the two runs disagree.

Main flags (all have defaults):

| Flag | Default | Meaning |
| --- | --- | --- |
| `-drivers` | `postgres` | Databases to measure; only `postgres` since Core dropped SQLite |
| `-reps` | 3 | Repetitions per database, each with a fresh server, database and library |
| `-files` | 16 | Library videos for the full scan |
| `-new-files` | 6 | Videos in each new-file batch |
| `-changed-files` | 3 | Library videos rewritten for the changed-files scan |
| `-images` | 500 | Small still images that widen the inventory incremental scans walk |
| `-duration`, `-width`, `-height`, `-fps`, `-bitrate`, `-gop` | 12 s, 1280×720, 25, 6000 kb/s, 60 | Per-video fixture shape |
| `-cache` | `warm` | `warm` pre-reads the library before the full scan; `cold` drops the page cache first (needs root: `purge` on macOS, `drop_caches` on Linux) |
| `-processing-mode` | stored policy | Set `low`, `standard` or `high` through `PUT /api/v1/processing` before scanning |
| `-count-launches` | true | Count FFmpeg/FFprobe launches through a pass-through shim |
| `-keep`, `-work`, `-fixture-cache` | | Keep scratch directories, choose where they go, choose where fixtures are cached |

Server settings come from `config.Load()` defaults, so worker counts and the processing mode are production defaults unless `VELVET_*` variables override them. The result lists the effective worker counts and the names (never values) of any `VELVET_*` variables that were set.

## Fixture library

Every fixture is generated with FFmpeg. No customer media is required, read or committed. Each video is a `testsrc2` pattern with a per-file hue, seeded temporal noise and a tone, encoded as H.264/AAC MP4 at a fixed bitrate and keyframe interval. Each file is therefore its own blob, with realistic size and seek cost, and needs its own inspection and pHash. Images are distinct 96×64 PNG frames from a single FFmpeg run.

With the defaults the library holds 16 + 6 + 6 + 1 distinct videos, 3 replacement videos and 500 images. Fixtures are generated once per recipe, spec and FFmpeg build, cached under the user cache directory, and checksum-verified each time they are reused. The result records the manifest checksum. Two results with different manifests are reported as not comparable.

## What one repetition does

Each repetition starts a fresh server, database and library and runs these phases in order.

1. **Full scan:** the library videos and images, from scan request to completed scan job. The scan's hash rate is recorded. So is the work already completed and the work still queued when the scan finished: pHashes stored, pHash jobs queued or running.
2. **Backlog new files:** the harness waits until the full scan's pHash backlog really exists: one attempt is running and more work is waiting. pHash jobs are queued when each inspection is stored, not by the scan, so this takes about one pHash once inspections land. It then adds a new batch and scans it, giving the new-file hash rate under fingerprint load.
3. **Drain:** waits for every library pHash. Records per-file inspection time, per-file pHash time, pHash queue wait, FFmpeg launches per pHash, peak concurrent pHash attempts, peak FFmpeg processes and peak goroutines.
4. **Idle:** once nothing has been unfinished for longer than one recovery pass, records the rows a quiet server writes per minute.
5. **Unchanged incremental scan:** nothing changed. Records wall time, rows written and write transactions.
6. **Changed-files incremental scan:** a few library files are rewritten with new content (new inode, new mtime), then the same measurements are taken.
7. **Idle new files:** a new batch is added to a quiescent library, giving the new-file hash rate with fingerprint workers idle. The repetition warns if any pHash overlapped that scan.
8. **New file to pHash:** one file is placed with an atomic rename and a scan is requested immediately. The time is measured to the file's stored pHash, broken down into scan completion, inspection stored, pHash queued and pHash started. There is no filesystem watcher; a new file is found by a scan.
9. **Byte pass:** for every newly hashed video, the production byte pass is replayed and the bytes and read calls it uses are counted. The replay is `fingerprint.ComputeCheap` on the file, with the scanner's size and MD5 setting. The replayed SHA-256 and OSHash must equal the stored values, or the run fails, so the replay cannot drift from what the scanner does.

Every measurement records the cache state it ran in. The full scan uses the `-cache` setting; later phases are warm because their files were just placed.

## How it measures

- **Timing:** scan durations use the server's own `scan_jobs` created and completed times. pHash and inspection times use `generated_asset_attempts` and `media_inspections`. Progress is polled through a separate read-only database connection, never through the API, so polling never competes for the server's connections.
- **Database writes:** counted from outside storage. The server's DSN becomes a registered pgx configuration whose query tracer reads each statement's command tag, so an upsert counts as an insert. A write transaction is one that changed at least one row. Write statements are reported too, including ones that changed nothing. Older results also hold SQLite runs, counted by a connection hook; compare a run only with a base run on the same database. Per-table counts are kept in each phase's `topWrites`.
- **FFmpeg launches:** FFmpeg and FFprobe are replaced by a tiny pass-through shim (`cmd/velvet-scan-baseline/procshim`). It runs the real binary with identical arguments and streams, and logs each launch's start, end, exit status and a class: `phash_frame`, `frame_grab`, `sprite`, `preview`, `probe`, `capability` or `other`. The shim adds a few milliseconds to every launch, the same in every run. `-count-launches=false` removes it, and with it the launch metrics.
- **Host load:** the 1, 5 and 15-minute load averages are recorded at the start and end of the run and of each repetition (`vm.loadavg` on macOS, `/proc/loadavg` on Linux). A run whose 1-minute load exceeds 0.5 per logical CPU is flagged as loaded, both in its summary and in any comparison that includes it. This is a reporting threshold, not a tolerance: a loaded run is compared with the same fixed constants, so the comparison still says how far apart the runs are, and the flag says why.
- **Peak workers:** exact overlap of pHash attempts and of shim-recorded processes, plus a 100 ms sample of running jobs by kind and of server goroutines.

## Tolerance and agreement

Two runs agree on a metric when their medians differ by no more than max(relative × the larger median, absolute). The constants are fixed in `report.go`; they are never fitted from results.

| Class | Relative | Absolute | Metrics |
| --- | --- | --- | --- |
| Durations | 25% | 250 ms | scan, inspection and pHash times |
| Rates | 25% | 0 | files/s, MiB/s |
| New file to pHash | — | 6.5 s | wider than today's 5 s recovery wait, which alone varies the result by up to 5 s |
| Scan writes | 10% | 25 rows | unchanged and changed incremental scans |
| Exact | 0 | 0 | bytes read per file, read calls, FFmpeg launches per pHash |
| Peaks | — | 1 | peak concurrent pHash attempts |
| Context | not gated | | backlog depth, idle writes, queue wait, launch totals, goroutines |

Each result also reports whether its own repetitions stay within the same tolerance (`spread ok`). The summary gives the median, minimum and maximum of every metric.

## Fingerprint parity guard

Each repetition hashes every stored `(path, algorithm, version, value)` row, including the blob SHA-256, into a digest. The same fixtures must produce the same digest in every repetition and on both databases. A comparison fails when the digest differs from the other run's. This guard is a cheap supplement to the Stash goldens, not a replacement for them.

## Limits

- Hardware decoding is vendor-neutral, but a pHash never decodes on a GPU, so pHashes run on the CPU on every host and `phash.hardware.per_file_ms` is absent. The smoke test pins background decoding to software as well, so no other graph's probe shares the count, and its exact 25 checks the pHash recipe alone.
- A cold-cache run needs root. A warm run pre-reads the library, so "warm" is explicit, not accidental.
- The idle-batch hash rate is a real idle measurement only when its scan finishes before pHash work for the batch starts. A pHash is queued as soon as its inspection is stored, so this depends on processing admission holding pHash work back while the scan hashes. The repetition warns when it did not hold.
- The bytes-read metric replays `fingerprint.ComputeCheap`. If a change moves the byte pass elsewhere, update `replayBytePass` in the same change. The stored-hash check fails the run until it matches again.

## Comparing runs

Compare runs on the same host, PostgreSQL version and flags, and require an identical fingerprint
digest. A change is an improvement when its gated metric moves beyond the tolerance in the intended
direction and every other gated metric still agrees. `backlog_hash` metrics are noisy under host
load: repeat them on a quiet host before trusting a difference.
