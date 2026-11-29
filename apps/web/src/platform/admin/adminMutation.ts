import {
  useMutation,
  useQueryClient,
  type QueryClient,
  type UseMutationResult,
} from '@tanstack/react-query';

/**
 * An admin write together with its cache consequences. Each admin area module declares these
 * next to its reads, so a page runs the write and never decides which reads it touched.
 *
 * `onSuccess` / `onError` receive the QueryClient. Return a promise when the mutation must stay
 * pending until the refreshed reads arrive; otherwise fire-and-forget.
 */
export interface AdminMutation<TData, TVariables> {
  mutationFn: (variables: TVariables) => Promise<TData>;
  onSuccess?: (client: QueryClient, data: TData, variables: TVariables) => unknown;
  onError?: (client: QueryClient, error: Error, variables: TVariables) => unknown;
}

/** Page reactions (form resets, notices). They run after the cache consequences. */
export interface AdminMutationCallbacks<TData, TVariables> {
  onSuccess?: (data: TData, variables: TVariables) => unknown;
  onError?: (error: Error, variables: TVariables) => unknown;
}

export const defineAdminMutation = <TData, TVariables = void>(
  mutation: AdminMutation<TData, TVariables>
): AdminMutation<TData, TVariables> => mutation;

/** Runs a mutation and its cache consequences outside React (tests, scripts). */
export const runAdminMutation = async <TData, TVariables>(
  client: QueryClient,
  mutation: AdminMutation<TData, TVariables>,
  variables: TVariables
): Promise<TData> => {
  let data: TData;
  try {
    data = await mutation.mutationFn(variables);
  } catch (error) {
    await mutation.onError?.(client, error as Error, variables);
    throw error;
  }
  await mutation.onSuccess?.(client, data, variables);
  return data;
};

export function useAdminMutation<TData, TVariables>(
  mutation: AdminMutation<TData, TVariables>,
  callbacks: AdminMutationCallbacks<TData, TVariables> = {}
): UseMutationResult<TData, Error, TVariables> {
  const client = useQueryClient();
  return useMutation<TData, Error, TVariables>({
    mutationFn: mutation.mutationFn,
    onSuccess: async (data, variables) => {
      await mutation.onSuccess?.(client, data, variables);
      await callbacks.onSuccess?.(data, variables);
    },
    onError: async (error, variables) => {
      await mutation.onError?.(client, error, variables);
      await callbacks.onError?.(error, variables);
    },
  });
}
