import React, { useEffect, useMemo, useRef } from 'react';
import { Link, useLocation } from '@tanstack/react-router';
import {
  HomeIcon,
  FilmIcon,
  UserGroupIcon,
  BuildingOffice2Icon,
  PhotoIcon,
  TagIcon,
  BookmarkIcon,
  ChevronDownIcon,
  EllipsisHorizontalIcon,
} from '@heroicons/react/24/outline';
import { useAppLocale } from '../i18n/LinguiAppProvider';
import { useCollectionsAvailability } from '../app/context/CollectionsProvider';
import { t } from '@lingui/core/macro';
import ScenesNavLabel from '../bloem/ScenesNavLabel';
import { useLibraryNavItems } from '../bloem/libraryNavItems';

type NavigationPath =
  | '/'
  | '/scenes'
  | '/performers'
  | '/studios'
  | '/galleries'
  | '/categories'
  | '/collection'
  | '/favorites';

interface NavItem {
  key?: string; // Bloem: several items share /scenes, one per library
  path: NavigationPath;
  label: React.ReactNode;
  exact?: boolean;
  Icon: React.FC<{ className?: string }>;
  matchPaths?: string[]; // additional paths that count as "active"
  search?: { library: string }; // Bloem: a library tab's library
  active?: boolean; // Bloem: a library tab knows itself whether it is active
}

interface PillNavProps {
  compactSearchOpen?: boolean;
}

const PillNav: React.FC<PillNavProps> = ({ compactSearchOpen = false }) => {
  const location = useLocation();
  const { locale } = useAppLocale();
  const moreRef = useRef<HTMLDetailsElement>(null);

  const { available: showCollection } = useCollectionsAvailability();
  // Bloem: one tab per library in place of Scenes, when there are two or more.
  const libraryItems = useLibraryNavItems();

  const navItems = useMemo<NavItem[]>(() => {
    const items: NavItem[] = [
      { path: '/', label: t`Home`, exact: true, Icon: HomeIcon },
      ...(libraryItems ?? [
        { path: '/scenes' as const, label: <ScenesNavLabel />, Icon: FilmIcon },
      ]),
      { path: '/performers', label: t`Performers`, Icon: UserGroupIcon },
      { path: '/studios', label: t`Studios`, Icon: BuildingOffice2Icon },
      {
        path: '/galleries',
        label: t`Galleries`,
        Icon: PhotoIcon,
        matchPaths: ['/galleries', '/images'],
      },
      {
        path: '/categories',
        label: t`Categories`,
        Icon: TagIcon,
        matchPaths: ['/categories', '/tags'],
      },
    ];

    if (showCollection) {
      items.push({
        path: '/collection',
        label: t`My Collection`,
        Icon: BookmarkIcon,
        matchPaths: ['/collection', '/favorites', '/playlists', '/playlist'],
      });
    }

    return items;
  }, [locale, showCollection, libraryItems]); // eslint-disable-line react-hooks/exhaustive-deps -- locale refreshes Lingui macro output.

  const isActive = (item: NavItem) => {
    if (item.active !== undefined) return item.active;
    if (item.exact) return location.pathname === item.path;
    if (item.matchPaths) {
      return item.matchPaths.some((p) => location.pathname.startsWith(p));
    }
    return location.pathname.startsWith(item.path);
  };

  useEffect(() => {
    if (moreRef.current) moreRef.current.open = false;
  }, [location.pathname]);

  useEffect(() => {
    const closeMore = (event: PointerEvent | KeyboardEvent) => {
      const details = moreRef.current;
      if (!details?.open) return;

      if (event instanceof KeyboardEvent) {
        if (event.key !== 'Escape') return;
        details.open = false;
        details.querySelector('summary')?.focus();
        return;
      }

      if (!details.contains(event.target as Node)) details.open = false;
    };

    document.addEventListener('pointerdown', closeMore);
    document.addEventListener('keydown', closeMore);
    return () => {
      document.removeEventListener('pointerdown', closeMore);
      document.removeEventListener('keydown', closeMore);
    };
  }, []);

  // Bloem: library tabs are always primary; what follows them moves to More instead.
  const primaryItemCount =
    (compactSearchOpen ? 2 : 3) + (libraryItems ? libraryItems.length - 1 : 0);
  const primaryItems = navItems.slice(0, primaryItemCount);
  const secondaryItems = navItems.slice(primaryItemCount);
  const secondaryActive = secondaryItems.some(isActive);

  const renderLink = (item: NavItem, menu = false) => (
    <Link
      key={item.key ?? item.path}
      to={item.path}
      search={item.search}
      className={`flex min-h-[36px] items-center gap-1.5 whitespace-nowrap border-b-2 text-[13px] font-medium transition-colors duration-150 ${
        menu ? 'w-full px-3 py-2' : 'px-3 py-1.5'
      } ${
        isActive(item)
          ? 'border-crimson-500 text-pearl-50'
          : 'border-transparent text-pearl-400 hover:text-pearl-200'
      }`}
    >
      <item.Icon className="h-3.5 w-3.5" />
      {item.label}
    </Link>
  );

  return (
    <nav
      data-help-tour="primary-nav"
      className="hidden min-w-0 flex-1 items-center gap-1 overflow-visible lg:flex"
      aria-label={t`Main navigation`}
    >
      {primaryItems.map((item) => renderLink(item))}

      <div className="hidden items-center gap-1 2xl:flex">
        {secondaryItems.map((item) => renderLink(item))}
      </div>

      {secondaryItems.length > 0 ? (
        <details ref={moreRef} className="group relative 2xl:hidden">
          <summary
            className={`flex min-h-[36px] cursor-pointer list-none items-center gap-1.5 whitespace-nowrap border-b-2 px-3 py-1.5 text-[13px] font-medium transition-colors [&::-webkit-details-marker]:hidden ${
              secondaryActive
                ? 'border-crimson-500 text-pearl-50'
                : 'border-transparent text-pearl-400 hover:text-pearl-200'
            }`}
          >
            <EllipsisHorizontalIcon className="h-4 w-4" />
            {t`More`}
            <ChevronDownIcon className="h-3 w-3 transition-transform group-open:rotate-180" />
          </summary>
          <div className="absolute start-0 top-[calc(100%+8px)] z-[60] min-w-48 space-y-1 rounded-lg border border-noir-700 bg-noir-850 p-1.5 shadow-dropdown">
            {secondaryItems.map((item) => renderLink(item, true))}
          </div>
        </details>
      ) : null}
    </nav>
  );
};

export default PillNav;
