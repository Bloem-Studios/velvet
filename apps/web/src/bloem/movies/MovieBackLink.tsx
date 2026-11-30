import React, { useMemo, useSyncExternalStore } from 'react';
import { Link, useLocation, useRouter } from '@tanstack/react-router';
import { ArrowLeftIcon } from '@heroicons/react/24/outline';
import { t } from '@lingui/core/macro';

import { historyEntryOf } from '../../platform/router/backOrigin';
import { backOriginLabel } from '../../platform/router/backOriginLabel';
import { backOriginBefore, subscribeBackOrigins } from '../../platform/router/backOriginTitles';

// Bloem: the movie page's back link. It uses upstream's back-origin mechanism (same history
// records, same go-back behaviour as BackLink) but words the pages a movie comes from as movies:
// upstream's own labels say "scenes". An origin with a title ("Back to <title>") or any other
// page keeps upstream's label.

const movieBackLabel = (origin: { pathname: string; title?: string }): string => {
  if (!origin.title) {
    if (origin.pathname === '/scenes') return t`Back to movies`;
    if (/^\/scene\/[^/]+$/.test(origin.pathname)) return t`Back to movie`;
  }
  return backOriginLabel(origin);
};

const MovieBackLink: React.FC<{ libraryId?: string; className?: string }> = ({
  libraryId,
  className,
}) => {
  const router = useRouter();
  const index = useLocation({ select: (location) => historyEntryOf(location.state).index });
  const search = useMemo(() => (libraryId ? { library: libraryId } : undefined), [libraryId]);
  const origin = useSyncExternalStore(
    subscribeBackOrigins,
    () => {
      const found = backOriginBefore(index);
      return found ? `${found.pathname}\u0000${found.title ?? ''}` : '';
    },
    () => ''
  );
  const [pathname, title] = origin ? origin.split('\u0000') : ['', ''];
  const label = origin
    ? movieBackLabel(title ? { pathname, title } : { pathname })
    : t`Back to movies`;
  return (
    <Link
      to="/scenes"
      search={search}
      onClick={(event) => {
        if (!origin || event.defaultPrevented || event.button !== 0) return;
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        event.preventDefault();
        router.history.back();
      }}
      className={className}
    >
      <ArrowLeftIcon className="rtl:-scale-x-100 h-4 w-4" aria-hidden="true" />
      {label}
    </Link>
  );
};

export default MovieBackLink;
