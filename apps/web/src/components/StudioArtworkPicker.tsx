import React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { t } from '@lingui/core/macro';

import { queryKeys } from '../platform/query/keys';
import { refreshCatalogEntity } from '../platform/admin/catalogEntitiesQueries';
import {
  getCatalogArtwork,
  rejectStudioMarkCrop,
  selectCatalogArtwork,
  undoStudioMarkCropRejection,
  type ArtworkTarget,
  type CatalogArtwork,
} from '../platform/velvet/generatedAssetsSdk';
import PolicyImage from './PolicyImage';
import StudioArtwork from './StudioArtwork';
import type { StudioArtworkSource } from './studioArtworkChoice';

/** The recipe of an emblem the server cut from the studio's logo. */
const DERIVED_STUDIO_MARK_RECIPE = 'derived-studio-mark-v1';

/** The candidate source the server names a cut emblem by. */
const DERIVED_SOURCE = 'derived';

/** A candidate's source as a person reads it: a provider, or the cut. */
const sourceLabel = (source: string): string =>
  source === DERIVED_SOURCE ? t`Cut from logo` : source;

/**
 * A studio's logo or mark candidates, the bound one selected; a person's pick
 * applies at once. The mark section also previews the client sizes and holds
 * the control over an emblem the server cut.
 */
export default function StudioArtworkPicker({
  libraryId,
  studioId,
  role,
  imagesAllowed,
  studio,
}: {
  libraryId: string;
  studioId: string;
  role: 'logo' | 'mark';
  imagesAllowed: boolean;
  /** The studio, for the mark's size previews. */
  studio?: StudioArtworkSource;
}) {
  const queryClient = useQueryClient();
  const target: ArtworkTarget = {
    libraryId,
    targetId: studioId,
    targetKind: 'studio',
    role,
  };
  const artwork = useQuery({
    queryKey: queryKeys.catalogArtwork(target),
    queryFn: ({ signal }) => getCatalogArtwork(target, signal),
    retry: false,
  });
  const selection = useMutation({
    mutationFn: (assetId: string) => selectCatalogArtwork(target, assetId),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: queryKeys.catalogArtwork(target) });
      refreshCatalogEntity(queryClient, libraryId, 'studio', studioId);
    },
  });
  const candidates = artwork.data?.candidates ?? [];
  const title = role === 'logo' ? t`Studio logo` : t`Studio mark`;

  return (
    <section aria-label={title}>
      <h2 className="text-sm font-medium text-pearl-200">{title}</h2>
      {role === 'mark' && (
        <p className="mt-1 text-sm text-pearl-400">
          {t`The square image shown in chips and small tiles. Without one, small places show the studio's initials and large ones the logo.`}
        </p>
      )}
      {artwork.isPending ? (
        <p role="status" className="mt-3 text-sm text-pearl-500">{t`Loading artwork…`}</p>
      ) : artwork.isError ? (
        <p role="alert" className="mt-3 text-sm text-pearl-400">
          {t`Artwork could not be loaded.`}{' '}
          <button
            type="button"
            className="min-h-[44px] underline"
            onClick={() => artwork.refetch()}
          >
            {t`Try again`}
          </button>
        </p>
      ) : (
        <>
          {role === 'mark' && studio && (
            <StudioMarkStatus
              studio={studio}
              artwork={artwork.data}
              target={target}
              imagesAllowed={imagesAllowed}
            />
          )}
          {candidates.length === 0 ? (
            <p className="mt-3 text-sm text-pearl-500">
              {role === 'logo'
                ? t`No provider artwork has been imported yet.`
                : t`No square image or cut emblem is available.`}
            </p>
          ) : (
            <ul
              className={`mt-3 grid gap-3 ${role === 'logo' ? 'grid-cols-2 sm:grid-cols-3' : 'grid-cols-3 sm:grid-cols-5'}`}
            >
              {candidates.map((candidate, index) => (
                <li key={`${candidate.source}-${candidate.assetId}`}>
                  <button
                    type="button"
                    aria-label={t`Select ${sourceLabel(candidate.source)} artwork ${index + 1}`}
                    aria-pressed={candidate.selected}
                    disabled={selection.isPending || candidate.status !== 'ready' || !candidate.url}
                    onClick={() => selection.mutate(candidate.assetId)}
                    className={`w-full overflow-hidden rounded-md border text-start focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:cursor-default ${
                      candidate.selected
                        ? 'border-crimson-400'
                        : 'border-noir-700 hover:border-pearl-500'
                    }`}
                  >
                    {candidate.status === 'ready' && candidate.url ? (
                      <PolicyImage
                        allowed={imagesAllowed}
                        src={candidate.url}
                        alt=""
                        loading="lazy"
                        className={`${role === 'logo' ? 'aspect-video' : 'aspect-square p-2'} w-full bg-noir-900 object-contain`}
                      />
                    ) : (
                      <div
                        className={`flex ${role === 'logo' ? 'aspect-video' : 'aspect-square'} items-center justify-center bg-noir-900 text-sm text-pearl-500`}
                      >
                        {candidate.status === 'failed' ? t`Generation failed` : t`Processing…`}
                      </div>
                    )}
                    <span className="block truncate px-2 py-2 text-sm text-pearl-200">
                      {sourceLabel(candidate.source)}
                      {candidate.selected ? t` · Selected` : ''}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
          )}
        </>
      )}
      {selection.isError && (
        <p role="alert" className="mt-2 text-sm text-crimson-300">
          {role === 'logo' ? t`The logo could not be changed.` : t`The mark could not be changed.`}
        </p>
      )}
    </section>
  );
}

/**
 * How the studio reads at the client sizes, and the
 * administrator's control over an emblem the server cut from the logo: shown
 * only for a cut, with its status, and its undo once rejected.
 */
export function StudioMarkStatus({
  studio,
  artwork,
  target,
  imagesAllowed,
}: {
  studio: StudioArtworkSource;
  artwork: CatalogArtwork;
  target: ArtworkTarget;
  imagesAllowed: boolean;
}) {
  const queryClient = useQueryClient();
  const change = useMutation({
    mutationFn: (reject: boolean) =>
      reject
        ? rejectStudioMarkCrop(target.libraryId, target.targetId)
        : undoStudioMarkCropRejection(target.libraryId, target.targetId),
    onSuccess: (next) => {
      queryClient.setQueryData(queryKeys.catalogArtwork(target), next);
      refreshCatalogEntity(queryClient, target.libraryId, 'studio', target.targetId);
    },
  });
  const isCut =
    artwork.recipeVersion === DERIVED_STUDIO_MARK_RECIPE && artwork.status !== 'missing';
  // The previews follow what the server answers now, not a stale entity.
  const shown: StudioArtworkSource = {
    ...studio,
    markUrl: artwork.status === 'ready' ? artwork.url : undefined,
    markTone: artwork.status === 'ready' ? artwork.tone : undefined,
  };
  return (
    <div className="mt-3 space-y-3">
      <div className="flex items-end gap-4" aria-label={t`Mark previews`} role="group">
        <figure className="flex flex-col items-center gap-1">
          <StudioArtwork studio={shown} size={24} allowed={imagesAllowed} />
          <figcaption className="text-xs text-pearl-500">{t`Chip`}</figcaption>
        </figure>
        <figure className="flex flex-col items-center gap-1">
          <StudioArtwork
            studio={shown}
            size={96}
            allowed={imagesAllowed}
            className="rounded-md border border-noir-700 bg-noir-900 p-2"
          />
          <figcaption className="text-xs text-pearl-500">{t`Tile`}</figcaption>
        </figure>
      </div>
      {artwork.cropRejected ? (
        <div className="flex flex-wrap items-center gap-3" data-studio-mark-crop="rejected">
          <p role="status" className="text-sm text-pearl-300">
            {t`Cut emblem rejected. No emblem will be cut from this studio's logo until you undo this.`}
          </p>
          <button
            type="button"
            disabled={change.isPending}
            onClick={() => change.mutate(false)}
            className="min-h-[44px] rounded-md border border-noir-600 px-4 text-sm text-pearl-200 hover:bg-noir-700 focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-60"
          >{t`Undo rejection`}</button>
        </div>
      ) : isCut ? (
        <div className="flex flex-wrap items-center gap-3" data-studio-mark-crop="cut">
          <p role="status" className="text-sm text-pearl-300">
            {t`This mark was cut automatically from the studio's logo.`}
          </p>
          <button
            type="button"
            disabled={change.isPending}
            onClick={() => change.mutate(true)}
            className="min-h-[44px] rounded-md border border-noir-600 px-4 text-sm text-pearl-200 hover:bg-noir-700 focus-visible:ring-2 focus-visible:ring-crimson-400 disabled:opacity-60"
          >{t`Reject cut`}</button>
        </div>
      ) : null}
      {change.isError && (
        <p role="alert" className="text-sm text-crimson-300">{t`The cut could not be changed.`}</p>
      )}
    </div>
  );
}
