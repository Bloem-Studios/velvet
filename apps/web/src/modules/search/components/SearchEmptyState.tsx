import React, { useEffect, useState } from 'react';
import { ClockIcon, XMarkIcon } from '@heroicons/react/24/outline';
import { fetchTrendingSearchTags, type TrendingSearchTag } from '../searchClient';
import { t } from '@lingui/core/macro';
import { useSceneNoun } from '../../../bloem/movieNoun';

interface SearchEmptyStateProps {
  recentSearches: string[];
  onSelectRecent: (query: string) => void;
  onRemoveRecent: (query: string) => void;
  onClearRecent: () => void;
}

const SearchEmptyState: React.FC<SearchEmptyStateProps> = ({
  recentSearches,
  onSelectRecent,
  onRemoveRecent,
  onClearRecent,
}) => {
  const [trendingTags, setTrendingTags] = useState<TrendingSearchTag[]>([]);
  const sceneNoun = useSceneNoun(); // Bloem: "Movies" in a movie library

  useEffect(() => {
    const controller = new AbortController();
    fetchTrendingSearchTags({ signal: controller.signal })
      .then((tags) => {
        if (tags.length > 0) {
          setTrendingTags(tags);
        }
      })
      .catch((error) => {
        if (error instanceof DOMException && error.name === 'AbortError') return;
      });

    return () => controller.abort();
  }, []);

  return (
    <div className="p-4 space-y-5">
      {/* Recent Searches */}
      {recentSearches.length > 0 && (
        <div>
          <div className="flex items-center justify-between mb-2">
            <h3 className="text-xs font-medium text-pearl-400 uppercase tracking-wider">
              {t`Recent Searches`}
            </h3>
            <button
              onClick={onClearRecent}
              className="text-xs text-pearl-500 hover:text-pearl-300 transition-colors"
            >
              {t`Clear history`}
            </button>
          </div>
          <ul className="space-y-0.5">
            {recentSearches.map((query) => (
              <li key={query} className="flex items-center group">
                <button
                  onClick={() => onSelectRecent(query)}
                  className="flex-1 flex items-center gap-2.5 px-2 py-2 min-h-[40px] text-sm text-pearl-200 hover:bg-noir-700/50 rounded-md transition-colors text-start"
                >
                  <ClockIcon className="w-4 h-4 text-pearl-500 flex-shrink-0" />
                  <span className="truncate">{query}</span>
                </button>
                <button
                  onClick={() => onRemoveRecent(query)}
                  className="p-1.5 text-pearl-600 hover:text-pearl-300 opacity-0 group-hover:opacity-100 transition-all"
                  aria-label={`Remove "${query}" from recent searches`}
                >
                  <XMarkIcon className="w-3.5 h-3.5" />
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}

      {/* Trending Tags */}
      {trendingTags.length > 0 && (
        <div>
          <h3 className="text-xs font-medium text-pearl-400 uppercase tracking-wider mb-2">
            {t`Trending tags`}
          </h3>
          <div className="flex flex-wrap gap-2">
            {trendingTags.map((tag) => (
              <button
                key={tag.id}
                onClick={() => onSelectRecent(tag.name)}
                className="px-3 py-1.5 text-xs text-pearl-300 bg-noir-700/60 hover:bg-noir-600/60 border border-noir-600/40 rounded-full transition-colors"
              >
                {tag.name}
              </button>
            ))}
          </div>
        </div>
      )}

      {/* Fully empty — no recent searches and no trending tags yet */}
      {recentSearches.length === 0 && trendingTags.length === 0 && (
        <p className="text-sm text-pearl-500 text-center py-6">
          {sceneNoun.isMovies
            ? t`Search for movies, performers, studios, or tags to get started.`
            : t`Search for scenes, performers, studios, or tags to get started.`}
        </p>
      )}
    </div>
  );
};

export default SearchEmptyState;
