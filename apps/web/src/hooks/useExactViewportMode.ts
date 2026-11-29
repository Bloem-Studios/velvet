import { useEffect, useState } from 'react';

export const EXACT_VIEWPORT_WIDTH = 905;
export const EXACT_VIEWPORT_HEIGHT = 479;
export const EXACT_VIEWPORT_MODE = 'exact-905x479';

export const isExactViewportDimensions = (width: number, height: number) =>
  width === EXACT_VIEWPORT_WIDTH && height === EXACT_VIEWPORT_HEIGHT;

const getExactViewportMatch = () => {
  if (typeof window === 'undefined') {
    return false;
  }

  return isExactViewportDimensions(window.innerWidth, window.innerHeight);
};

export const useExactViewportMode = () => {
  const [isExactViewportMode, setIsExactViewportMode] = useState(getExactViewportMatch);

  useEffect(() => {
    const handleResize = () => {
      setIsExactViewportMode(getExactViewportMatch());
    };

    handleResize();
    window.addEventListener('resize', handleResize);

    return () => {
      window.removeEventListener('resize', handleResize);
    };
  }, []);

  return isExactViewportMode;
};
