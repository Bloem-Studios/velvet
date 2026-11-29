# Scan timing baseline

`cmd/velvet-scan-baseline` measures how long scanning and fingerprinting take, on PostgreSQL, against a generated fixture library. It writes a JSON result recording the host, the FFmpeg build and the settings, so scan and matching changes can show before and after numbers from the same harness. It is a measurement tool only: it runs the unmodified server and changes no server behaviour.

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
3. **Drain:** waits for every library pHash. Records per-file inspection time, per-file pHash time (software and hardware separately), pHash queue wait, FFmpeg launches per pHash, peak concurrent pHash attempts, peak FFmpeg processes and peak goroutines.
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

## Using it in later slices

Run the harness on the slice's base commit and on the change, on the same host with the same flags, and attach both results and the `compare` output. The metrics each slice cites:

| Slice | Metrics |
| --- | --- |
| Skip unchanged scan writes | `unchanged_scan.db_row_writes`, `unchanged_scan.db_write_txns`, `unchanged_scan.wall_ms`, and `changed_scan.*` to show nothing else moved. The per-table `topWrites` of the `unchanged_scan` phase shows which rows went away. |
| Separate processing admission | `backlog_hash.files_per_s` and `hash_mib_per_s` against `idle_hash.*`, with `backlog_hash.mean_fingerprint_workers` showing the backlog was real. Run once per `-processing-mode` (low, standard, high). |
| Pipeline latency | `new_file.to_phash_ms` and its `new_file.*` breakdown, `phash.queue_wait_ms`, `phash.peak_goroutines`, `idle.db_row_writes_per_min` |
| OSHash single pass | `hash.bytes_read_per_new_file`, `hash.read_ratio`, `hash.read_calls_per_new_file` (exact), plus an identical fingerprint digest |
| Single-process frame grab | `phash.software.per_file_ms`, `phash.hardware.per_file_ms` on a VAAPI host, `phash.ffmpeg_launches_per_file` (25 today), plus an identical fingerprint digest |
| Overlap discovery and hashing | `full_scan.wall_ms`, `full_scan.files_per_s`, `full_scan.hash_mib_per_s`, plus an identical fingerprint digest on both databases; use more `-files` for a longer scan |

An improvement is real when the gated metric moves beyond its tolerance in the intended direction, every other gated metric still agrees, and the fingerprint digest is identical.

## Reference run

This run is from when Core still supported SQLite; its SQLite columns are kept as recorded. New runs measure PostgreSQL only.

Recorded 2026-11-06 at Velvet `a4c80d05fe5c`, plus this harness (uncommitted at run time). Host: Apple M4 Max, 16 logical CPUs, 64 GiB, macOS 27.0.1 (27.0.0). FFmpeg 9.0.2 (no VAAPI on this host, so software pHash only). SQLite 3.53.3; PostgreSQL 18.6 in a local `postgres:18-alpine` container. Default flags: 16 library videos, 2 × 6 new, 3 changed, 1 latency, 500 images (12 s, 1280×720 at 25 fps, 6000 kb/s; manifest `9c3df18263b0`); 3 repetitions per database; warm cache; standard processing; 2/1 fingerprint workers; MD5 off. Other worktrees were building and testing on the host throughout, and these two runs predate load reporting, so they record no load average. A sample taken just after them showed a 15-minute load of 8.94 (0.56 per CPU). Each cell is the median (min–max) of 3 repetitions.

| Metric | SQLite run 1 | SQLite run 2 | PostgreSQL run 1 | PostgreSQL run 2 |
| --- | --- | --- | --- | --- |
| `full_scan.wall_ms` (ms) | 158 (150–168) | 177 (175–233) | 869 (849–921) | 960 (877–1,829) |
| `full_scan.hash_mib_per_s` (MiB/s) | 925 (871–973) | 827 (628–838) | 169 (159–173) | 153 (80.3–167) |
| `idle_hash.files_per_s` (files/s) | 47.5 (46.4–49.3) | 49.0 (46.4–49.7) | 6.73 (5.80–7.31) | 8.63 (8.33–9.16) |
| `backlog_hash.files_per_s` (files/s) | 3.84 (3.55–4.07) | 2.74 (1.39–9.10) | 1.36 (0.56–4.22) | 3.37 (1.22–5.33) |
| `unchanged_scan.wall_ms` (ms) | 132 (131–136) | 113 (110–126) | 689 (680–1,016) | 692 (658–700) |
| `unchanged_scan.db_row_writes` (rows) | 3,622 (3,622–3,624) | 3,622 (3,622–3,622) | 3,625 (3,625–3,627) | 3,622 (3,622–3,624) |
| `unchanged_scan.db_write_txns` (txns) | 19 (19–21) | 19 (19–19) | 22 (22–24) | 19 (19–21) |
| `changed_scan.wall_ms` (ms) | 113 (109–114) | 113 (112–123) | 667 (637–960) | 700 (671–737) |
| `changed_scan.db_row_writes` (rows) | 3,651 (3,651–3,651) | 3,651 (3,651–3,651) | 3,682 (3,668–3,687) | 3,683 (3,682–3,684) |
| `inspection.per_file_ms` (ms) | 47 (45.5–47) | 48 (47–49) | 51 (50–66.5) | 50 (48–50) |
| `phash.software.per_file_ms` (ms) | 1,420 (1,418–1,420) | 1,513 (1,488–1,665) | 1,487 (1,458–1,904) | 1,434 (1,432–1,455) |
| `phash.ffmpeg_launches_per_file` (launches) | 25 (25–25) | 25 (25–25) | 25 (25–25) | 25 (25–25) |
| `phash.queue_wait_ms` (ms) | 16,456 (16,289–17,093) | 19,770 (18,998–24,062) | 20,826 (16,651–27,972) | 19,180 (18,795–19,997) |
| `phash.full_library_ms` (ms) | 42,617 (42,426–42,996) | 47,098 (45,835–57,052) | 54,518 (48,449–65,842) | 48,043 (47,212–52,139) |
| `new_file.to_phash_ms` (ms) | 5,898 (5,665–5,899) | 5,858 (5,498–5,874) | 5,460 (5,132–7,698) | 5,622 (5,510–6,040) |
| `new_file.to_phash_queued_ms` (ms) | 4,421 (4,198–4,431) | 4,294 (4,041–4,394) | 3,345 (2,889–6,140) | 4,040 (3,690–4,060) |
| `hash.bytes_read_per_new_file` (bytes) | 9,694,875 (9,694,875–9,694,875) | 9,694,875 (9,694,875–9,694,875) | 9,694,875 (9,694,875–9,694,875) | 9,694,875 (9,694,875–9,694,875) |
| `hash.read_ratio` (x size) | 1.01 (1.01–1.01) | 1.01 (1.01–1.01) | 1.01 (1.01–1.01) | 1.01 (1.01–1.01) |
| `phash.peak_fingerprint_workers` (workers) | 1 (1–1) | 1 (1–1) | 1 (1–1) | 1 (1–1) |
| `phash.peak_goroutines` (goroutines) | 135 (135–137) | 139 (133–446) | 123 (118–134) | 99 (94–123) |
| `idle.db_row_writes_per_min` (rows/min) | 0 (0–0) | 0 (0–0) | 0 (0–0) | 0 (0–0) |

`compare` of run 2 against run 1 **disagrees**. Every gated metric agrees on both databases except the three `backlog_hash` metrics, the new-file hash rate while the pHash backlog runs. Those differ beyond their fixed tolerance on both databases:

| DB | Metric | Run 2 | Run 1 | Difference | Allowed |
| --- | --- | --- | --- | --- | --- |
| SQLite | `backlog_hash.files_per_s` | 2.74 | 3.84 | 1.10 | 0.96 |
| SQLite | `backlog_hash.hash_mib_per_s` | 25.1 | 35.2 | 10.1 | 8.79 |
| SQLite | `backlog_hash.wall_ms` | 2,186 | 1,561 | 625 | 546 |
| PostgreSQL | `backlog_hash.files_per_s` | 3.37 | 1.36 | 2.01 | 0.84 |
| PostgreSQL | `backlog_hash.hash_mib_per_s` | 30.8 | 12.4 | 18.4 | 7.71 |
| PostgreSQL | `backlog_hash.wall_ms` | 1,780 | 4,417 | 2,637 | 1,104 |

The tolerances were not widened. Two likely causes, neither isolated: host load from parallel builds, which these runs could not record; and the metric's own sensitivity. Today a new file's hash waits for a processing slot that a pHash job holds, so the rate depends on where in a pHash's run the batch lands. Even within one run it ranged 1.39–9.10 files/s (SQLite, run 2) and 0.56–4.22 files/s (PostgreSQL, run 1), while metrics that don't wait on those slots stayed tight in the same repetitions. Treat the `backlog_hash` numbers as indicative until they are re-measured on a quiet host. Separate processing admission, which removes that contention, should take its own base run with load recorded.

The stored fingerprint digest (`7c3c3dca1878`, 1,087 rows) is identical in all 12 repetitions and on both databases.

What the baseline shows:

- **No pHash work is queued when a full scan finishes** (`full_scan.phash_stored_at_end` and `phash_queued_at_end` are both 0). Inspection is stored about 0.2 s (SQLite) or 0.8 s (PostgreSQL) after a new file is placed. Its pHash is queued only on the next recovery pass, 3–4.4 s later.
- **New files hash far more slowly behind a pHash backlog:** about 3–4 files/s on SQLite, against about 48 files/s with fingerprint workers idle.
- **An unchanged scan still writes about 3,600 rows,** on both databases. It rewrites `file_locations`, `scan_inventory_entries`, `catalog_images` and `gallery_items` (delete and re-insert) for unchanged files; see the `unchanged_scan` phase's `topWrites`.
- **The byte pass reads every new file once plus 128 KiB** (`read_ratio` 1.01 for these 9.7 MB files), the OSHash head and tail read a second time. OSHash now uses the bytes the pass already reads, and `read_ratio` is 1.00.
- **Each pHash runs 25 FFmpeg processes** and takes about 1.4–1.5 s for a 12 s 720p file in software.
- **PostgreSQL scans are about 5× slower than SQLite on this host** (the cause has not been investigated) and noisier between repetitions. Compare a change against a base run on the same database and host.
