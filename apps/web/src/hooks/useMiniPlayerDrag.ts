import {
  useCallback,
  useEffect,
  useRef,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type RefObject,
} from 'react';
import type { DockCorner } from '../app/context/PersistentMiniPlayerProvider';
import { getMiniPlayerDockCornerForPoint } from '../utils/miniPlayerContinuity';

interface UseMiniPlayerDragArgs {
  sceneId?: string;
  playerRef: RefObject<HTMLElement | null>;
  setDockCorner: (sceneId: string, corner: DockCorner) => void;
}

const VIEWPORT_MARGIN = 8;
// Below the header (its bottom edge is 72px from lg), where a top dock sits.
const TOP_SAFE_MARGIN = 88;
const DRAG_THRESHOLD_PX = 4;

const clamp = (value: number, min: number, max: number) =>
  Math.min(Math.max(value, min), Math.max(min, max));

const getPointerCoordinate = (value: number | undefined) =>
  typeof value === 'number' && Number.isFinite(value) ? value : 0;

const isInteractiveMiniPlayerTarget = (target: EventTarget | null) => {
  if (!(target instanceof Element)) return false;

  return Boolean(
    target.closest(
      [
        'a',
        'button',
        'input',
        'select',
        'textarea',
        '.vds-button',
        '.vds-controls',
        '.vds-menu',
        '.vds-menu-items',
        '[data-media-control]',
        '[data-media-menu]',
        '[data-mini-player-ignore-drag]',
        '[role="button"]',
        '[role="menu"]',
        '[role="menuitem"]',
        '[role="slider"]',
      ].join(',')
    )
  );
};

export const useMiniPlayerDrag = ({ sceneId, playerRef, setDockCorner }: UseMiniPlayerDragArgs) => {
  const suppressNextClickRef = useRef(false);
  const gestureCleanupRef = useRef<(() => void) | null>(null);

  useEffect(
    () => () => {
      gestureCleanupRef.current?.();
      suppressNextClickRef.current = false;
    },
    [sceneId, setDockCorner]
  );

  const handlePointerDown = useCallback(
    (event: ReactPointerEvent<HTMLElement>) => {
      if (!sceneId) return;
      if (isInteractiveMiniPlayerTarget(event.target)) return;

      const player = playerRef.current;
      if (!player) return;
      gestureCleanupRef.current?.();

      const rect = player.getBoundingClientRect();
      const startX = getPointerCoordinate(event.clientX);
      const startY = getPointerCoordinate(event.clientY);
      const startLeft = rect.left;
      const startTop = rect.top;
      const maxLeft = window.innerWidth - rect.width - VIEWPORT_MARGIN;
      const maxTop = window.innerHeight - rect.height - VIEWPORT_MARGIN;
      let hasDragged = false;

      const captureTarget = event.currentTarget;
      const pointerId = event.pointerId;
      let resetFrame: number | null = null;
      captureTarget.setPointerCapture?.(pointerId);

      const updatePosition = (clientX: number, clientY: number) => {
        const nextX = getPointerCoordinate(clientX);
        const nextY = getPointerCoordinate(clientY);
        const deltaX = nextX - startX;
        const deltaY = nextY - startY;

        if (!hasDragged && Math.hypot(deltaX, deltaY) < DRAG_THRESHOLD_PX) {
          return;
        }

        hasDragged = true;
        suppressNextClickRef.current = true;
        const left = clamp(startLeft + deltaX, VIEWPORT_MARGIN, maxLeft);
        const top = clamp(startTop + deltaY, TOP_SAFE_MARGIN, maxTop);
        player.style.transition = 'none';
        player.style.transform = `translate(${left - startLeft}px, ${top - startTop}px)`;
      };

      const handlePointerMove = (moveEvent: globalThis.PointerEvent) => {
        if (moveEvent.pointerId !== pointerId) return;
        if (moveEvent.cancelable) moveEvent.preventDefault();
        updatePosition(moveEvent.clientX, moveEvent.clientY);
      };

      const handlePointerUp = (upEvent: globalThis.PointerEvent) => {
        if (upEvent.pointerId !== pointerId) return;
        updatePosition(upEvent.clientX, upEvent.clientY);
        if (hasDragged) {
          const playerRect = player.getBoundingClientRect();
          setDockCorner(
            sceneId,
            getMiniPlayerDockCornerForPoint(
              playerRect.left + playerRect.width / 2,
              playerRect.top + playerRect.height / 2,
              window.innerWidth,
              window.innerHeight
            )
          );
          resetFrame = requestAnimationFrame(cleanup);
        } else {
          cleanup();
        }
        removeListeners();
      };

      const handlePointerCancel = (cancelEvent: globalThis.PointerEvent) => {
        if (cancelEvent.pointerId === pointerId) cleanup();
      };
      const removeListeners = () => {
        window.removeEventListener('pointermove', handlePointerMove);
        window.removeEventListener('pointerup', handlePointerUp);
        window.removeEventListener('pointercancel', handlePointerCancel);
        if (captureTarget.hasPointerCapture?.(pointerId))
          captureTarget.releasePointerCapture(pointerId);
      };
      const cleanup = () => {
        removeListeners();
        if (resetFrame !== null) cancelAnimationFrame(resetFrame);
        player.style.transition = '';
        player.style.transform = '';
        gestureCleanupRef.current = null;
      };

      gestureCleanupRef.current = cleanup;
      window.addEventListener('pointermove', handlePointerMove);
      window.addEventListener('pointerup', handlePointerUp);
      window.addEventListener('pointercancel', handlePointerCancel);
    },
    [playerRef, sceneId, setDockCorner]
  );

  const handleClickCapture = useCallback((event: ReactMouseEvent<HTMLElement>) => {
    if (!suppressNextClickRef.current) return;

    suppressNextClickRef.current = false;
    event.preventDefault();
    event.stopPropagation();
  }, []);

  return {
    onClickCapture: handleClickCapture,
    onPointerDown: handlePointerDown,
  };
};
