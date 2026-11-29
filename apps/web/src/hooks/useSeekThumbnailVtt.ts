import { useEffect, useState } from 'react';

import { rewriteSeekThumbnailVtt } from '../platform/velvet/canonicalPlaybackSelection';
import { oneEyeThumbnailVtt, type PackedEye } from '../platform/velvet/stereoEye';

/**
 * The player's seek thumbnail track. With `eye`, each sprite cue shows only that eye of the
 * stereo-packed cell; the sprites themselves are unchanged.
 */
export function useSeekThumbnailVtt(
  vttPath: string | undefined,
  eye?: PackedEye
): string | undefined {
  const [resolved, setResolved] = useState<{ source: string; value: string } | undefined>();
  const eyeLayout = eye?.stereoLayout;
  const eyeIndex = eye?.index;
  // A track belongs to its timeline and the eye it was cut to: a new eye on the same timeline
  // must not show the previous eye's track for even one commit.
  const identity = `${vttPath ?? ''}|${eyeLayout ?? 'whole'}|${eyeIndex ?? ''}`;

  useEffect(() => {
    if (!vttPath) {
      setResolved(undefined);
      return;
    }

    setResolved(undefined);
    let cancelled = false;
    const controller = new AbortController();
    let blobUrl = '';

    const load = async () => {
      try {
        const response = await fetch(vttPath, {
          credentials: 'include',
          signal: controller.signal,
        });
        if (!response.ok) {
          throw new Error('scrubber track unavailable');
        }
        const text = await response.text();
        if (cancelled) return;
        const rewritten = oneEyeThumbnailVtt(
          rewriteSeekThumbnailVtt(text, new URL(vttPath, window.location.href).href),
          eyeLayout && eyeIndex !== undefined
            ? { stereoLayout: eyeLayout, index: eyeIndex }
            : undefined
        );
        blobUrl = URL.createObjectURL(new Blob([rewritten], { type: 'text/vtt' }));
        setResolved({ source: identity, value: blobUrl });
      } catch {
        // The player would fetch the raw track itself and show both eyes of a stereo scene.
        if (!cancelled && !eyeLayout) setResolved({ source: identity, value: vttPath });
      }
    };

    void load();

    return () => {
      cancelled = true;
      controller.abort();
      if (blobUrl) URL.revokeObjectURL(blobUrl);
    };
  }, [vttPath, eyeLayout, eyeIndex, identity]);

  return resolved && resolved.source === identity ? resolved.value : undefined;
}
