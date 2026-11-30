import { useContext, useMemo, type FC, type ReactNode } from 'react';
import { QueryClient, QueryClientContext, useQuery } from '@tanstack/react-query';
import { useLocation } from '@tanstack/react-router';
import { CubeTransparentIcon, FilmIcon } from '@heroicons/react/24/outline';

import { librariesQueryOptions, useResolvedLibraryId } from '../platform/velvet/librarySelection';
import { urlLibrary } from './currentLibrary';
import { isVrLibrary, useVrLibraryIds } from './movieLibraries';

// Bloem: a desktop nav tab per library, beside the header switcher. Each opens /scenes in its
// library (LibraryUrlSync then makes it the current library) and is active on /scenes and on a
// scene page while that library is the one being browsed. With fewer than two libraries, while
// the list loads, or outside a QueryClientProvider (upstream's shell tests), there are none and
// the nav keeps its single Scenes/Movies tab.
//
// A tab has FilmIcon, upstream's Scenes icon, which is also the Movies icon, except in a VR
// library, which has CubeTransparentIcon (upstream's VR icon in VideoTypeDropdown). The VR
// libraries come from the gateway config (BLOEM_VR_LIBRARY_IDS): upstream's own VR flag
// (`vrLibrary`) is per source, and sources are admin-only, so the library list a viewer reads
// cannot say which libraries are VR.

export interface LibraryNavItem {
  key: string;
  path: '/scenes';
  search: { library: string };
  label: ReactNode;
  Icon: FC<{ className?: string }>;
  active: boolean;
}

// Stands in for the app's client outside a QueryClientProvider; its queries never run.
const idleClient = new QueryClient();

const useNavLibraries = () => {
  const client = useContext(QueryClientContext);
  const enabled = Boolean(client);
  const libraries = useQuery({ ...librariesQueryOptions(), enabled }, client ?? idleClient);
  // From the location, not useSearch: the tab bar can render outside any route match.
  const { pathname, search } = useLocation({
    select: ({ pathname, search }) => ({ pathname, search }),
  });
  const libraryId = useResolvedLibraryId(
    libraries.data,
    urlLibrary(pathname, search as Record<string, unknown>)
  );
  return { libraries: libraries.data, libraryId, pathname, client };
};

const isLibraryView = (pathname: string): boolean =>
  pathname === '/scenes' || pathname.startsWith('/scene/');

/** One nav item per library, in API order, or null to keep the single Scenes tab. */
export const useLibraryNavItems = (): LibraryNavItem[] | null => {
  const { libraries, libraryId, pathname, client } = useNavLibraries();
  const onLibraryView = isLibraryView(pathname);
  // Only read with tabs to draw, so a single-library shell reads nothing new.
  const vrLibraryIds = useVrLibraryIds({
    enabled: Boolean(client) && (libraries?.length ?? 0) >= 2,
    queryClient: client ?? idleClient,
  });
  return useMemo(() => {
    if (!libraries || libraries.length < 2) return null;
    return libraries.map(({ id, name }) => ({
      key: `library-${id}`,
      path: '/scenes' as const,
      search: { library: id },
      // A long name is cut short on screen; the link's accessible name stays the whole name.
      label: (
        <span title={name} className="max-w-[10rem] truncate">
          {name}
        </span>
      ),
      Icon: isVrLibrary(vrLibraryIds, id) ? CubeTransparentIcon : FilmIcon,
      active: onLibraryView && id === libraryId,
    }));
  }, [libraries, libraryId, onLibraryView, vrLibraryIds]);
};

/**
 * The mobile tab bar's single library tab: the current library's name, its icon (VR or film, as
 * the desktop tabs) and a link that keeps it, or null (fewer than two libraries) to keep the
 * Scenes/Movies label, the film icon and a plain /scenes link.
 */
export const useCurrentLibraryNavTab = (): {
  label: string;
  search: { library: string };
  Icon: FC<{ className?: string }>;
} | null => {
  const { libraries, libraryId, client } = useNavLibraries();
  const vrLibraryIds = useVrLibraryIds({
    enabled: Boolean(client) && (libraries?.length ?? 0) >= 2,
    queryClient: client ?? idleClient,
  });
  return useMemo(() => {
    if (!libraries || libraries.length < 2) return null;
    const current = libraries.find(({ id }) => id === libraryId);
    return current
      ? {
          label: current.name,
          search: { library: current.id },
          Icon: isVrLibrary(vrLibraryIds, current.id) ? CubeTransparentIcon : FilmIcon,
        }
      : null;
  }, [libraries, libraryId, vrLibraryIds]);
};
