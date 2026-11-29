import { useEffect, useState } from 'react';

export function useMobileStickyReveal(): boolean {
  const [isVisible, setIsVisible] = useState(true);

  useEffect(() => {
    if (typeof window === 'undefined') {
      return;
    }

    let lastY = window.scrollY;

    const handleScroll = () => {
      if (window.innerWidth >= 768) {
        setIsVisible(true);
        return;
      }

      const nextY = window.scrollY;
      const delta = nextY - lastY;

      if (nextY < 24 || delta < -6) {
        setIsVisible(true);
      } else if (delta > 6) {
        setIsVisible(false);
      }

      lastY = nextY;
    };

    window.addEventListener('scroll', handleScroll, { passive: true });

    return () => {
      window.removeEventListener('scroll', handleScroll);
    };
  }, []);

  return isVisible;
}
