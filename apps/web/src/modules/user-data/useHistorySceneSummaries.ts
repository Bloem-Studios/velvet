import { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';

import { queryKeys } from '../../platform/query/keys';
import { listSceneSummaries } from '../../platform/velvet/canonicalScenesSdk';
import { readAccountQuery, useAccountKey } from '../../platform/query/accountQueries';
import type { ViewingHistory } from './viewingHistory';

const sceneIDPattern = /^[a-z0-9][a-z0-9-]{0,63}$/i;
const SCENE_SUMMARY_BATCH_LIMIT = 50;

/** An answer's missing IDs are unavailable. While offline or on error, use the saved entries. */
export function useHistorySceneSummaries(entries: readonly ViewingHistory[]) {
  const account = useAccountKey();
  const ids = useMemo(
    () =>
      [...new Set(entries.filter((entry) => !entry.unavailable).map((entry) => entry.id))]
        .filter((id) => sceneIDPattern.test(id))
        .sort(),
    [entries]
  );
  const query = useQuery({
    queryKey: queryKeys.historySceneSummaries(account, ids),
    queryFn: ({ signal }) =>
      readAccountQuery(account, async () => {
        const batches = [];
        for (let start = 0; start < ids.length; start += SCENE_SUMMARY_BATCH_LIMIT) {
          batches.push(
            listSceneSummaries(ids.slice(start, start + SCENE_SUMMARY_BATCH_LIMIT), signal)
          );
        }
        return (await Promise.all(batches)).flatMap(({ items }) => items);
      }),
    enabled: ids.length > 0,
    // Recheck Account Scope when the history surface is opened again.
    staleTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    select: (items) => new Map(items.map(({ requestedId, scene }) => [requestedId, scene])),
  });

  return { summaries: query.data, loading: query.isLoading };
}
