import { queryOptions } from '@tanstack/react-query';

import { fetchEffectiveClientPolicy, type ClientDeviceClass } from '../policy/clientPolicy';
import { queryKeys } from './keys';

export const effectiveClientPolicyQueryOptions = (
  libraryId: string,
  deviceClass: ClientDeviceClass,
  subject?: string | null
) =>
  queryOptions({
    queryKey: queryKeys.clientPolicyEffective(deviceClass, libraryId, subject),
    queryFn: ({ signal }) => fetchEffectiveClientPolicy(libraryId, signal, deviceClass),
    staleTime: 0,
    refetchInterval: (state) => Math.min(state.state.data?.cacheTtlSeconds ?? 30, 300) * 1000,
    refetchOnWindowFocus: true,
    // This legacy fetch does not retain HTTP retry metadata. Decline automatic replay.
    retry: false,
  });
