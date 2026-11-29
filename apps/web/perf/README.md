# Performance baselines

Checked by the Performance workflow's `web-bundle-and-renders` job.

## Bundle budget (`bundle-baseline.json`)

`npm run build`, then `npm run perf:bundle` (`scripts/perf/bundle-budget.mjs`). Every metric is
gzip bytes (level 9) of the built JS or CSS. A metric fails when it exceeds its baseline by more
than the tolerance (1 %).

| Metric                  | What it counts                                                                                                                                                                                          |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `eager.js`, `eager.css` | The files `index.html` loads: the entry, its modulepreloads and stylesheets. Everything a visit downloads before startup runs.                                                                          |
| `shell.js`, `shell.css` | The app shell, `src/app/App.tsx` and its static imports, without the eager files. Startup downloads it alongside its own work (`preloadAppShell`) and runs it before the first render.                  |
| `lazy:<route>`          | Each route's chunk and the chunks it statically imports, without the eager and shell files.                                                                                                             |
| `total.js`              | Every JS file the build emits except the locale catalogs, plus one catalog: the largest. A visitor downloads the catalog of their own locale only, so the other ten are not code anyone loads together. |
| `total.css`             | Every CSS file the build emits.                                                                                                                                                                         |

The catalogs are the dynamically imported `src/locales/<locale>/messages.po` chunks. Counting one
of them, the largest, keeps a growing catalog in the budget without counting every translation of
the same text eleven times.

`--update` lowers a baseline that improved and never raises one; `--update --allow-regression`
records the current value of every metric. Raise a metric only with a maintainer's approval, and
say why in the commit.

## React renders (`react-commit-baseline.json`)

`npm run perf:react` (`src/perf/__tests__/surfaces.perf.test.tsx`): React commits and component
renders per scenario, against fixture responses (`src/perf/fixtureNetwork.ts`). Renders fail when
they exceed their baseline; a scenario that requests an endpoint without a fixture fails too.
