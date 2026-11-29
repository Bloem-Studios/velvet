import { useEffect, useRef } from 'react';
import { requestSceneScrubberPriority } from '../../platform/velvet/scrubberPrioritySdk';
import { createScrubberPriorityQueue, type ScrubberPriorityQueue } from './scrubberPriorityQueue';
import { captureAccount, subscribeAccountEpoch } from '../user-data/accountState';

/** How long half of a card has to stay on screen before its scrubber is asked for. */
export const SCRUBBER_PRIORITY_VISIBLE_MS = 400;

/** States in which Core may still be generating a scene's scrubber. */
const WAITING_STATES = new Set(['missing', 'pending', 'stale']);

/** Whether a scene card's scrubber is worth asking for: not ready, and not given up on. */
export const scrubberWaiting = (state: string | undefined): boolean =>
  state === undefined || WAITING_STATES.has(state);

/**
 * Whether a scene's hover preview is worth asking for: Core reports it not ready and
 * not given up on. An older server that reports no state is not asked on the preview's account.
 */
export const previewWaiting = (state: string | undefined): boolean =>
  state !== undefined && WAITING_STATES.has(state);

/** The hover previews a scene shows: flat, and the VR (stereo) one. */
const HOVER_PREVIEW_TYPES = new Set(['preview', 'preview_stereo']);

/**
 * Whether an opened scene's rendition has a hover preview worth asking for. The
 * scene page's seek assets carry the flat preview; a VR (stereo) preview is listed only on scene
 * cards, so see stereoPreviewMayWait for an opened scene.
 */
export const hoverPreviewAssetWaiting = (
  assets: readonly { type: string; status: string }[] | undefined
): boolean =>
  !!assets?.some((asset) => HOVER_PREVIEW_TYPES.has(asset.type) && previewWaiting(asset.status));

/**
 * Whether an opened scene may have a VR (stereo) hover preview waiting. The scene
 * page is not told that preview's state, so a scene with a stereo presentation asks once when it
 * opens; Core marks only a preview that is still queued, so a ready one costs a single request.
 */
export const stereoPreviewMayWait = (
  presentations: readonly { stereoLayout: string }[] | undefined
): boolean =>
  !!presentations?.some(
    (presentation) => presentation.stereoLayout !== '' && presentation.stereoLayout !== 'mono'
  );

/** A data saver (Save-Data, prefers-reduced-data) means the page asks for no extra media work. */
export function reducedDataPreferred(): boolean {
  if (typeof navigator !== 'undefined') {
    const connection = (navigator as Navigator & { connection?: { saveData?: boolean } })
      .connection;
    if (connection?.saveData) return true;
  }
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-data: reduce)').matches
  );
}

let queue: ScrubberPriorityQueue | null = null;
// One queue per tab, started afresh for every account: a sign-out or account change in this tab
// does not reload the page, so the next account must not inherit the scenes asked for or the
// libraries denied, and a request in flight for the old account is aborted with it.
const scrubberPriorityQueue = (): ScrubberPriorityQueue => {
  if (!queue) {
    const created = createScrubberPriorityQueue({
      send: (libraryId, sceneIds) =>
        requestSceneScrubberPriority(libraryId, sceneIds, captureAccount().signal),
    });
    subscribeAccountEpoch(() => created.reset());
    queue = created;
  }
  return queue;
};

/** Forgets every scene asked for (tests). */
export const resetScrubberPriorityForTests = () => {
  queue?.reset();
  watched.clear();
  observer?.disconnect();
  observer = null;
};

interface Watch {
  libraryId: string;
  sceneId: string;
  timer?: ReturnType<typeof setTimeout>;
}

// One observer for every card on the page, as the recommendation exposure uses one per rail.
const watched = new Map<Element, Watch>();
let observer: IntersectionObserver | null = null;

const unwatch = (element: Element) => {
  const watch = watched.get(element);
  if (watch?.timer) clearTimeout(watch.timer);
  watched.delete(element);
  observer?.unobserve(element);
};

const sharedObserver = (): IntersectionObserver | null => {
  if (observer || typeof IntersectionObserver === 'undefined') return observer;
  observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        const watch = watched.get(entry.target);
        if (!watch) continue;
        if (watch.timer) clearTimeout(watch.timer);
        watch.timer = undefined;
        if (!entry.isIntersecting || entry.intersectionRatio < 0.5) continue;
        const element = entry.target;
        watch.timer = setTimeout(() => {
          watch.timer = undefined;
          if (
            watched.get(element) !== watch ||
            !element.isConnected ||
            document.visibilityState === 'hidden'
          )
            return;
          scrubberPriorityQueue().request(watch.libraryId, watch.sceneId);
          unwatch(element);
        }, SCRUBBER_PRIORITY_VISIBLE_MS);
      }
    },
    { threshold: [0, 0.5] }
  );
  return observer;
};

/**
 * Asks for a card's scrubber once the card has been on screen for a moment. Pass
 * `enabled` only when the card would show the scrubber: images allowed and not blurred, a scene
 * with a duration, and a scrubber still waiting. Returns the ref for the card's root element.
 */
export function useScrubberPriorityOnView<T extends Element>(
  libraryId: string,
  sceneId: string,
  enabled: boolean
) {
  const ref = useRef<T>(null);
  useEffect(() => {
    const element = ref.current;
    if (!enabled || !element || !libraryId || !sceneId || reducedDataPreferred()) return;
    const shared = sharedObserver();
    if (!shared) return;
    watched.set(element, { libraryId, sceneId });
    shared.observe(element);
    return () => unwatch(element);
  }, [enabled, libraryId, sceneId]);
  return ref;
}

/** Asks for an opened scene's scrubber while it is not ready. */
export function useScrubberPriorityOnOpen(
  libraryId: string | undefined,
  sceneId: string | undefined,
  enabled: boolean,
  tentative = false
) {
  useEffect(() => {
    if (!enabled || !libraryId || !sceneId || reducedDataPreferred()) return;
    scrubberPriorityQueue().request(libraryId, sceneId, { tentative });
  }, [enabled, libraryId, sceneId, tentative]);
}
