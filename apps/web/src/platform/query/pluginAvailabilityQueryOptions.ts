import { queryOptions } from '@tanstack/react-query';

import { fetchPluginAvailability } from '../../plugins/availability';
import { queryKeys } from './keys';

export const pluginAvailabilityQueryOptions = () =>
  queryOptions({
    queryKey: queryKeys.pluginAvailability(),
    queryFn: fetchPluginAvailability,
    staleTime: 60_000,
  });
