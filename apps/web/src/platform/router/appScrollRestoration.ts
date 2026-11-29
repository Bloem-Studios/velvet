import type { AnyRouter, RouterHistory } from '@tanstack/react-router';

/** Marks the app shell's scroll container (`<main>` in Layout) for router scroll restoration. */
export const APP_SCROLL_SURFACE_ID = 'app-main';

const appScrollSurfaceSelector = `[data-scroll-restoration-id="${APP_SCROLL_SURFACE_ID}"]`;

/**
 * The app shell scrolls inside `<main>`, not the window. TanStack Router's scroll restoration
 * remembers that element's position for every history entry and restores it on back/forward.
 * This decides when `<main>` goes back to the top instead: only when a push or replace opens a
 * different page. Search-only changes (filters, sort, an item drawer) keep the position.
 */
export const createAppScrollSurfaceReset = () => {
  let resetOnNextRender = false;

  return {
    /** For the router's `scrollToTopSelectors`. */
    selector: (): Element | null =>
      resetOnNextRender ? document.querySelector(appScrollSurfaceSelector) : null,
    attach(router: AnyRouter) {
      const history: RouterHistory = router.history;
      let lastHistoryAction: string | undefined;
      history.subscribe(({ action }) => {
        lastHistoryAction = action.type;
      });
      router.subscribe('onBeforeNavigate', ({ pathChanged }) => {
        resetOnNextRender =
          pathChanged && (lastHistoryAction === 'PUSH' || lastHistoryAction === 'REPLACE');
      });
    },
  };
};
