import React from 'react';

/**
 * Bar and column primitives for the Insights page (Bloem): plain HTML and CSS, no chart library.
 * Each chart is one `role="img"` with a spoken summary; every bar carries its value in `title`.
 */

/** `value` as a share of `max`, 0-100 with one decimal; 0 when either is missing (never NaN). */
const shareOf = (value: number, max: number): number => {
  if (!(max > 0) || !(value > 0) || !Number.isFinite(value) || !Number.isFinite(max)) return 0;
  return Math.round(Math.min(1, value / max) * 1000) / 10;
};

const largest = (values: readonly number[]): number =>
  values.reduce((max, value) => (value > max ? value : max), 0);

export interface ChartColumn {
  key: string;
  value: number;
  /** The column's label and value, e.g. "Thu 12 Nov: 8 plays". */
  title: string;
}

/**
 * Columns from a zero baseline, tallest = the largest value. `ticks` are a few labels under the
 * axis (column index → text), so 90 days still fit at phone width.
 */
export const ColumnChart: React.FC<{
  label: string;
  columns: readonly ChartColumn[];
  ticks?: readonly { index: number; text: string }[];
  className?: string;
}> = ({ label, columns, ticks = [], className = '' }) => {
  const max = largest(columns.map((column) => column.value));
  return (
    <div className={className}>
      <div
        role="img"
        aria-label={label}
        className="flex h-32 items-end gap-px border-b border-noir-600 sm:h-40"
      >
        {columns.map((column) => (
          <div
            key={column.key}
            data-bar="column"
            title={column.title}
            className="flex h-full min-w-0 flex-1 items-end rounded-t-sm hover:bg-noir-800"
          >
            <div
              data-fill
              className="w-full rounded-t-sm bg-crimson-500"
              style={{ height: `${shareOf(column.value, max)}%` }}
            />
          </div>
        ))}
      </div>
      {ticks.length > 0 && (
        <div aria-hidden="true" className="relative mt-1 h-4 text-[11px] text-pearl-500">
          {ticks.map((tick) => {
            // Centre each label under its column, but keep the first and last inside the box.
            const position = ((tick.index + 0.5) / Math.max(1, columns.length)) * 100;
            const align =
              tick.index === 0
                ? 'start-0'
                : tick.index === columns.length - 1
                  ? 'end-0'
                  : '-translate-x-1/2 rtl:translate-x-1/2';
            return (
              <span
                key={tick.index}
                className={`absolute top-0 whitespace-nowrap tabular-nums ${align}`}
                style={
                  tick.index === 0 || tick.index === columns.length - 1
                    ? undefined
                    : { insetInlineStart: `${position}%` }
                }
              >
                {tick.text}
              </span>
            );
          })}
        </div>
      )}
    </div>
  );
};

export interface ChartRow {
  key: string;
  label: string;
  value: number;
  /** Text shown after the bar, e.g. "30 plays". */
  valueText: string;
  title: string;
}

/** Horizontal bars with their names, longest = the largest value. */
export const RowChart: React.FC<{ label: string; rows: readonly ChartRow[] }> = ({
  label,
  rows,
}) => {
  const max = largest(rows.map((row) => row.value));
  return (
    <div role="img" aria-label={label} className="space-y-2">
      {rows.map((row) => (
        <div key={row.key} data-bar="row" title={row.title} className="min-w-0 text-sm">
          <div className="flex items-baseline justify-between gap-3">
            <span className="min-w-0 truncate text-pearl-200">{row.label}</span>
            <span className="shrink-0 tabular-nums text-pearl-400">{row.valueText}</span>
          </div>
          <div className="mt-1 h-1.5 overflow-hidden rounded-full bg-noir-800">
            <div
              data-fill
              className="h-full rounded-full bg-crimson-500"
              style={{ width: `${shareOf(row.value, max)}%` }}
            />
          </div>
        </div>
      ))}
    </div>
  );
};

/** A thin bar under a list item, as long as its share of the largest value. Decorative. */
export const InlineBar: React.FC<{ value: number; max: number; title: string }> = ({
  value,
  max,
  title,
}) => (
  <div title={title} className="mt-1 h-1 overflow-hidden rounded-full bg-noir-800">
    <div
      className="h-full rounded-full bg-crimson-600"
      style={{ width: `${shareOf(value, max)}%` }}
    />
  </div>
);

export interface StackSegment {
  key: string;
  label: string;
  value: number;
  /** A Tailwind background class for the segment and its legend swatch. */
  colorClass: string;
}

/** One bar split into parts of a whole, with a legend of counts and shares. */
export const StackedBar: React.FC<{ label: string; segments: readonly StackSegment[] }> = ({
  label,
  segments,
}) => {
  const total = segments.reduce((sum, segment) => sum + Math.max(0, segment.value), 0);
  return (
    <div>
      <div
        role="img"
        aria-label={label}
        className="flex h-4 overflow-hidden rounded-full bg-noir-800"
      >
        {segments.map((segment) => {
          const share = shareOf(segment.value, total);
          return (
            <div
              key={segment.key}
              data-bar="row"
              data-fill
              title={`${segment.label}: ${segment.value} (${Math.round(share)}%)`}
              className={`h-full ${segment.colorClass}`}
              style={{ width: `${share}%` }}
            />
          );
        })}
      </div>
      <ul className="mt-3 grid grid-cols-1 gap-x-4 gap-y-1 text-sm sm:grid-cols-2">
        {segments.map((segment) => (
          <li key={segment.key} className="flex min-w-0 items-center gap-2">
            <span
              aria-hidden="true"
              className={`h-2.5 w-2.5 shrink-0 rounded-sm ${segment.colorClass}`}
            />
            <span className="min-w-0 truncate text-pearl-300">{segment.label}</span>
            <span className="ms-auto shrink-0 tabular-nums text-pearl-400">
              {segment.value} · {Math.round(shareOf(segment.value, total))}%
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
};
