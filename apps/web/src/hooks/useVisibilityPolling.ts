import { useEffect, useRef } from 'react';

interface VisibilityPollingController {
  interval: number;
  startPolling: (interval: number) => void;
  stopPolling: () => void;
  refetch?: () => Promise<unknown> | unknown;
}

interface UseVisibilityPollingOptions {
  minHiddenMs?: number;
}

export function useVisibilityPolling(
  controllers: VisibilityPollingController[],
  options: UseVisibilityPollingOptions = {}
): void {
  const wasHiddenRef = useRef(false);
  const hiddenAtRef = useRef<number | null>(null);
  const { minHiddenMs = 0 } = options;

  useEffect(() => {
    if (typeof document === 'undefined') {
      return;
    }

    const startAll = () => {
      controllers.forEach(({ interval, startPolling }) => {
        startPolling(interval);
      });
    };

    const stopAll = () => {
      controllers.forEach(({ stopPolling }) => {
        stopPolling();
      });
    };

    const handleVisibilityChange = () => {
      if (document.hidden) {
        wasHiddenRef.current = true;
        hiddenAtRef.current = Date.now();
        stopAll();
        return;
      }

      startAll();

      if (wasHiddenRef.current) {
        const hiddenForMs = hiddenAtRef.current ? Date.now() - hiddenAtRef.current : 0;
        wasHiddenRef.current = false;
        hiddenAtRef.current = null;

        if (hiddenForMs >= minHiddenMs) {
          controllers.forEach(({ refetch }) => {
            refetch?.();
          });
        }
      }
    };

    handleVisibilityChange();
    document.addEventListener('visibilitychange', handleVisibilityChange);

    return () => {
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      stopAll();
    };
  }, [controllers, minHiddenMs]);
}
