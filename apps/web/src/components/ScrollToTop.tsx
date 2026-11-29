import { useEffect, useRef } from 'react';
import { useLocation } from '@tanstack/react-router';
import { useHistoryAction } from '../platform/router/useHistoryAction';

const ScrollToTop: React.FC = () => {
  const { pathname } = useLocation();
  const navType = useHistoryAction();
  const headingRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    // Scroll position is reset and restored by the router (see appScrollRestoration). On a new
    // page (PUSH, not back/forward), move focus to the main heading if available.
    if (navType !== 'PUSH') return;

    headingRef.current = document.querySelector('main h1, [data-page-heading]');
    if (headingRef.current && (headingRef.current as any).focus) {
      (headingRef.current as any).setAttribute('tabindex', '-1');
      (headingRef.current as any).focus();
    }
  }, [pathname, navType]);

  return null;
};

export default ScrollToTop;
