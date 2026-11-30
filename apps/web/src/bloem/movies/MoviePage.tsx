import React, { useCallback, useMemo, useState } from 'react';
import { Link } from '@tanstack/react-router';
import { useQuery } from '@tanstack/react-query';
import { FilmIcon, PencilSquareIcon, PlayIcon } from '@heroicons/react/24/solid';
import { t } from '@lingui/core/macro';

import { useSessionAuth } from '../../app/context/SessionAuthProvider';
import { useScopedClientPolicy } from '../../app/context/ClientPolicyProvider';
import { ClampedDescription, StarringLine } from '../../app/pages/sceneDetailSections';
import CanonicalPlaybackPlayer from '../../components/CanonicalPlaybackPlayer';
import LoadErrorState from '../../components/LoadErrorState';
import PolicyImage from '../../components/PolicyImage';
import { useSceneMiniPlayerHandoff } from '../../app/pages/useSceneMiniPlayerHandoff';
import { useBackOriginTitle } from '../../platform/router/backOriginTitles';
import type { CoreResumeProtection } from '../../modules/playback/coreResumeProtection';
import { useScenePlayback } from '../../modules/playback/useScenePlayback';
import { hasAdminAccess } from '../../platform/admin/access';
import { catalogArtworkQuery } from '../../platform/admin/generatedAssetsQueries';
import {
  canonicalSceneQueryOptions,
  sceneRelationshipsQueryOptions,
} from '../../platform/velvet/canonicalSceneQueries';
import {
  canonicalPlaybackOptions,
  readySeekThumbnailUrl,
  sceneVRView,
  selectCanonicalPlayback,
} from '../../platform/velvet/canonicalPlaybackSelection';
import { useSceneCoverDisplay } from '../../platform/velvet/sceneCoverDisplay';
import { formatContainer } from './formatContainer';
import { formatRuntime } from './formatRuntime';
import MovieBackLink from './MovieBackLink';

// Bloem: a movie's page, shown instead of upstream's scene page in a movie library. Play embeds
// upstream's CanonicalPlaybackPlayer with the same resume read (useScenePlayback) the scene page
// uses, so resume and progress reporting stay Velvet's own. Mini-player hand-off, scroll docking
// and clips are left to the scene page.

const releaseYear = (releaseDate: string | undefined): string =>
  /^\d{4}/.exec(releaseDate ?? '')?.[0] ?? '';

const formatBytes = (bytes: number | undefined): string => {
  if (!bytes || !Number.isFinite(bytes) || bytes <= 0) return '';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit += 1;
  }
  return `${unit === 0 ? value : value.toFixed(1)} ${units[unit]}`;
};

const linkClass =
  'text-crimson-400 underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400';
const actionClass =
  'inline-flex min-h-[44px] items-center gap-2 rounded-md px-4 text-sm font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400';

const MoviePage: React.FC<{ sceneId: string }> = ({ sceneId }) => {
  const { user } = useSessionAuth();
  const isAdmin = hasAdminAccess(user);
  const sceneQuery = useQuery(canonicalSceneQueryOptions(sceneId));
  const scene = sceneQuery.data;
  const libraryId = scene?.library.id ?? '';
  const clientPolicy = useScopedClientPolicy(libraryId);
  const performers = useQuery({
    ...sceneRelationshipsQueryOptions(sceneId, 'performer'),
    enabled: Boolean(scene),
  });
  const studios = useQuery({
    ...sceneRelationshipsQueryOptions(sceneId, 'studio'),
    enabled: Boolean(scene),
  });
  // A 404 (no backdrop uploaded) or an unready asset is an error or empty here, not a failure.
  const backdropQuery = useQuery({
    ...catalogArtworkQuery(
      libraryId && clientPolicy.imagesAllowed
        ? { libraryId, targetKind: 'scene', targetId: sceneId, role: 'backdrop' }
        : null
    ),
    retry: false,
  });
  const { display: cover, onError: onCoverError } = useSceneCoverDisplay(scene ?? {});
  const coverUrl = cover.kind === 'placeholder' ? '' : cover.url;
  const backdropUrl =
    backdropQuery.data?.status === 'ready' && backdropQuery.data.url ? backdropQuery.data.url : '';

  const playbackOptions = useMemo(() => canonicalPlaybackOptions(scene), [scene]);
  const selected = selectCanonicalPlayback(playbackOptions, undefined, 'flat');
  const playable = Boolean(selected?.rendition.availability.some((location) => location.available));
  const [playing, setPlaying] = useState(false);
  // The next page's back link names this movie.
  useBackOriginTitle(scene?.title);
  // As upstream's scene page: a movie held by the mini player hands its live position back, and
  // the page player takes over from it.
  const miniPlayerHandoff = useSceneMiniPlayerHandoff(
    scene && selected && sceneId === scene.id
      ? {
          sceneId: scene.id,
          libraryId: scene.library.id,
          renditionId: selected.rendition.id,
          title: scene.title,
          poster: clientPolicy.imagesAllowed && coverUrl ? coverUrl : undefined,
          duration: selected.rendition.durationMs / 1000,
          vttPath: readySeekThumbnailUrl(selected.rendition.seekAssets),
          ...sceneVRView(playbackOptions, selected),
        }
      : null
  );
  const showPlayer = playing || miniPlayerHandoff.initialPosition !== undefined;
  const playback = useScenePlayback({
    sceneId: showPlayer ? sceneId : undefined,
    editionId: selected?.edition.id,
    libraryId: showPlayer ? libraryId : undefined,
    durationSeconds: selected ? selected.rendition.durationMs / 1000 : undefined,
    handoffSeconds: miniPlayerHandoff.initialPosition,
    handoffKeepsSavedResume: miniPlayerHandoff.keepSavedResume,
    handoffAccountEpoch: miniPlayerHandoff.resumeAccountEpoch,
    surface: 'flat',
  });
  const { onPlaybackStateChange: reportHandoffPlaybackState } = miniPlayerHandoff;
  const { keepSavedResume, resumeAccountEpoch } = playback;
  const onPlayerPlaybackStateChange = useCallback(
    (isPlaying: boolean, resumeProtection?: CoreResumeProtection, position?: number) =>
      reportHandoffPlaybackState(
        isPlaying,
        keepSavedResume,
        resumeAccountEpoch,
        resumeProtection,
        position
      ),
    [keepSavedResume, reportHandoffPlaybackState, resumeAccountEpoch]
  );

  if (sceneQuery.isError) {
    return (
      <LoadErrorState
        title={t`The movie could not be loaded.`}
        description={t`Check your connection and try again.`}
        retryLabel={t`Try Again`}
        onRetry={() => void sceneQuery.refetch()}
      />
    );
  }
  if (!scene) {
    return (
      <div role="status" className="px-4 py-12 text-center text-sm text-pearl-500">
        {t`Loading movie…`}
      </div>
    );
  }

  const year = releaseYear(scene.releaseDate);
  const durationMs = selected?.rendition.durationMs ?? 0;
  const runtime = formatRuntime(durationMs);
  const rendition = selected?.rendition;
  const director = scene.director?.trim() ?? '';
  const studioList = studios.data ?? [];
  const tmdb = scene.externalAliases.find(
    (alias) => alias.namespace.toLowerCase() === 'tmdb' && alias.externalId.trim() !== ''
  );
  const files: Array<[string, string]> = [];
  if (rendition) {
    const resolution =
      rendition.width > 0 && rendition.height > 0 ? `${rendition.width}×${rendition.height}` : '';
    files.push(
      [t`Container`, formatContainer(rendition.container)],
      [t`Resolution`, resolution],
      [t`Video`, rendition.videoCodec.toUpperCase()],
      [t`Audio`, rendition.audioCodec.toUpperCase()],
      [t`Size`, formatBytes(rendition.blob?.sizeBytes)]
    );
  }
  const shownFiles = files.filter(([, value]) => value !== '');
  const heroImage = backdropUrl || coverUrl;

  return (
    <article className="mx-auto min-h-full max-w-6xl px-4 py-6 pb-32 sm:px-6 lg:px-8">
      <MovieBackLink
        libraryId={libraryId}
        className="inline-flex min-h-[44px] items-center gap-2 text-sm text-pearl-500 transition-colors hover:text-pearl-200"
      />

      {showPlayer && selected && playable && playback.ready ? (
        <section
          aria-label={t`Playback`}
          className="mt-2 overflow-hidden rounded-xl bg-black shadow-2xl shadow-black/40"
        >
          <CanonicalPlaybackPlayer
            key={`${selected.rendition.id}:${resumeAccountEpoch}`}
            sceneId={scene.id}
            libraryId={libraryId}
            keepSavedResume={keepSavedResume}
            coreResumeProtection={miniPlayerHandoff.coreResumeProtection}
            resumeAccountEpoch={resumeAccountEpoch}
            editionId={selected.edition.id}
            presentationId={selected.presentation.id}
            renditionId={selected.rendition.id}
            probeSource={selected}
            title={scene.title}
            poster={clientPolicy.imagesAllowed && coverUrl ? coverUrl : undefined}
            castingAllowed={clientPolicy.castingAllowed}
            interactiveDevicesAllowed={clientPolicy.interactiveDevicesAllowed}
            vttPath={readySeekThumbnailUrl(selected.rendition.seekAssets)}
            prominent
            chapters={playback.chapters}
            initialPosition={playback.startSeconds}
            autoPlay={miniPlayerHandoff.autoPlay}
            onReady={miniPlayerHandoff.onReady}
            onPlaybackStateChange={onPlayerPlaybackStateChange}
          />
        </section>
      ) : (
        <div
          data-testid="movie-hero"
          className="relative mt-2 h-48 overflow-hidden rounded-xl bg-noir-850 sm:h-72"
        >
          {heroImage && (
            <PolicyImage
              src={heroImage}
              alt=""
              data-testid={backdropUrl ? 'movie-backdrop' : 'movie-backdrop-blurred-cover'}
              fetchPriority="high"
              onError={backdropUrl ? undefined : onCoverError}
              className={`h-full w-full object-cover ${backdropUrl ? '' : 'scale-110 blur-2xl'}`}
              allowed={clientPolicy.imagesAllowed}
            />
          )}
          <div className="absolute inset-0 bg-gradient-to-t from-noir-950 via-noir-950/30 to-transparent" />
        </div>
      )}
      {showPlayer && playable && !playback.ready && (
        <div role="status" className="py-3 text-center text-sm text-pearl-500">
          {t`Loading movie…`}
        </div>
      )}
      {/* The poster overlaps the hero image only; over the player it would cover the controls. */}
      <div
        data-testid="movie-details"
        className={`relative flex flex-col gap-6 px-2 sm:flex-row sm:px-6 ${
          showPlayer ? 'mt-6' : '-mt-16 sm:-mt-24'
        }`}
      >
        <div className="w-36 shrink-0 sm:w-52">
          {coverUrl ? (
            <div className="aspect-[2/3] overflow-hidden rounded-lg border border-noir-700/60 bg-noir-800 shadow-xl">
              <PolicyImage
                src={coverUrl}
                alt={t`${scene.title} poster`}
                onError={onCoverError}
                className="h-full w-full object-cover"
                allowed={clientPolicy.imagesAllowed}
              />
            </div>
          ) : (
            <div
              data-testid="movie-poster-placeholder"
              className="flex aspect-[2/3] items-center justify-center rounded-lg border border-noir-700/60 bg-noir-800"
            >
              <FilmIcon aria-hidden="true" className="h-10 w-10 text-pearl-600" />
            </div>
          )}
        </div>

        <div className={`min-w-0 flex-1 ${showPlayer ? '' : 'sm:pt-24'}`}>
          <h1 className="text-2xl font-semibold leading-snug text-pearl-50 sm:text-3xl">
            <bdi>{scene.title}</bdi>
          </h1>
          <div className="mt-1 flex min-h-5 flex-wrap items-center gap-x-2 text-sm text-pearl-400">
            {year && <span>{year}</span>}
            {year && runtime && <span aria-hidden="true">·</span>}
            {runtime && <span>{runtime}</span>}
          </div>

          <div className="mt-4 flex flex-wrap items-center gap-3">
            <button
              type="button"
              onClick={() => setPlaying(true)}
              disabled={!playable || showPlayer}
              className={`${actionClass} bg-crimson-600 text-white hover:bg-crimson-500 disabled:opacity-60`}
            >
              <PlayIcon aria-hidden="true" className="h-5 w-5" />
              {t`Play`}
            </button>
            {tmdb && (
              <a
                href={`https://www.themoviedb.org/movie/${encodeURIComponent(tmdb.externalId.trim())}`}
                target="_blank"
                rel="noopener noreferrer"
                className={`${actionClass} border border-noir-600 text-pearl-200 hover:bg-noir-800`}
              >
                {t`TMDB`}
              </a>
            )}
            {isAdmin && (
              <Link
                to="/scene/$id/edit"
                params={{ id: scene.id }}
                aria-label={t`Edit movie`}
                className={`${actionClass} text-pearl-200 hover:bg-noir-800`}
              >
                <PencilSquareIcon aria-hidden="true" className="h-5 w-5" />
                {t`Edit`}
              </Link>
            )}
          </div>
          {!playable && (
            <p className="mt-2 text-sm text-pearl-500">
              {t`No playable file is connected to this movie.`}
            </p>
          )}

          {scene.description.trim() !== '' && (
            <div className="mt-5">
              <ClampedDescription text={scene.description} />
            </div>
          )}

          <dl className="mt-5 space-y-2 text-sm">
            {director && (
              <div className="flex gap-2">
                <dt className="text-pearl-500">{t`Director`}</dt>
                <dd className="text-pearl-100">
                  <bdi>{director}</bdi>
                </dd>
              </div>
            )}
            {studioList.length > 0 && (
              <div className="flex gap-2">
                <dt className="text-pearl-500">{t`Studio`}</dt>
                <dd className="flex flex-wrap gap-x-2">
                  {studioList.map((studio) => (
                    <Link
                      key={studio.id}
                      to="/studio/$id"
                      params={{ id: studio.id }}
                      search={{}}
                      className={linkClass}
                    >
                      <bdi>{studio.name}</bdi>
                    </Link>
                  ))}
                </dd>
              </div>
            )}
          </dl>

          <StarringLine performers={performers.data ?? []} />

          {shownFiles.length > 0 && (
            <section aria-label={t`File details`} className="mt-6">
              <h2 className="text-sm font-medium text-pearl-300">{t`File details`}</h2>
              <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
                {shownFiles.map(([label, value]) => (
                  <React.Fragment key={label}>
                    <dt className="text-pearl-500">{label}</dt>
                    <dd className="text-pearl-100">{value}</dd>
                  </React.Fragment>
                ))}
              </dl>
            </section>
          )}
        </div>
      </div>
    </article>
  );
};

export default MoviePage;
