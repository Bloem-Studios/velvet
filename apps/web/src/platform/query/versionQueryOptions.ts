import { queryOptions } from '@tanstack/react-query';

import { queryKeys } from './keys';

export interface VersionInfo {
  buildTime: string;
  name: string;
  version: string;
}

const fetchVersionInfo = async (): Promise<VersionInfo> => {
  const response = await fetch('/api/version');

  if (!response.ok) {
    throw new Error(`HTTP ${response.status}: ${response.statusText}`);
  }

  return (await response.json()) as VersionInfo;
};

export const versionQueryOptions = () =>
  queryOptions({
    queryKey: queryKeys.version(),
    queryFn: fetchVersionInfo,
    retry: false,
    staleTime: Infinity,
    gcTime: Infinity,
  });
