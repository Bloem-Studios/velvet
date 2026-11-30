import React, { useState, useEffect, useRef, useCallback } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { MagnifyingGlassIcon } from '@heroicons/react/24/outline';
import {
  createSearchSuggestionSession,
  getSearchSelectionIntent,
  getSearchSessionNavigationIntent,
  type SearchSessionItem,
} from '../modules/search/searchSession';
import { useAppLocale } from '../i18n/LinguiAppProvider';
import { useSearchSuggestions } from '../modules/search/useSearchSuggestions';

import { t } from '@lingui/core/macro';
import { useSceneNoun } from '../bloem/movieNoun';

interface SearchAutocompleteProps {
  placeholder?: string;
  className?: string;
  /** Compact mode for embedding in the nav bar */
  compact?: boolean;
}

const SearchAutocomplete: React.FC<SearchAutocompleteProps> = ({
  placeholder,
  className = '',
  compact = false,
}) => {
  const { locale } = useAppLocale();
  const sceneNoun = useSceneNoun(); // Bloem: "Movies" in a movie library
  // Use shorter placeholder on mobile or compact mode
  const isMobile = typeof window !== 'undefined' && window.innerWidth < 640;
  const defaultPlaceholder = React.useMemo(
    () =>
      isMobile || compact
        ? t`Search everything...`
        : sceneNoun.isMovies
          ? t`Search movies, performers, studios, or tags... (⌘K)`
          : t`Search scenes, performers, studios, or tags... (⌘K)`,
    [compact, isMobile, locale, sceneNoun.isMovies] // eslint-disable-line react-hooks/exhaustive-deps -- locale refreshes Lingui macro output.
  );
  const navigate = useNavigate();
  const [query, setQuery] = useState('');
  const [isOpen, setIsOpen] = useState(false);
  const [selectedIndex, setSelectedIndex] = useState(-1);
  const inputRef = useRef<HTMLInputElement>(null);
  const dropdownRef = useRef<HTMLDivElement>(null);
  const handleSuggestionsClear = useCallback(() => {
    setIsOpen(false);
    setSelectedIndex(-1);
  }, []);
  const handleSuggestionsSuccess = useCallback(() => {
    setIsOpen(true);
    setSelectedIndex(-1);
  }, []);
  const { suggestions, isLoading } = useSearchSuggestions(query, {
    onClear: handleSuggestionsClear,
    onSuccess: handleSuggestionsSuccess,
  });

  const searchSession = React.useMemo(
    () =>
      createSearchSuggestionSession({
        query,
        suggestions,
        includeScenes: false,
        includeTopResult: false,
        includeSearchAll: true,
      }),
    [query, suggestions, locale] // eslint-disable-line react-hooks/exhaustive-deps -- locale refreshes Lingui macro output.
  );
  const performerItems = searchSession.items.filter((item) => item.type === 'performer');
  const studioItems = searchSession.items.filter((item) => item.type === 'studio');
  const tagItems = searchSession.items.filter((item) => item.type === 'tag');
  const hasResults = searchSession.hasResults;

  // Handle click outside to close dropdown
  useEffect(() => {
    const handleClickOutside = (event: MouseEvent) => {
      if (
        dropdownRef.current &&
        !dropdownRef.current.contains(event.target as Node) &&
        inputRef.current &&
        !inputRef.current.contains(event.target as Node)
      ) {
        setIsOpen(false);
      }
    };

    document.addEventListener('mousedown', handleClickOutside);
    return () => document.removeEventListener('mousedown', handleClickOutside);
  }, []);

  // Keyboard shortcut for search (Cmd+K)
  useEffect(() => {
    const handleKeydown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === 'k') {
        e.preventDefault();
        inputRef.current?.focus();
      }
    };
    document.addEventListener('keydown', handleKeydown);
    return () => document.removeEventListener('keydown', handleKeydown);
  }, []);

  const navigateToSearchItem = useCallback(
    (item: SearchSessionItem) => {
      setIsOpen(false);
      setQuery('');
      inputRef.current?.blur();
      navigate(getSearchSessionNavigationIntent(item));
    },
    [navigate]
  );

  const handleSearch = useCallback(() => {
    if (searchSession.searchAllItem) {
      navigateToSearchItem(searchSession.searchAllItem);
    }
  }, [navigateToSearchItem, searchSession.searchAllItem]);

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (!isOpen || !hasResults) {
      if (e.key === 'Enter') {
        e.preventDefault();
        handleSearch();
      }
      return;
    }

    const intent = getSearchSelectionIntent({
      key: e.key,
      selectedIndex,
      itemCount: searchSession.items.length,
    });

    if (intent.type === 'none') return;

    e.preventDefault();

    switch (intent.type) {
      case 'select':
        setSelectedIndex(intent.selectedIndex);
        break;
      case 'choose':
        navigateToSearchItem(searchSession.items[intent.selectedIndex]);
        break;
      case 'search-all':
        handleSearch();
        break;
      case 'close':
        setIsOpen(false);
        inputRef.current?.blur();
        break;
    }
  };

  // Handle form submit
  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    handleSearch();
  };

  const renderSuggestionItem = (item: SearchSessionItem) => {
    const isSelected = selectedIndex === item.index;
    const type = item.type;

    return (
      <button
        key={item.id}
        onClick={() => navigateToSearchItem(item)}
        onMouseEnter={() => setSelectedIndex(item.index)}
        className={`w-full flex items-center gap-3 px-3 py-3 min-h-[44px] text-start transition-all duration-150 ${
          isSelected ? 'bg-noir-700' : 'hover:bg-noir-700/50'
        }`}
      >
        {item.thumbnailUrl && type !== 'scene' ? (
          <img
            src={item.thumbnailUrl}
            alt=""
            className={`flex-shrink-0 object-cover bg-noir-700 ${
              type === 'performer' ? 'w-8 h-8 rounded-full' : 'w-8 h-8 rounded-md'
            }`}
            onError={(e) => {
              (e.target as HTMLImageElement).style.display = 'none';
            }}
          />
        ) : (
          <div
            className={`flex-shrink-0 bg-noir-700 flex items-center justify-center text-pearl-500 text-xs ${
              type === 'performer' ? 'w-8 h-8 rounded-full' : 'w-8 h-8 rounded-md'
            }`}
          >
            {type === 'performer' ? '👤' : type === 'studio' ? '🎬' : '#'}
          </div>
        )}
        <div className="flex-1 min-w-0">
          <div className="text-sm text-pearl-100 truncate"><bdi>{item.label}</bdi></div>
        </div>
        <span className="flex-shrink-0 text-xs text-pearl-500 capitalize">{type}</span>
      </button>
    );
  };

  return (
    <div className={`relative ${className}`}>
      <form onSubmit={handleSubmit} className="relative">
        <MagnifyingGlassIcon
          className={`absolute top-1/2 -translate-y-1/2 text-pearl-500 ${
            compact ? 'start-2 h-3.5 w-3.5' : 'start-2.5 sm:start-3 h-4 w-4 sm:h-5 sm:w-5'
          }`}
        />

        <input
          ref={inputRef}
          id="global-search"
          name="search"
          type="text"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={handleKeyDown}
          onFocus={() => {
            if (suggestions && hasResults) {
              setIsOpen(true);
            }
          }}
          placeholder={placeholder || defaultPlaceholder}
          aria-label={t`Search content`}
          className={
            compact
              ? 'w-full h-7 ps-7 pe-2 bg-noir-800/80 border border-noir-700/60 text-pearl-200 text-[13px] rounded-md placeholder-pearl-500 focus:outline-none focus:border-pearl-600/40 focus:bg-noir-800 transition-all duration-150'
              : 'w-full h-11 ps-9 sm:ps-10 pe-3 sm:pe-4 bg-noir-850 border border-noir-700 text-pearl-100 text-sm sm:text-base rounded-lg placeholder-pearl-500 focus:outline-none focus:border-crimson-600 focus:ring-1 focus:ring-crimson-600/30 transition-all duration-150'
          }
          autoComplete="off"
          spellCheck={false}
        />

        {isLoading && (
          <div className={`absolute top-1/2 -translate-y-1/2 ${compact ? 'end-2' : 'end-3'}`}>
            <div
              className={`border-2 border-noir-600 border-t-crimson-500 rounded-full animate-spin ${compact ? 'w-3 h-3' : 'w-4 h-4'}`}
            />
          </div>
        )}
      </form>

      {/* Dropdown */}
      {isOpen && hasResults && (
        <div
          ref={dropdownRef}
          className="absolute top-full inset-x-0 mt-1.5 sm:mt-2 bg-noir-800 border border-noir-700 rounded-lg shadow-dropdown overflow-hidden z-50 max-h-[60vh] sm:max-h-80 overflow-y-auto animate-fade-in-down"
        >
          {/* Performers */}
          {performerItems.length > 0 && (
            <div>
              <div className="px-3 py-2 text-xs font-medium text-pearl-400 bg-noir-900 sticky top-0">
                {t`Performers`}
              </div>
              {performerItems.map(renderSuggestionItem)}
            </div>
          )}

          {/* Studios */}
          {studioItems.length > 0 && (
            <div>
              <div className="px-3 py-2 text-xs font-medium text-pearl-400 bg-noir-900 sticky top-0">
                {t`Studios`}
              </div>
              {studioItems.map(renderSuggestionItem)}
            </div>
          )}

          {/* Tags */}
          {tagItems.length > 0 && (
            <div>
              <div className="px-3 py-2 text-xs font-medium text-pearl-400 bg-noir-900 sticky top-0">
                {t`Tags`}
              </div>
              {tagItems.map(renderSuggestionItem)}
            </div>
          )}

          {/* Search all link */}
          <div className="border-t border-noir-700">
            <button
              onClick={handleSearch}
              onMouseEnter={() => {
                if (searchSession.searchAllItem) {
                  setSelectedIndex(searchSession.searchAllItem.index);
                }
              }}
              className={`w-full px-3 py-3 min-h-[44px] text-sm text-start flex items-center gap-2 transition-colors duration-150 ${
                selectedIndex === searchSession.searchAllItem?.index
                  ? 'bg-noir-700 text-pearl-100'
                  : 'text-pearl-400 hover:bg-noir-700/50 hover:text-pearl-100'
              }`}
            >
              <MagnifyingGlassIcon className="w-4 h-4" />
              {t`See all results for "`}
              {query}"
            </button>
          </div>
        </div>
      )}
    </div>
  );
};

export default SearchAutocomplete;
