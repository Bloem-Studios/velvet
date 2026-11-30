import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query';

import {
  getBloemActivityInsights,
  getBloemActivityPerson,
  listBloemActivityAccounts,
  listBloemLiveActivity,
  listBloemPlayHistory,
  stopBloemLiveSession,
  type BloemActivityAccount,
  type BloemActivityInsights,
  type BloemActivityPerson,
  type BloemLiveSession,
  type BloemPlayHistoryEntry,
  type BloemPlayHistoryPage,
} from '../../platform/velvet/generated';
import { callVelvetSdk, compatibleVelvetSignal } from '../../platform/velvet/sdkTransport';

export type {
  BloemActivityAccount,
  BloemActivityInsights,
  BloemActivityPerson,
  BloemLiveSession,
  BloemPlayHistoryEntry,
  BloemPlayHistoryPage,
};

export type DeliveryIntent = 'direct' | 'remux' | 'transcode';

/** The Play History filters as the page holds them; an empty string means "any". */
export interface PlayHistoryFilter {
  accountDigest: string;
  libraryId: string;
  /** Title search, already debounced. */
  q: string;
  /** First local day shown, YYYY-MM-DD. */
  from: string;
  /** Last local day shown (inclusive), YYYY-MM-DD. */
  to: string;
  completed: '' | 'true' | 'false';
  intent: '' | DeliveryIntent;
}

export const emptyPlayHistoryFilter: PlayHistoryFilter = {
  accountDigest: '',
  libraryId: '',
  q: '',
  from: '',
  to: '',
  completed: '',
  intent: '',
};

const HISTORY_PAGE_SIZE = 50;
const LIVE_POLL_INTERVAL_MS = 5_000;
const PERSON_POLL_INTERVAL_MS = 10_000;

/**
 * Local midnight of a YYYY-MM-DD day, `addDays` later, as an RFC 3339 instant. The server reads a
 * bare date as UTC midnight, so the browser sends its own midnight to cover the viewer's days.
 */
export const localMidnight = (day: string, addDays = 0): string | null => {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day);
  if (!match) return null;
  const date = new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]) + addDays);
  return Number.isNaN(date.getTime()) ? null : date.toISOString();
};

/** True when both days are set and the last is before the first (the server would refuse it). */
export const isDateRangeReversed = (filter: Pick<PlayHistoryFilter, 'from' | 'to'>): boolean =>
  Boolean(filter.from && filter.to && filter.to < filter.from);

export const listLiveActivity = async (signal?: AbortSignal): Promise<BloemLiveSession[]> =>
  (
    await callVelvetSdk(() =>
      listBloemLiveActivity({ signal: compatibleVelvetSignal(signal), throwOnError: true })
    )
  ).items;

export const stopSession = async (sessionId: string): Promise<void> => {
  await callVelvetSdk(() => stopBloemLiveSession({ path: { sessionId }, throwOnError: true }));
};

export const listPlayHistory = async (
  filter: PlayHistoryFilter,
  cursor: string | null,
  signal?: AbortSignal
): Promise<BloemPlayHistoryPage> => {
  const from = filter.from ? localMidnight(filter.from) : null;
  // `to` is exclusive on the server: midnight after the last day shown.
  const to = filter.to ? localMidnight(filter.to, 1) : null;
  return callVelvetSdk(() =>
    listBloemPlayHistory({
      query: {
        limit: HISTORY_PAGE_SIZE,
        ...(filter.accountDigest ? { accountDigest: filter.accountDigest } : {}),
        ...(filter.libraryId ? { libraryId: filter.libraryId } : {}),
        ...(filter.q.trim() ? { q: filter.q.trim() } : {}),
        ...(filter.intent ? { intent: filter.intent } : {}),
        ...(filter.completed ? { completed: filter.completed } : {}),
        ...(from ? { from } : {}),
        ...(to ? { to } : {}),
        ...(cursor ? { cursor } : {}),
      },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );
};

export const listActivityAccounts = async (signal?: AbortSignal): Promise<BloemActivityAccount[]> =>
  (
    await callVelvetSdk(() =>
      listBloemActivityAccounts({ signal: compatibleVelvetSignal(signal), throwOnError: true })
    )
  ).items;

/** The Insights range and library, as local days; an empty libraryId means every library. */
export interface InsightsFilter {
  /** First local day, YYYY-MM-DD. */
  from: string;
  /** Last local day (inclusive), YYYY-MM-DD. */
  to: string;
  libraryId: string;
}

/** The browser's IANA time zone, for the server's day and hour buckets; undefined if unknown. */
const browserTimeZone = (): string | undefined => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || undefined;
  } catch {
    return undefined;
  }
};

export const getInsights = async (
  filter: InsightsFilter,
  signal?: AbortSignal
): Promise<BloemActivityInsights> => {
  const from = localMidnight(filter.from);
  // `to` is exclusive on the server: midnight after the last day shown.
  const to = localMidnight(filter.to, 1);
  if (!from || !to) throw new Error('insights range is not complete');
  const tz = browserTimeZone();
  return callVelvetSdk(() =>
    getBloemActivityInsights({
      query: {
        from,
        to,
        ...(filter.libraryId ? { libraryId: filter.libraryId } : {}),
        ...(tz ? { tz } : {}),
      },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );
};

export const getActivityPerson = async (
  accountDigest: string,
  signal?: AbortSignal
): Promise<BloemActivityPerson> =>
  callVelvetSdk(() =>
    getBloemActivityPerson({
      path: { accountDigest },
      signal: compatibleVelvetSignal(signal),
      throwOnError: true,
    })
  );

/**
 * The Bloem activity query keys. They live here, not in upstream's platform/query/keys.ts, so the
 * fork does not touch that file; nothing upstream reads or invalidates them.
 */
export const bloemActivityKeys = {
  live: () => ['bloem', 'activity', 'live'] as const,
  history: (filter: PlayHistoryFilter) => ['bloem', 'activity', 'history', filter] as const,
  accounts: () => ['bloem', 'activity', 'accounts'] as const,
  insights: (filter: InsightsFilter) => ['bloem', 'activity', 'insights', filter] as const,
  person: (accountDigest: string) => ['bloem', 'activity', 'person', accountDigest] as const,
};

/** Sessions playing now; refreshed every 5 s while the page is visible. */
export const liveActivityQueryOptions = () =>
  queryOptions({
    queryKey: bloemActivityKeys.live(),
    queryFn: ({ signal }) => listLiveActivity(signal),
    refetchInterval: LIVE_POLL_INTERVAL_MS,
    refetchIntervalInBackground: false,
  });

export const historyInfiniteQueryOptions = (filter: PlayHistoryFilter) =>
  infiniteQueryOptions({
    queryKey: bloemActivityKeys.history(filter),
    queryFn: ({ signal, pageParam }) => listPlayHistory(filter, pageParam, signal),
    initialPageParam: null as string | null,
    getNextPageParam: (page) => page.nextCursor ?? undefined,
    enabled: !isDateRangeReversed(filter),
  });

export const accountsQueryOptions = () =>
  queryOptions({
    queryKey: bloemActivityKeys.accounts(),
    queryFn: ({ signal }) => listActivityAccounts(signal),
    staleTime: 60_000,
  });

/** The longest Insights range, in days: the play log keeps a year (the default retention). */
export const INSIGHTS_MAX_DAYS = 365;

/** Calendar days from `from` to `to`, both included; null unless both are YYYY-MM-DD days. */
const rangeDays = (filter: Pick<InsightsFilter, 'from' | 'to'>): number | null => {
  const day = (value: string): number | null => {
    const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value);
    return match ? Date.UTC(Number(match[1]), Number(match[2]) - 1, Number(match[3])) : null;
  };
  const from = day(filter.from);
  const to = day(filter.to);
  return from === null || to === null ? null : Math.round((to - from) / 86_400_000) + 1;
};

/** True when the range covers more than INSIGHTS_MAX_DAYS days (it is not requested). */
export const isInsightsRangeTooLong = (filter: Pick<InsightsFilter, 'from' | 'to'>): boolean =>
  (rangeDays(filter) ?? 0) > INSIGHTS_MAX_DAYS;

/** Insights for a complete, forward range of at most a year; nothing is requested otherwise. */
export const insightsQueryOptions = (filter: InsightsFilter) =>
  queryOptions({
    queryKey: bloemActivityKeys.insights(filter),
    queryFn: ({ signal }) => getInsights(filter, signal),
    enabled:
      localMidnight(filter.from) !== null &&
      localMidnight(filter.to) !== null &&
      !isDateRangeReversed(filter) &&
      !isInsightsRangeTooLong(filter),
    placeholderData: (previous) => previous,
  });

/** One person's activity; refreshed every 10 s while the panel is open and the page is visible. */
export const personQueryOptions = (accountDigest: string) =>
  queryOptions({
    queryKey: bloemActivityKeys.person(accountDigest),
    queryFn: ({ signal }) => getActivityPerson(accountDigest, signal),
    refetchInterval: PERSON_POLL_INTERVAL_MS,
    refetchIntervalInBackground: false,
  });
