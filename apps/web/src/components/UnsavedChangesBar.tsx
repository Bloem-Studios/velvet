import React, { useEffect, useLayoutEffect, useRef, useState } from 'react';

import { useAppScrollSurface } from '../app/context/AppScrollSurfaceContext';
import EditorPageActions, { type EditorPageActionsProps } from './EditorPageActions';

/** The header's actions count as in view from this visible share. */
export const HEADER_ACTIONS_VISIBLE_FROM = 0.5;
/** Room kept between a focused field and the bar's top edge. */
const FOCUS_CLEARANCE = 8;

/**
 * Whether `element` is scrolled out of `root` (the app scroll surface, or the viewport), as
 * IntersectionObserver reports it. Without IntersectionObserver it reports in view, so nothing
 * that depends on it ever shows by guesswork.
 */
function useScrolledOutOfView(element: HTMLElement | null, root: HTMLElement | null): boolean {
  const [outOfView, setOutOfView] = useState(false);
  useEffect(() => {
    setOutOfView(false);
    if (!element || typeof IntersectionObserver === 'undefined') return undefined;
    const observer = new IntersectionObserver(
      (entries) => {
        const entry = entries[entries.length - 1];
        if (!entry) return;
        setOutOfView(
          !entry.isIntersecting || entry.intersectionRatio < HEADER_ACTIONS_VISIBLE_FROM
        );
      },
      { root, threshold: [0, HEADER_ACTIONS_VISIBLE_FROM, 1] }
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, [element, root]);
  return outOfView;
}

/** Scrolls `target`, a focused field in the editor, up out from behind the bar if it is there. */
function keepClearOfBar(bar: HTMLElement, target: EventTarget | null, surface: HTMLElement | null) {
  const editor = bar.parentElement;
  if (!(target instanceof HTMLElement) || bar.contains(target) || !editor?.contains(target)) return;
  const field = target.getBoundingClientRect();
  const overlap = field.bottom + FOCUS_CLEARANCE - bar.getBoundingClientRect().top;
  if (overlap <= 0) return;
  // A field taller than the room above the bar keeps its top edge (and its caret) in view.
  const visibleTop = surface ? surface.getBoundingClientRect().top : 0;
  const by = Math.min(overlap, Math.max(0, field.top - FOCUS_CLEARANCE - visibleTop));
  if (by > 0) (surface ?? document.scrollingElement)?.scrollBy?.({ top: by });
}

interface UnsavedChangesBarProps extends EditorPageActionsProps {
  /** The header's actions element; the bar shows only while it is scrolled out of view. */
  headerActions: HTMLElement | null;
}

/**
 * A full-page editor's unsaved-changes bar. It shows only while the editor has
 * unsaved changes and its header actions are scrolled out of view, and holds the header's own
 * actions (Unsaved changes, Cancel, Save) with the same handlers and disabled state.
 *
 * The editor renders it last. It is sticky, so it stays in the editor's flow: its own height is
 * the room kept at the editor's end, and the last field always scrolls fully into view above it.
 * Below `lg` the fixed mobile tab bar covers the bottom of the scroll surface, so the bar sticks
 * that far above the surface's bottom edge: the shared --mobile-tab-bar-height (index.css), which
 * the tab bar takes its own height from, plus the bottom safe-area inset. The surface has no
 * bottom padding for this to be measured inside of (Layout keeps that room as a spacer), so every
 * browser reads the inset the same way. At the end of the editor the bar's place in the flow is
 * higher than that (the spacer keeps 6rem below it), so it rests below the last field rather than
 * over it. From `lg` there is no tab bar: the bar sits on the bottom edge and pads itself clear of
 * the safe-area inset.
 *
 * It never takes focus. A focused field it would cover scrolls up above it, and focus inside it
 * moves to the header's actions when it goes, rather than dropping to the page.
 */
const UnsavedChangesBar: React.FC<UnsavedChangesBarProps> = ({ headerActions, ...actions }) => {
  const surface = useAppScrollSurface();
  const headerOutOfView = useScrolledOutOfView(headerActions, surface);
  const shown = actions.dirty && headerOutOfView;
  const barRef = useRef<HTMLDivElement>(null);
  const focusInBar = useRef(false);

  useLayoutEffect(() => {
    const bar = barRef.current;
    const editor = bar?.parentElement;
    if (!shown || !bar || !editor) return undefined;
    keepClearOfBar(bar, document.activeElement, surface);
    const onFocusIn = (event: FocusEvent) => keepClearOfBar(bar, event.target, surface);
    editor.addEventListener('focusin', onFocusIn);
    return () => editor.removeEventListener('focusin', onFocusIn);
  }, [shown, surface]);

  useEffect(() => {
    if (!shown) return undefined;
    return () => {
      const active = document.activeElement;
      const dropped = !active || active === document.body;
      if (!focusInBar.current || !dropped) return;
      focusInBar.current = false;
      headerActions
        ?.querySelector<HTMLButtonElement>('button:not(:disabled)')
        ?.focus({ preventScroll: true });
    };
  }, [shown, headerActions]);

  if (!shown) return null;
  return (
    <div
      ref={barRef}
      data-unsaved-changes-bar=""
      onFocus={() => {
        focusInBar.current = true;
      }}
      onBlur={(event) => {
        // Removing the bar can blur without a destination; that focus is still the bar's.
        if (event.relatedTarget) focusInBar.current = false;
      }}
      className="sticky bottom-[calc(var(--mobile-tab-bar-height)+env(safe-area-inset-bottom,0px))] z-10 mt-6 border-t border-noir-700 bg-noir-950 py-2 animate-fade-in-up motion-reduced:animate-none lg:bottom-0 lg:pb-[max(0.5rem,env(safe-area-inset-bottom,0px))]"
    >
      <EditorPageActions {...actions} spread />
    </div>
  );
};

export default UnsavedChangesBar;
