import React from 'react';
import { Link } from '@tanstack/react-router';
import { FilmIcon } from '@heroicons/react/24/outline';

import PolicyImage from '../../components/PolicyImage';
import type { CanonicalSceneListItem } from '../../platform/velvet/canonicalScenesSdk';
import { formatRuntime } from './formatRuntime';

// Bloem: a movie in the poster grid. The frame is 2:3 like the performer cards, and a movie with
// no artwork, release date or duration (not matched yet, or still scanning) keeps the same frame.

const releaseYear = (releaseDate: string | undefined): string =>
  /^\d{4}/.exec(releaseDate ?? '')?.[0] ?? '';

interface MoviePosterCardProps {
  scene: CanonicalSceneListItem;
  imagePriority?: 'high' | 'low';
  onOpen?: (movieId: string) => void;
}

const MoviePosterCard: React.FC<MoviePosterCardProps> = ({
  scene,
  imagePriority = 'low',
  onOpen,
}) => {
  const year = releaseYear(scene.releaseDate);
  const runtime = formatRuntime(scene.durationMs);
  return (
    <Link
      to="/scene/$id"
      params={{ id: scene.id }}
      onClick={() => onOpen?.(scene.id)}
      className="group block rounded-lg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
    >
      {scene.artworkUrl ? (
        <div className="aspect-[2/3] overflow-hidden rounded-lg border border-noir-700/60 bg-noir-800">
          <PolicyImage
            src={scene.artworkUrl}
            alt=""
            loading={imagePriority === 'high' ? 'eager' : 'lazy'}
            decoding="async"
            className="h-full w-full object-cover transition-transform duration-200 group-hover:scale-[1.02]"
          />
        </div>
      ) : (
        <div
          data-testid="movie-poster-placeholder"
          className="flex aspect-[2/3] items-center justify-center overflow-hidden rounded-lg border border-noir-700/60 bg-noir-800"
        >
          <FilmIcon aria-hidden="true" className="h-10 w-10 text-pearl-600" />
        </div>
      )}
      <div className="mt-2 min-w-0">
        <div className="line-clamp-2 text-sm font-medium text-pearl-100">{scene.title}</div>
        <div className="mt-0.5 flex min-h-5 items-center gap-1.5 text-xs text-pearl-500">
          {year && <span>{year}</span>}
          {year && runtime && <span aria-hidden="true">·</span>}
          {runtime && <span>{runtime}</span>}
        </div>
      </div>
    </Link>
  );
};

export default MoviePosterCard;
