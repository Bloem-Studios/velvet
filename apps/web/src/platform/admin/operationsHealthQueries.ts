import { queryOptions } from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import {
  listRecentAuthorizationEvents,
  readComponentHealth,
  readPluginRetirement,
} from './operationsHealthApi';

export const componentHealthQuery = () =>
  queryOptions({
    queryKey: queryKeys.componentHealth(),
    queryFn: ({ signal }) => readComponentHealth(signal),
    refetchInterval: 30_000,
  });

export const authorizationAuditQuery = () =>
  queryOptions({
    queryKey: queryKeys.authorizationAudit(),
    queryFn: ({ signal }) => listRecentAuthorizationEvents(signal),
  });

export const pluginRetirementQuery = () =>
  queryOptions({
    queryKey: queryKeys.pluginRetirement(),
    queryFn: ({ signal }) => readPluginRetirement(signal),
    staleTime: Infinity,
  });
