import { useQuery } from '@tanstack/react-query';

import { versionQueryOptions } from '../platform/query/versionQueryOptions';

export const useVersion = () => {
  const { data, error, isLoading } = useQuery(versionQueryOptions());

  return {
    versionInfo: data || null,
    loading: isLoading,
    error: error instanceof Error ? error.message : error ? 'Unknown error' : null,
  };
};
