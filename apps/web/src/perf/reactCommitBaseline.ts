// Ratchet rules for perf/react-commit-baseline.json: component renders must match or beat the
// baseline; an update may only lower values unless regressions are explicitly allowed. Commit counts
// vary by one between runs (React batching of settled updates), so they are reported, never gated.

export interface RenderCounts {
  commits: number;
  componentRenders: number;
}

export type RenderBaseline = Record<string, RenderCounts>;

export interface RenderComparison {
  scenario: string;
  metric: keyof RenderCounts;
  baseline: number | undefined;
  current: number;
  status: 'ok' | 'improved' | 'regressed' | 'new' | 'info';
}

const METRICS: Array<keyof RenderCounts> = ['commits', 'componentRenders'];

export const compareRenderCounts = (
  current: RenderBaseline,
  baseline: RenderBaseline
): RenderComparison[] =>
  Object.keys(current)
    .sort()
    .flatMap((scenario) =>
      METRICS.map((metric): RenderComparison => {
        const base = baseline[scenario]?.[metric];
        const value = current[scenario][metric];
        const status =
          metric === 'commits'
            ? 'info'
            : base === undefined
            ? 'new'
            : value > base
              ? 'regressed'
              : value < base
                ? 'improved'
                : 'ok';
        return { scenario, metric, baseline: base, current: value, status };
      })
    );

export const nextRenderBaseline = (
  current: RenderBaseline,
  baseline: RenderBaseline,
  { allowRegression = false }: { allowRegression?: boolean } = {}
): RenderBaseline => {
  const next: RenderBaseline = { ...baseline };
  for (const scenario of Object.keys(current).sort()) {
    const base = baseline[scenario];
    const value = current[scenario];
    next[scenario] =
      !base || allowRegression
        ? { ...value }
        : {
            commits: Math.min(base.commits, value.commits),
            componentRenders: Math.min(base.componentRenders, value.componentRenders),
          };
  }
  return Object.fromEntries(Object.keys(next).sort().map((key) => [key, next[key]]));
};

export const formatRenderComparison = (rows: RenderComparison[]): string => {
  const cells = rows.map((row) => [
    row.scenario,
    row.metric,
    row.baseline === undefined ? '-' : String(row.baseline),
    String(row.current),
    row.status,
  ]);
  const header = ['scenario', 'metric', 'baseline', 'current', 'status'];
  const widths = header.map((h, i) => Math.max(h.length, ...cells.map((c) => c[i].length)));
  const line = (c: string[]) => c.map((cell, i) => cell.padEnd(widths[i])).join('  ');
  return [line(header), ...cells.map(line)].join('\n');
};
