import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import type { BloemActivityInsights } from '../../../platform/velvet/generated';
import { formatWhen } from '../activityFormat';
import InsightsAdmin from '../InsightsAdmin';
import { openPersonPanel } from '../personPanelStore';

vi.mock('../personPanelStore', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../personPanelStore')>()),
  openPersonPanel: vi.fn(),
}));

const INSIGHTS_PATH = '/api/v1/bloem/admin/activity/insights';

/** `count` zero days from `first` (YYYY-MM-DD), with `plays`/`watchedMs` overrides by date. */
const dayRange = (
  first: string,
  count: number,
  values: Record<string, { plays: number; watchedMs: number }> = {}
) => {
  const [year, month, day] = first.split('-').map(Number);
  return Array.from({ length: count }, (_, index) => {
    const date = new Date(Date.UTC(year, month - 1, day + index)).toISOString().slice(0, 10);
    return { date, plays: 0, watchedMs: 0, ...values[date] };
  });
};

const hourRange = (values: Record<number, number> = {}) =>
  Array.from({ length: 24 }, (_, hour) => ({
    hour,
    plays: values[hour] ?? 0,
  })) as unknown as BloemActivityInsights['hours'];

const emptyInsights = (): BloemActivityInsights => ({
  plays: 0,
  viewers: 0,
  watchedMs: 0,
  completionRate: 0,
  peakConcurrent: 0,
  peakAt: null,
  days: dayRange('2026-11-01', 30),
  hours: hourRange(),
  topTitles: [],
  topPeople: [],
  delivery: { direct: 0, remux: 0, transcode: 0, transcodeGpu: 0, transcodeSoftware: 0 },
  libraries: [],
});

const insights = (): BloemActivityInsights => ({
  plays: 42,
  viewers: 5,
  watchedMs: 11_040_000,
  completionRate: 0.625,
  peakConcurrent: 3,
  peakAt: '2026-11-20T20:30:00Z',
  days: dayRange('2026-11-01', 30, {
    '2026-11-12': { plays: 8, watchedMs: 7_200_000 },
    '2026-11-13': { plays: 4, watchedMs: 1_800_000 },
  }),
  hours: hourRange({ 21: 6, 9: 3 }),
  topTitles: [
    {
      sceneId: 'scene-1',
      sceneTitle: 'The Long Walk',
      libraryId: 'library-1',
      libraryName: 'Films',
      plays: 12,
      watchedMs: 3_600_000,
    },
  ],
  topPeople: [
    {
      accountDigest: 'abcdef0123456789',
      displayName: 'Anna Visser',
      email: 'anna@example.test',
      plays: 10,
      watchedMs: 7_200_000,
    },
    {
      accountDigest: 'fedcba9876543210',
      displayName: '',
      email: '',
      plays: 2,
      watchedMs: 600_000,
    },
  ],
  delivery: { direct: 20, remux: 10, transcode: 12, transcodeGpu: 9, transcodeSoftware: 3 },
  libraries: [
    { libraryId: 'library-1', libraryName: 'Films', plays: 30, watchedMs: 9_000_000 },
    { libraryId: 'library-2', libraryName: 'Series', plays: 12, watchedMs: 2_040_000 },
  ],
});

const json = (body: unknown) => new Response(JSON.stringify(body));

// The insights requests' query strings, in order.
const serveInsights = (body: () => unknown) => {
  const requests: URLSearchParams[] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const request =
      input instanceof Request
        ? input
        : new Request(new URL(String(input), 'http://localhost'), init);
    const url = new URL(request.url);
    if (url.pathname === INSIGHTS_PATH) {
      requests.push(url.searchParams);
      const result = await body();
      return result instanceof Response ? result : json(result);
    }
    if (url.pathname === '/api/v1/libraries')
      return json({
        items: [
          { id: 'library-1', name: 'Films', createdAt: '', updatedAt: '' },
          { id: 'library-2', name: 'Series', createdAt: '', updatedAt: '' },
        ],
        nextCursor: null,
      });
    return new Response(JSON.stringify({ code: 'not_found', message: url.pathname }), {
      status: 404,
    });
  });
  return requests;
};

const renderPage = () =>
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <TanStackRouterTestProvider initialEntries={['/admin']}>
        <InsightsAdmin />
      </TanStackRouterTestProvider>
    </QueryClientProvider>
  );

const localMidnight = (year: number, monthIndex: number, day: number) =>
  new Date(year, monthIndex, day).toISOString();

/** The value shown under a KPI tile's name. */
const kpi = (name: string) =>
  screen.getByText(name, { selector: 'dt' }).closest('div')!.querySelector('dd')!.textContent;

/** Each bar's title and its height (columns) or width (rows), in order. */
const bars = (chart: HTMLElement) =>
  Array.from(chart.querySelectorAll<HTMLElement>('[data-bar]')).map((bar) => ({
    title: bar.getAttribute('title'),
    size: (bar.matches('[data-fill]')
      ? bar
      : bar.querySelector<HTMLElement>('[data-fill]')!
    ).style.getPropertyValue(bar.dataset.bar === 'row' ? 'width' : 'height'),
  }));

beforeEach(() => {
  // Only the clock is fake: "today" is 30 November 2026, mid-afternoon local time.
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(new Date(2026, 10, 30, 15, 0));
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.mocked(openPersonPanel).mockClear();
});

describe('InsightsAdmin', () => {
  it('test_insights_shows_kpis', async () => {
    serveInsights(insights);
    renderPage();
    await screen.findByText('The Long Walk');
    expect(kpi('Plays')).toBe('42');
    expect(kpi('Watch time')).toBe('3h 04m');
    expect(kpi('Completed')).toBe('63%');
    expect(kpi('Peak streams')).toContain('3');
    expect(kpi('Peak streams')).toContain(formatWhen('2026-11-20T20:30:00Z'));
    expect(kpi('Viewers')).toBe('5');
  });

  it('test_insights_day_and_hour_charts_render_bars_with_labels', async () => {
    serveInsights(insights);
    renderPage();
    const perDay = await screen.findByRole('img', { name: /^Plays per day/ });
    expect(perDay.getAttribute('aria-label')).toMatch(/42 plays/);
    const dayBars = bars(perDay);
    expect(dayBars).toHaveLength(30);
    // The busiest day is the full height; a day with half its plays is half as tall.
    expect(dayBars[11]).toEqual({
      title: expect.stringMatching(/(12 Nov|Nov 12).*8 plays/),
      size: '100%',
    });
    expect(dayBars[12]).toEqual({
      title: expect.stringMatching(/(13 Nov|Nov 13).*4 plays/),
      size: '50%',
    });
    expect(dayBars[0].size).toBe('0%');

    const watchPerDay = screen.getByRole('img', { name: /^Watch time per day/ });
    const watchBars = bars(watchPerDay);
    expect(watchBars[11]).toEqual({
      title: expect.stringMatching(/(12 Nov|Nov 12).*2h 00m/),
      size: '100%',
    });
    expect(watchBars[12].size).toBe('25%');

    const byHour = screen.getByRole('img', { name: /^Plays by hour of day/ });
    expect(byHour.getAttribute('aria-label')).toMatch(/21:00/);
    const hourBars = bars(byHour);
    expect(hourBars).toHaveLength(24);
    expect(hourBars[21]).toEqual({ title: expect.stringMatching(/21:00.*6 plays/), size: '100%' });
    expect(hourBars[9].size).toBe('50%');

    const delivery = screen.getByRole('img', { name: /^Delivery/ });
    expect(delivery.getAttribute('aria-label')).toMatch(/20 direct/);
    expect(delivery.getAttribute('aria-label')).toMatch(/9 on the GPU/);
    expect(bars(delivery).map((bar) => bar.size)).toEqual(['47.6%', '23.8%', '21.4%', '7.1%']);

    const libraries = screen.getByRole('img', { name: /^Plays by library/ });
    expect(bars(libraries)).toEqual([
      { title: expect.stringMatching(/Films.*30 plays/), size: '100%' },
      { title: expect.stringMatching(/Series.*12 plays/), size: '40%' },
    ]);
  });

  it('test_insights_top_lists_open_person_panel', async () => {
    serveInsights(insights);
    renderPage();
    const titles = await screen.findByRole('list', { name: /^Top titles/ });
    expect(within(titles).getByRole('link', { name: 'The Long Walk' })).toHaveAttribute(
      'href',
      '/scene/scene-1'
    );
    // A 44 px touch target on phones.
    expect(within(titles).getByRole('link', { name: 'The Long Walk' })).toHaveClass(
      'inline-flex',
      'min-h-[44px]',
      'items-center'
    );
    const people = screen.getByRole('list', { name: /^Top people/ });
    await userEvent.click(within(people).getByRole('button', { name: 'Anna Visser' }));
    expect(openPersonPanel).toHaveBeenCalledWith('abcdef0123456789');
    // An account without a profile still opens its panel.
    await userEvent.click(within(people).getByRole('button', { name: 'Unknown (fedcba98)' }));
    expect(openPersonPanel).toHaveBeenLastCalledWith('fedcba9876543210');
  });

  it('test_insights_preset_and_custom_range_reach_request', async () => {
    const requests = serveInsights(insights);
    renderPage();
    await screen.findByText('The Long Walk');
    // Default: the last 30 days including today, from local midnight to the next local midnight.
    expect(requests).toHaveLength(1);
    expect(requests[0].get('from')).toBe(localMidnight(2026, 10, 1));
    expect(requests[0].get('to')).toBe(localMidnight(2026, 11, 1));
    expect(requests[0].get('tz')).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone);
    expect(requests[0].has('libraryId')).toBe(false);

    await userEvent.selectOptions(screen.getByLabelText('Range'), 'last7');
    await waitFor(() => expect(requests.at(-1)?.get('from')).toBe(localMidnight(2026, 10, 24)));
    expect(requests.at(-1)?.get('to')).toBe(localMidnight(2026, 11, 1));

    await userEvent.selectOptions(screen.getByLabelText('Range'), 'last90');
    await waitFor(() => expect(requests.at(-1)?.get('from')).toBe(localMidnight(2026, 8, 2)));

    // Custom starts from the range shown, then takes the two dates.
    await userEvent.selectOptions(screen.getByLabelText('Range'), 'custom');
    expect(screen.getByLabelText('From')).toHaveValue('2026-09-02');
    expect(screen.getByLabelText('To')).toHaveValue('2026-11-30');
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-10-01' } });
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-10-15' } });
    await waitFor(() => expect(requests.at(-1)?.get('to')).toBe(localMidnight(2026, 9, 16)));
    expect(requests.at(-1)?.get('from')).toBe(localMidnight(2026, 9, 1));

    // A reversed range is not sent.
    const sent = requests.length;
    fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-09-15' } });
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'The end date is before the start date.'
    );
    expect(requests).toHaveLength(sent);
  });

  it('test_insights_range_over_a_year_is_not_sent', async () => {
    const requests = serveInsights(insights);
    renderPage();
    await screen.findByText('The Long Walk');
    await userEvent.selectOptions(screen.getByLabelText('Range'), 'custom');
    // 365 days, both ends included: allowed.
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2025-12-01' } });
    await waitFor(() => expect(requests.at(-1)?.get('from')).toBe(localMidnight(2025, 11, 1)));
    expect(screen.queryByRole('alert')).toBeNull();

    // 366 days: its own message, and no request.
    const sent = requests.length;
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2025-11-30' } });
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Choose at most 365 days: the play log keeps only the last year.'
    );
    expect(requests).toHaveLength(sent);
  });

  it('test_insights_library_filter_reaches_request', async () => {
    const requests = serveInsights(insights);
    renderPage();
    await screen.findByText('The Long Walk');
    const library = screen.getByLabelText('Library');
    await within(library).findByRole('option', { name: 'Series' });
    await userEvent.selectOptions(library, 'library-2');
    await waitFor(() => expect(requests.at(-1)?.get('libraryId')).toBe('library-2'));
    await userEvent.selectOptions(library, '');
    await waitFor(() => expect(requests.at(-1)?.has('libraryId')).toBe(false));
  });

  it('test_insights_delivery_shows_unknown_executor_segment', async () => {
    serveInsights(() => ({
      ...insights(),
      delivery: { direct: 20, remux: 10, transcode: 12, transcodeGpu: 6, transcodeSoftware: 3 },
    }));
    renderPage();
    const delivery = await screen.findByRole('img', { name: /^Delivery/ });
    expect(delivery.getAttribute('aria-label')).toMatch(/6 on the GPU, 3 in software, 3 unknown/);
    expect(bars(delivery)).toHaveLength(5);
    expect(bars(delivery)[4].title).toMatch(/^Transcode, executor unknown: 3/);
    expect(screen.getByText('Transcode, executor unknown')).toBeInTheDocument();
  });

  it('shows no unknown segment when every transcode has an executor', async () => {
    serveInsights(insights);
    renderPage();
    const delivery = await screen.findByRole('img', { name: /^Delivery/ });
    expect(bars(delivery)).toHaveLength(4);
    expect(screen.queryByText('Transcode, executor unknown')).toBeNull();
  });

  it('test_insights_empty_range_renders_zeros', async () => {
    serveInsights(emptyInsights);
    renderPage();
    await screen.findByText('No titles were played in this range.');
    expect(kpi('Plays')).toBe('0');
    expect(kpi('Watch time')).toBe('0m');
    expect(kpi('Completed')).toBe('0%');
    expect(kpi('Peak streams')).toBe('0');
    expect(kpi('Viewers')).toBe('0');
    expect(screen.getByText('Nobody watched anything in this range.')).toBeInTheDocument();

    for (const name of [/^Plays per day/, /^Watch time per day/, /^Plays by hour of day/]) {
      const chart = screen.getByRole('img', { name });
      expect(bars(chart).every((bar) => bar.size === '0%')).toBe(true);
    }
    expect(screen.getByRole('img', { name: /^Delivery/ }).getAttribute('aria-label')).toMatch(
      /no plays/
    );
    expect(document.body.textContent).not.toMatch(/NaN|Infinity/);
    for (const element of document.body.querySelectorAll('[style],[title],[aria-label]')) {
      expect(element.outerHTML).not.toMatch(/NaN|Infinity/);
    }
  });

  it('shows a loading state, then an error when the request fails', async () => {
    let fail = () => {};
    const failed = new Promise<Response>((resolve) => {
      fail = () =>
        resolve(
          new Response(JSON.stringify({ code: 'internal', message: 'boom' }), { status: 500 })
        );
    });
    serveInsights(() => failed);
    renderPage();
    expect(await screen.findByRole('status')).toHaveTextContent('Loading insights…');
    fail();
    expect(await screen.findByRole('alert')).toHaveTextContent('Couldn’t load insights');
  });
});
