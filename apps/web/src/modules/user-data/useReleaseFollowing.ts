import { queryKeys } from '../../platform/query/keys';
import { useEffect } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { useSessionAuth } from '../../app/context/SessionAuthProvider';
import { readAccountQuery, useAccountKey } from '../../platform/query/accountQueries';
import { readReleaseFollowing } from './releaseFollowing';
export function useReleaseFollowing() {
  const { isLoading } = useSessionAuth();
  const account = useAccountKey();
  const client = useQueryClient();
  const key = queryKeys.releaseFollowing(account);
  const query = useQuery({
    queryKey: key,
    queryFn: () => readAccountQuery(account, readReleaseFollowing),
    enabled: !isLoading,
    staleTime: 15_000,
    retry: false,
  });
  useEffect(() => {
    const update = () => {
      void client.invalidateQueries({ queryKey: queryKeys.releaseFollowing(account) });
    };
    window.addEventListener('releaseFollowingUpdated', update);
    window.addEventListener('storage', update);
    return () => {
      window.removeEventListener('releaseFollowingUpdated', update);
      window.removeEventListener('storage', update);
    };
  }, [account, client]);
  return query;
}
