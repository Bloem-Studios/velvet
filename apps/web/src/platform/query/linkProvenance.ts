import type { QueryClient } from '@tanstack/react-query';

/**
 * Queries whose answers carry link provenance, which the server sends to administrators only:
 * a scene's relationship lists and its Match Review linking items.
 */
export const isLinkProvenanceQuery = (key: readonly unknown[]): boolean =>
  key[0] === 'velvet' &&
  ((key[1] === 'scene' && key[3] === 'relationships') || key[1] === 'scene-link-reviews');

/**
 * Drops cached provenance when the account or its administrator role changes, so a tab never
 * shows one account's link sources to the next. Mounted queries refetch as the new account.
 */
export const forgetLinkProvenance = (client: QueryClient): Promise<void> =>
  client.resetQueries({ predicate: (query) => isLinkProvenanceQuery(query.queryKey) });

/** The identity provenance answers depend on: the account and whether it is an administrator. */
export const linkProvenanceViewer = (account: string | null, isAdmin: boolean): string =>
  `${account ?? ''}\0${isAdmin ? 'admin' : 'viewer'}`;
