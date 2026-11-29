# Performance

How Velvet measures and improves speed. The rule: find something to measure, make it a number that can
only go down, then improve it.

## Journeys

These journeys cover most of what people do in Velvet. Each is timed from the user's action to the
rendered result.

| Journey | Starts | Ends |
| --- | --- | --- |
| `app_ready` | navigation start (web) | first route content rendered and interactive |
| `native_cold_start` | process start | first catalog content rendered |
| `browse_page` | filter, sort, or page intent | grid rendered |
| `search_results` | query submitted | results rendered |
| `scene_open` | scene link activated | scene detail rendered |
| `play_first_frame` | play intent | first video frame shown |
| `xr_browse_to_play` | headset browse selection | immersive playback first frame |

Clients send samples to the customer's own Velvet Server (`POST /api/v1/performance/journey-timings`).
Administrators read p50/p75/p95 per journey and platform in Web under Admin → Performance. Velvet Server
also logs `playback startup` stage durations for every session.

## Privacy

Timing data is numbers only. Samples carry the journey, platform, build, and durations. They never carry
scene or entity ids, titles, URLs, paths, user ids, IP addresses, or user agents. Samples stay on the
customer's server and are deleted after `VELVET_PERFORMANCE_RETENTION_DAYS` (default 30). Operators turn
collection off with `VELVET_PERFORMANCE_JOURNEYS=off`.

## Lab benchmarks (CI ratchets)

Each benchmark has a checked-in baseline. CI fails when a metric gets worse than its tolerance.
`--update` only lowers a baseline; raising one requires `--allow-regression` and a reviewer who agrees.

| Benchmark | Metric that gates CI | Baseline |
| --- | --- | --- |
| Web bundle budget | gzip bytes loaded on first paint, per route chunk, total | `apps/web/perf/bundle-baseline.json` |
| React renders | component renders for browse, scene detail, home (commit counts reported only) | `apps/web/perf/react-commit-baseline.json` |
| Server hot paths | allocations and bytes per operation | `apps/server/perf/go-bench-baseline.json` |

Gate CI on counts (bytes, allocations, component renders). They give the same answer on every
run. Report wall-clock times, but never fail CI on them. Remove a benchmark that is flaky or does not
track real user timings.

Native benchmarks (Android Macrobenchmark, iOS XCTest launch and signpost metrics) need a device or
simulator and run outside the default CI.

## The loop

1. Pick a slow step in a journey, ideally with a recording or a field p75.
2. Reproduce it with a lab benchmark. Add one if none covers it.
3. Change the code in pull requests sized for review. Put anything users can see behind a flag.
4. Ship, then read the journey p75 in Admin → Performance per platform and build.
5. If it improved, lower the baseline (`--update`). If not, turn the flag off and try again.
6. Move on to the next slow step in the same journey.

A named person decides on changes users can see, using before-and-after recordings. Roll risky changes out
to a trusted deployment first.

## Diagnostics

`VELVET_PPROF=on` exposes Go profiling under `/api/v1/admin/debug/pprof/` to administrators only. Leave it
off except while investigating.
