import React, { Suspense, lazy, useState } from 'react';
import { t } from '@lingui/core/macro';

import type { ConditionalVideoPlayerProps } from './ConditionalVideoPlayer';
import { loadConditionalVideoPlayer, peekConditionalVideoPlayer } from './playerChunks';

const LazyPlayer = lazy(loadConditionalVideoPlayer);

const PlayerLoadingState: React.FC<{ className?: string }> = ({ className = '' }) => (
  <div className={`flex items-center justify-center bg-black ${className}`}>
    <p role="status" className="text-sm text-pearl-300">
      {t`Loading player…`}
    </p>
  </div>
);

/**
 * ConditionalVideoPlayer behind a lazy boundary so Vidstack and hls.js stay out of the
 * app shell. Once the chunk has loaded the player renders without a Suspense fallback.
 */
const LazyConditionalVideoPlayer: React.FC<ConditionalVideoPlayerProps> = (props) => {
  // Decided once per mount: switching between the direct and Suspense paths later would
  // change the element tree and remount the video mid-playback.
  const [LoadedPlayer] = useState(() => peekConditionalVideoPlayer()?.default);
  if (LoadedPlayer) {
    return <LoadedPlayer {...props} />;
  }

  return (
    <Suspense fallback={<PlayerLoadingState className={props.className} />}>
      <LazyPlayer {...props} />
    </Suspense>
  );
};

export default LazyConditionalVideoPlayer;
