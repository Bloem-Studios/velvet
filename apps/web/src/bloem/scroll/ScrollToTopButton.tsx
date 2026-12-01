import { useEffect, useState } from 'react';
import { ArrowUpIcon } from '@heroicons/react/24/outline';
import { t } from '@lingui/core/macro';

import { useAppScrollSurface } from '../../app/context/AppScrollSurfaceContext';
import { useReducedMotion } from '../../platform/velvet/webMotionPolicy';

/** How far down the page the button appears (Silo's: 600px). */
export const SCROLL_TO_TOP_THRESHOLD = 600;

/**
 * Bloem: a floating "back to top" button, as Silo shows on long lists. It appears once the app's scroll
 * surface (#main-content) is scrolled past the threshold, on every page, and takes the page back to the top.
 * It sits bottom-centre, clear of the mini player (bottom-right) and above the mobile tab bar.
 */
export function ScrollToTopButton() {
  const surface = useAppScrollSurface();
  const reducedMotion = useReducedMotion();
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    const target: HTMLElement | Window = surface ?? window;
    const read = () =>
      setVisible((surface ? surface.scrollTop : window.scrollY) > SCROLL_TO_TOP_THRESHOLD);
    read();
    target.addEventListener('scroll', read, { passive: true });
    return () => target.removeEventListener('scroll', read);
  }, [surface]);
  if (!visible) return null;
  return (
    <button
      type="button"
      onClick={() =>
        (surface ?? window).scrollTo({ top: 0, behavior: reducedMotion ? 'auto' : 'smooth' })
      }
      aria-label={t`Back to top`}
      className="fixed bottom-[calc(env(safe-area-inset-bottom)+5.5rem)] left-1/2 z-30 flex min-h-[44px] -translate-x-1/2 items-center gap-2 rounded-full border border-noir-600 bg-noir-850/95 px-4 text-sm text-pearl-100 shadow-lg backdrop-blur transition-colors hover:bg-noir-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 lg:bottom-6"
    >
      <ArrowUpIcon aria-hidden="true" className="h-4 w-4" />
      {t`Top`}
    </button>
  );
}
