import { useQueries } from '@tanstack/react-query';
import { useVirtualizer, useWindowVirtualizer } from '@tanstack/react-virtual';
import { t } from '@lingui/core/macro';
import {
  Fragment,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';

import { useAppScrollSurface } from '../../app/context/AppScrollSurfaceContext';

// Bloem: a windowed grid, after Silo's ItemGrid + useCatalogWindow. The whole list is laid out from its
// total up front, so the scrollbar covers it and can be dragged anywhere; only the rows on screen (plus
// a few either side) are in the DOM, and the pages under them are fetched by offset, one page either side
// ahead. Cards not loaded yet show as placeholders. Each virtual row is its own CSS grid with the list's
// grid classes, so the breakpoints keep deciding the columns; rows are measured, so cards of any height
// fit. Without layout (jsdom in tests) or when switched off, the caller's ordinary grid is rendered.

/** How many rows beyond the visible ones stay in the DOM (Silo: 5). */
const OVERSCAN_ROWS = 5;
/** Pages fetched beyond the visible ones, on each side (Silo: 1). */
const BUFFER_PAGES = 1;
/** Fast scrolling settles before pages are asked for (Silo: 50 ms). */
const RANGE_DEBOUNCE_MS = 50;
const PAGE_STALE_MS = 10 * 60_000;

/** A windowed page's key: the list's own key (with its snapshot) and the page number. */
const windowPageKey = (listKey: readonly unknown[], page: number): readonly unknown[] => [
  ...listKey,
  'bloem-window-page',
  page,
];

export interface WindowedGridProps<T> {
  /** Off: render `fallback` (e.g. a list filtered in the browser, which has no server offsets). */
  enabled: boolean;
  /** The ordinary grid, rendered when windowing is off or the browser has no layout (tests). */
  fallback: ReactNode;
  /** Every item of the list, from the first page's response. */
  total: number;
  /** Page size: the first page's limit; page n starts at offset n * pageSize. */
  pageSize: number;
  firstPage: readonly T[];
  /** Identifies the list's pages after the first: every filter, the sort and the snapshot. */
  pageQueryKey: readonly unknown[];
  fetchPage: (offset: number, signal: AbortSignal) => Promise<readonly T[]>;
  /** The list's grid classes (columns, gaps); each row is a grid with them. */
  className: string;
  getKey: (item: T) => string;
  renderItem: (item: T, index: number) => ReactNode;
  renderPlaceholder: (index: number) => ReactNode;
  /** A first guess at a row's height before it is measured. */
  estimateRowHeight: number;
  label?: string;
}

const gridColumns = (element: HTMLElement | null): { columns: number; rowGap: number } => {
  if (!element || typeof window === 'undefined') return { columns: 0, rowGap: 0 };
  const style = window.getComputedStyle(element);
  const template = style.gridTemplateColumns;
  // A laid-out grid reports one length per column ("212px 212px …"); without layout it is "" or "none".
  const columns =
    !template || template === 'none'
      ? 0
      : template.split(' ').filter((part) => /px$/.test(part)).length;
  const rowGap = Number.parseFloat(style.rowGap) || 0;
  return { columns, rowGap };
};

export function WindowedGrid<T>(props: WindowedGridProps<T>) {
  const probe = useRef<HTMLDivElement | null>(null);
  const [layout, setLayout] = useState({ columns: 0, rowGap: 0 });
  // The grid's columns come from the breakpoints: read them from a probe with the list's classes.
  useLayoutEffect(() => {
    const element = probe.current;
    if (!element) return;
    const measure = () =>
      setLayout((current) => {
        const next = gridColumns(element);
        return next.columns === current.columns && next.rowGap === current.rowGap ? current : next;
      });
    measure();
    if (typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, [props.className, props.enabled]);

  const windowed = props.enabled && layout.columns > 0 && props.total > 0;
  return (
    <>
      {props.enabled && (
        <div
          ref={probe}
          aria-hidden="true"
          className={props.className}
          style={{ height: 0, overflow: 'hidden', margin: 0, padding: 0, visibility: 'hidden' }}
        />
      )}
      {windowed ? (
        <WindowedRows {...props} columns={layout.columns} rowGap={layout.rowGap} />
      ) : (
        props.fallback
      )}
    </>
  );
}

function WindowedRows<T>({
  total,
  pageSize,
  firstPage,
  pageQueryKey,
  fetchPage,
  className,
  getKey,
  renderItem,
  renderPlaceholder,
  estimateRowHeight,
  label,
  columns,
  rowGap,
}: WindowedGridProps<T> & { columns: number; rowGap: number }) {
  const surface = useAppScrollSurface();
  const container = useRef<HTMLDivElement | null>(null);
  const [scrollMargin, setScrollMargin] = useState(0);
  // Where the grid starts within the scrolled content. Content above it can change height on any render
  // (alerts, admin bars), so this runs after every render; it sets state only when the offset moved.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useLayoutEffect(() => {
    const element = container.current;
    if (!element) return;
    const top = surface
      ? element.getBoundingClientRect().top -
        surface.getBoundingClientRect().top +
        surface.scrollTop
      : element.getBoundingClientRect().top + window.scrollY;
    if (Math.abs(top - scrollMargin) > 1) setScrollMargin(top);
  });

  const rowCount = Math.ceil(total / columns);
  const options = {
    count: rowCount,
    estimateSize: () => estimateRowHeight + rowGap,
    overscan: OVERSCAN_ROWS,
    scrollMargin,
  };
  const elementVirtualizer = useVirtualizer<HTMLElement, HTMLDivElement>({
    ...options,
    enabled: surface !== null,
    getScrollElement: () => surface,
  });
  const windowVirtualizer = useWindowVirtualizer<HTMLDivElement>({
    ...options,
    enabled: surface === null,
  });
  const virtualizer = surface ? elementVirtualizer : windowVirtualizer;
  const rows = virtualizer.getVirtualItems();

  // The pages under the visible rows, one either side, once scrolling settles.
  const firstRow = rows[0]?.index ?? 0;
  const lastRow = rows.at(-1)?.index ?? 0;
  const lastPage = Math.max(0, Math.ceil(total / pageSize) - 1);
  const wantFrom = Math.max(0, Math.floor((firstRow * columns) / pageSize) - BUFFER_PAGES);
  const wantTo = Math.min(
    lastPage,
    Math.floor(((lastRow + 1) * columns - 1) / pageSize) + BUFFER_PAGES
  );
  const [pageRange, setPageRange] = useState({ from: wantFrom, to: wantTo });
  useEffect(() => {
    if (pageRange.from === wantFrom && pageRange.to === wantTo) return;
    const timer = setTimeout(() => setPageRange({ from: wantFrom, to: wantTo }), RANGE_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [wantFrom, wantTo, pageRange]);
  const pageNumbers = useMemo(() => {
    const numbers: number[] = [];
    for (
      let page = Math.max(1, pageRange.from);
      page <= Math.min(lastPage, pageRange.to);
      page += 1
    ) {
      numbers.push(page);
    }
    return numbers;
  }, [pageRange, lastPage]);
  const results = useQueries({
    queries: pageNumbers.map((page) => ({
      queryKey: windowPageKey(pageQueryKey, page),
      queryFn: ({ signal }: { signal: AbortSignal }) => fetchPage(page * pageSize, signal),
      staleTime: PAGE_STALE_MS,
    })),
  });
  const pages = new Map<number, readonly T[]>();
  const failed: (() => unknown)[] = [];
  results.forEach((result, index) => {
    if (result.data) pages.set(pageNumbers[index], result.data);
    if (result.isError) failed.push(result.refetch);
  });
  const itemAt = (index: number): T | undefined => {
    const page = Math.floor(index / pageSize);
    return page === 0 ? firstPage[index] : pages.get(page)?.[index - page * pageSize];
  };
  const retry = () => failed.forEach((refetch) => void refetch());

  return (
    <>
      <div
        ref={container}
        role="list"
        aria-label={label}
        aria-rowcount={rowCount}
        data-testid="windowed-grid"
        style={{ position: 'relative', height: virtualizer.getTotalSize(), width: '100%' }}
      >
        {rows.map((row) => {
          const cells: ReactNode[] = [];
          for (let column = 0; column < columns; column += 1) {
            const index = row.index * columns + column;
            if (index >= total) break;
            const item = itemAt(index);
            cells.push(
              <Fragment key={item === undefined ? `placeholder-${index}` : getKey(item)}>
                <div role="listitem" className="min-w-0">
                  {item === undefined ? renderPlaceholder(index) : renderItem(item, index)}
                </div>
              </Fragment>
            );
          }
          return (
            <div
              key={row.key}
              data-index={row.index}
              ref={virtualizer.measureElement}
              className={className}
              style={{
                position: 'absolute',
                top: 0,
                left: 0,
                width: '100%',
                paddingBottom: rowGap,
                transform: `translateY(${row.start - scrollMargin}px)`,
              }}
            >
              {cells}
            </div>
          );
        })}
      </div>
      {failed.length > 0 && (
        <div
          role="alert"
          className="mt-4 flex items-center justify-center gap-3 text-sm text-crimson-300"
        >
          {t`Some items could not be loaded.`}
          <button
            type="button"
            onClick={retry}
            className="min-h-[44px] rounded-md border border-noir-600 px-4 text-pearl-200 hover:bg-noir-800"
          >
            {t`Retry`}
          </button>
        </div>
      )}
    </>
  );
}
