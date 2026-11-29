import { QueryClient } from '@tanstack/react-query';
import { VelvetSdkError } from '../velvet/velvetSdkError';
import { applyPersistedQueryDefaults } from './persistedQueryScopes';

const MAX_RETRIES = 2;
const MAX_RETRY_DELAY_MS = 30_000;
const RETRYABLE_STATUS = new Set([429, 502, 503, 504]);

const retryOverloadedRead = (failureCount: number, error: Error): boolean =>
  failureCount < MAX_RETRIES &&
  error instanceof VelvetSdkError &&
  !(error.status === 503 && error.code === 'user_data_unavailable') &&
  (error.method === 'GET' || error.method === 'HEAD') &&
  RETRYABLE_STATUS.has(error.status ?? 0) &&
  (error.retryAfterMs ?? 0) <= MAX_RETRY_DELAY_MS;

const overloadRetryDelay = (attempt: number, error: Error): number => {
  const serverDelay = error instanceof VelvetSdkError ? (error.retryAfterMs ?? 0) : 0;
  const delay = Math.max(serverDelay, 1000 * 2 ** attempt);
  return delay + Math.random() * Math.min(500, MAX_RETRY_DELAY_MS - delay);
};

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 30_000,
      // Persisted scopes get a longer gcTime below; see persistedQueryScopes.
      gcTime: 5 * 60_000,
      refetchOnWindowFocus: false,
      retry: retryOverloadedRead,
      retryDelay: overloadRetryDelay,
    },
  },
});

applyPersistedQueryDefaults(queryClient);
