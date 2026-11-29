import React, { useEffect, useRef, useState } from 'react';
import { FilmIcon } from '@heroicons/react/24/outline';

import { useClientPolicy } from '../app/context/ClientPolicyProvider';
import { CLIP_THUMBNAIL_RETRY_DELAYS_MS, clipThumbnailUrl } from '../modules/clips/clipThumbnail';
import type { Clip } from '../platform/velvet/clipsSdk';

/**
 * A saved clip's thumbnail slot. The image is made on the first view, so the slot
 * keeps its size and placeholder while the server answers not-ready and asks again a few times,
 * backing off, before it settles on the placeholder.
 */
const ClipThumbnailImage: React.FC<{ url: string | null; allowed: boolean }> = ({
  url,
  allowed,
}) => {
  const [attempt, setAttempt] = useState(0);
  const [loaded, setLoaded] = useState(false);
  const [settled, setSettled] = useState(false);
  const retry = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(retry.current), []);

  const onError = () => {
    setLoaded(false);
    // One retry pending at a time, whatever the browser reports.
    window.clearTimeout(retry.current);
    retry.current = undefined;
    const delay = CLIP_THUMBNAIL_RETRY_DELAYS_MS[attempt];
    if (delay === undefined) {
      setSettled(true);
      return;
    }
    retry.current = window.setTimeout(() => setAttempt((current) => current + 1), delay);
  };

  return (
    <div
      data-testid="clip-thumbnail"
      data-state={
        loaded ? 'ready' : settled || !allowed || url === null ? 'placeholder' : 'loading'
      }
      aria-hidden="true"
      className="relative aspect-video w-24 shrink-0 overflow-hidden rounded-md bg-noir-900 sm:w-28"
    >
      {!loaded && (
        <div className="absolute inset-0 flex items-center justify-center">
          <FilmIcon className="h-5 w-5 text-pearl-600" />
        </div>
      )}
      {allowed && url !== null && !settled && (
        // A new element per try: the not-ready answer is never stored, so it is asked again.
        <img
          key={attempt}
          src={url}
          alt=""
          width={640}
          height={360}
          loading="lazy"
          decoding="async"
          fetchPriority="low"
          onLoad={() => setLoaded(true)}
          onError={onError}
          className={`absolute inset-0 h-full w-full object-cover transition-opacity duration-200 motion-reduced:transition-none ${
            loaded ? 'opacity-100' : 'opacity-0'
          }`}
        />
      )}
    </div>
  );
};

/** The clip's thumbnail slot; a new moment or scene starts afresh. An invalid start loads nothing. */
const ClipThumbnail: React.FC<{ clip: Pick<Clip, 'sceneId' | 'startMs'> }> = ({ clip }) => {
  const { imagesAllowed } = useClientPolicy();
  const url = clipThumbnailUrl(clip);
  return <ClipThumbnailImage key={url ?? 'invalid'} url={url} allowed={imagesAllowed} />;
};

export default ClipThumbnail;
