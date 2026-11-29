import React, { useEffect, useRef } from 'react';
import { createPortal } from 'react-dom';
import { DISCREET_TITLE, useDiscreetMode } from './discreetMode';

const pausePlayingMedia = () => {
  document.querySelectorAll<HTMLMediaElement>('video, audio').forEach((media) => {
    if (!media.paused) media.pause();
  });
};

/**
 * Discreet mode for Web. While it is on:
 *
 * - The document title is the neutral "Velvet", whatever the app or a page sets, so no scene
 *   title reaches the tab, the window list or history. The app's own title returns when the
 *   setting is turned off.
 * - When the page is hidden or loses focus (`visibilitychange`, `blur`, `pagehide`) an opaque
 *   neutral cover goes over the app and playing media pauses. Browsers capture the tab-switcher
 *   thumbnail as the page hides, so the cover is shown in the event itself by a direct DOM write,
 *   never through a React render. It is removed when the page is visible and focused again;
 *   paused media stays paused.
 *
 * Browsers cannot block OS screenshots or screen recording; the native apps do that.
 */
const DiscreetModeGuard: React.FC = () => {
  const enabled = useDiscreetMode();
  const coverRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    const cover = coverRef.current;
    if (!enabled || !cover) return;

    // The title the app last set for itself, restored when discreet mode ends.
    let appTitle = document.title;
    const neutralTitle = () => {
      if (document.title !== DISCREET_TITLE) {
        appTitle = document.title;
        document.title = DISCREET_TITLE;
      }
    };
    neutralTitle();
    const titleObserver = new MutationObserver(neutralTitle);
    titleObserver.observe(document.head, { childList: true, subtree: true, characterData: true });

    const conceal = () => {
      cover.hidden = false;
      pausePlayingMedia();
      neutralTitle();
    };
    const reveal = () => {
      if (document.visibilityState === 'hidden') return;
      cover.hidden = true;
    };
    const onVisibilityChange = () => {
      if (document.visibilityState === 'hidden') conceal();
      else if (document.hasFocus()) reveal();
    };

    if (document.visibilityState === 'hidden') conceal();
    document.addEventListener('visibilitychange', onVisibilityChange);
    window.addEventListener('blur', conceal);
    window.addEventListener('pagehide', conceal);
    window.addEventListener('focus', reveal);
    return () => {
      document.removeEventListener('visibilitychange', onVisibilityChange);
      window.removeEventListener('blur', conceal);
      window.removeEventListener('pagehide', conceal);
      window.removeEventListener('focus', reveal);
      titleObserver.disconnect();
      if (document.title === DISCREET_TITLE) document.title = appTitle;
    };
  }, [enabled]);

  if (!enabled) return null;
  return createPortal(
    <div
      ref={coverRef}
      hidden
      aria-hidden="true"
      data-testid="discreet-cover"
      // No display utility here: it would override the `hidden` attribute.
      className="fixed inset-0 z-[2147483647] bg-noir-950"
    >
      <div className="flex h-full items-center justify-center">
        <span className="font-display text-2xl tracking-tight text-pearl-300">
          {DISCREET_TITLE}
        </span>
      </div>
    </div>,
    document.body
  );
};

export default DiscreetModeGuard;
