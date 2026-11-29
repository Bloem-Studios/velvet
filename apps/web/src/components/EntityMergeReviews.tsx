import React from 'react';
import { t } from '@lingui/core/macro';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import {
  decideSceneLinkReview,
  type MetadataMatchCandidate,
  type MetadataMatchDecision,
  type MetadataProvider,
} from '../platform/admin/metadataApi';
import { sceneLinkReviewsQuery } from '../platform/admin/metadataQueries';
import { queryKeys } from '../platform/query/keys';

interface EntityMergeReviewsProps {
  libraryId: string;
  entityId: string;
  entityName: string;
  provider: MetadataProvider;
}

interface Decision {
  item: MetadataMatchCandidate;
  decision: MetadataMatchDecision;
}

const primaryButton =
  'min-h-[40px] rounded-md bg-crimson-600 px-3 text-sm text-pearl-50 hover:bg-crimson-500 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-50';
const secondaryButton =
  'min-h-[40px] rounded-md border border-noir-600 px-3 text-sm text-pearl-100 hover:bg-noir-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-50';

// The provider stated the merge; otherwise the two entities only share its ID.
const isConfirmedMerge = (item: MetadataMatchCandidate): boolean =>
  (item.evidence as { confirmed?: unknown } | undefined)?.confirmed === true;

const survivorName = (item: MetadataMatchCandidate): string =>
  item.localEntities?.find((entity) => entity.id === item.matchedEntityId)?.name ??
  item.displayName;

/**
 * Match Review for upstream merges: the provider merged this entity into another one it also
 * knows, and Velvet holds both. Core moved the provider's scene links already; merging the two
 * local entities waits for the operator.
 */
const EntityMergeReviews: React.FC<EntityMergeReviewsProps> = ({
  libraryId,
  entityId,
  entityName,
  provider,
}) => {
  const client = useQueryClient();
  const reviews = useQuery({
    ...sceneLinkReviewsQuery(libraryId, provider.id, entityId),
    select: (items: MetadataMatchCandidate[]) =>
      items.filter((item) => item.kind === 'entity_merge'),
  });
  const decide = useMutation({
    mutationFn: ({ item, decision }: Decision) =>
      decideSceneLinkReview(libraryId, provider.id, item.id, decision),
    onSuccess: () =>
      Promise.all([
        client.invalidateQueries({
          queryKey: queryKeys.sceneLinkReviews(libraryId, provider.id, entityId),
        }),
        client.invalidateQueries({ queryKey: queryKeys.catalogEntity(libraryId, entityId) }),
        client.invalidateQueries({ queryKey: queryKeys.adminCatalogEntity(libraryId, entityId) }),
        client.invalidateQueries({ queryKey: queryKeys.scenesRoot() }),
      ]),
  });
  if (decide.isSuccess && decide.variables?.decision === 'merge') {
    const merged = survivorName(decide.variables.item);
    return (
      <p role="status" className="mt-3 text-sm text-pearl-300">
        {t`Merged ${entityName} into ${merged}.`}
      </p>
    );
  }
  const items = reviews.data ?? [];
  if (items.length === 0) return null;
  const busy = decide.isPending;
  return (
    <div className="mt-3 space-y-3">
      {items.map((item) => {
        const survivor = survivorName(item);
        const confirmed = isConfirmedMerge(item);
        return (
          <div
            key={item.id}
            role="group"
            aria-label={t`Review merge from ${provider.name}`}
            className="rounded-md border border-amber-700/60 bg-noir-900 p-3"
          >
            <p className="text-sm text-pearl-200">
              {confirmed
                ? t`${provider.name} merged ${entityName} into ${survivor}. Velvet keeps both, and their links from ${provider.name} now point to ${survivor}.`
                : t`${provider.name} gives ${entityName} the ID ${survivor} already has. Velvet keeps both and moved no links.`}
            </p>
            <div className="mt-2 flex flex-wrap gap-2">
              <button
                type="button"
                disabled={busy}
                className={primaryButton}
                onClick={() => decide.mutate({ item, decision: 'merge' })}
              >
                {t`Merge into ${survivor}`}
              </button>
              <button
                type="button"
                disabled={busy}
                className={secondaryButton}
                onClick={() => decide.mutate({ item, decision: 'keep_separate' })}
              >
                {t`Keep separate`}
              </button>
            </div>
            {decide.isError && decide.variables?.item.id === item.id && (
              <p role="alert" className="mt-2 text-sm text-crimson-300">
                {decide.error instanceof Error ? decide.error.message : t`Try again`}
              </p>
            )}
          </div>
        );
      })}
    </div>
  );
};

export default EntityMergeReviews;
