import React, { useCallback, useContext, useEffect, useRef, useState } from 'react';
import { BuildingLibraryIcon, CheckIcon } from '@heroicons/react/24/outline';
import { QueryClientContext, useQueryClient } from '@tanstack/react-query';
import { useLocation, useNavigate, useSearch } from '@tanstack/react-router';
import { t } from '@lingui/core/macro';

import { useLibrarySelection } from '../platform/velvet/librarySelection';
import { switchCurrentLibrary } from './currentLibrary';

// Bloem: the header's library switcher, styled like VideoTypeDropdown. It lists the libraries
// in API order and shows only when there are two or more.

// Admin uses `library` for the library being administered (its picker and review links), not
// the one being browsed, so on /admin and below the address never names the browsing library.
const isAdminPath = (pathname: string): boolean =>
  pathname === '/admin' || pathname.startsWith('/admin/');

/** The browsing library the address names, or '' when it names none. */
const urlLibrary = (pathname: string, search: Record<string, unknown>): string =>
  !isAdminPath(pathname) && typeof search.library === 'string' ? search.library : '';

interface LibrarySwitcherProps {
  /** Icon only, for the narrow mobile header. */
  compact?: boolean;
}

const LibrarySwitcherMenu: React.FC<LibrarySwitcherProps> = ({ compact = false }) => {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const pathname = useLocation({ select: (location) => location.pathname });
  const addressLibrary = urlLibrary(pathname, search);
  const { libraries, libraryId } = useLibrarySelection(addressLibrary);
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const [isOpen, setIsOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const current = libraries.find((library) => library.id === libraryId);
  const currentName = current?.name ?? '';

  const handleSelect = useCallback(
    (id: string) => {
      setIsOpen(false);
      buttonRef.current?.focus();
      // A view that names its library in the address follows the switch too.
      if (addressLibrary && addressLibrary !== id) {
        void navigate({
          to: pathname,
          search: ((previous: Record<string, unknown>) => ({ ...previous, library: id })) as never,
          replace: true,
        });
      }
      void switchCurrentLibrary(queryClient, id);
    },
    [addressLibrary, navigate, pathname, queryClient]
  );

  const handleKeyDown = useCallback(
    (event: React.KeyboardEvent<HTMLDivElement>) => {
      if (isOpen && event.key === 'Escape') {
        setIsOpen(false);
        buttonRef.current?.focus();
      }
    },
    [isOpen]
  );

  useEffect(() => {
    if (!isOpen) return;
    const handleClickOutside = (event: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(event.target as Node)) {
        setIsOpen(false);
      }
    };
    document.addEventListener('mousedown', handleClickOutside);
    return () => document.removeEventListener('mousedown', handleClickOutside);
  }, [isOpen]);

  if (libraries.length < 2) return null;

  return (
    <div ref={containerRef} className="relative" onKeyDown={handleKeyDown}>
      <button
        ref={buttonRef}
        type="button"
        onClick={() => setIsOpen((open) => !open)}
        aria-haspopup="listbox"
        aria-expanded={isOpen}
        aria-label={t`Library: ${currentName}`}
        className={`flex h-11 items-center justify-center gap-2 rounded-lg text-pearl-300 transition-colors duration-150 hover:bg-noir-700 hover:text-pearl-100 ${
          compact ? 'w-11' : 'max-w-[11rem] px-3'
        }`}
      >
        <BuildingLibraryIcon className="h-[18px] w-[18px] flex-shrink-0" />
        {!compact && <span className="truncate text-sm">{currentName}</span>}
      </button>

      {isOpen && (
        <ul
          role="listbox"
          aria-label={t`Library`}
          // On the narrow header the button can sit anywhere, so the list spans the screen.
          className={`z-50 max-h-[60vh] overflow-y-auto rounded-lg border border-noir-700 bg-noir-800 shadow-lg animate-fade-in ${
            compact ? 'fixed inset-x-2 top-16' : 'absolute end-0 mt-2 w-56'
          }`}
        >
          {libraries.map(({ id, name }) => {
            const isSelected = id === libraryId;
            return (
              <li
                key={id}
                role="option"
                aria-selected={isSelected}
                onClick={() => handleSelect(id)}
                onKeyDown={(event) => {
                  if (event.key === 'Enter' || event.key === ' ') {
                    event.preventDefault();
                    handleSelect(id);
                  }
                }}
                tabIndex={0}
                className={`flex min-h-[44px] cursor-pointer items-center gap-3 px-3 text-sm transition-colors duration-100 ${
                  isSelected
                    ? 'bg-noir-700 text-pearl-100'
                    : 'text-pearl-300 hover:bg-noir-700 hover:text-pearl-100'
                }`}
              >
                <span className="min-w-0 flex-1 truncate">{name}</span>
                {isSelected && <CheckIcon aria-hidden="true" className="h-4 w-4 flex-shrink-0" />}
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
};

/**
 * A `?library=` address makes that library current, so a shared link or the Scenes page's own
 * library picker carries over to every other view. A link to a library that no longer exists
 * keeps the saved choice, and so does Admin's own `?library=`. Mounted once by the app shell;
 * renders nothing.
 */
const LibraryUrlSyncEffect: React.FC = () => {
  const pathname = useLocation({ select: (location) => location.pathname });
  const requested = urlLibrary(pathname, useSearch({ strict: false }) as Record<string, unknown>);
  const { libraries } = useLibrarySelection();
  const queryClient = useQueryClient();

  useEffect(() => {
    if (requested && libraries.some((library) => library.id === requested)) {
      void switchCurrentLibrary(queryClient, requested);
    }
  }, [libraries, queryClient, requested]);

  return null;
};

// Both render nothing outside a QueryClientProvider: upstream's shell tests render Layout bare.
const useHasQueryClient = () => Boolean(useContext(QueryClientContext));

const LibrarySwitcher: React.FC<LibrarySwitcherProps> = (props) =>
  useHasQueryClient() ? <LibrarySwitcherMenu {...props} /> : null;

export const LibraryUrlSync: React.FC = () =>
  useHasQueryClient() ? <LibraryUrlSyncEffect /> : null;

export default LibrarySwitcher;
