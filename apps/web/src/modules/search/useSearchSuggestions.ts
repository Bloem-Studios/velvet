import { useEffect, useRef, useState } from 'react';
import { fetchSearchSuggestions, type SearchSuggestionsResponse } from './searchClient';
import { useCurrentLibraryId } from '../../bloem/currentLibrary';
import { startJourney } from '../../platform/performance/journeys';
import { useCompleteJourneyWhen } from '../../platform/performance/useJourney';

interface UseSearchSuggestionsOptions {
  minLength?: number;
  debounceMs?: number;
  onClear?: () => void;
  onError?: (error: unknown) => void;
  onSuccess?: (suggestions: SearchSuggestionsResponse) => void;
}

export function useSearchSuggestions(
  query: string,
  { minLength = 2, debounceMs = 300, onClear, onError, onSuccess }: UseSearchSuggestionsOptions = {}
) {
  const [suggestions, setSuggestions] = useState<SearchSuggestionsResponse | null>(null);
  const [isLoading, setIsLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const abortControllerRef = useRef<AbortController | null>(null);
  // Bloem: suggestions come from the current library, so a switch asks again.
  const libraryId = useCurrentLibraryId();

  useEffect(() => {
    abortControllerRef.current?.abort();

    if (query.length < minLength) {
      setSuggestions(null);
      setIsLoading(false);
      setError(null);
      onClear?.();
      return;
    }

    let isStale = false;
    const timeoutId = window.setTimeout(async () => {
      const controller = new AbortController();
      abortControllerRef.current = controller;
      // The debounced query is the search intent; results are measured once rendered.
      startJourney('search_results');

      setIsLoading(true);
      setError(null);

      try {
        const nextSuggestions = await fetchSearchSuggestions(query, {
          signal: controller.signal,
        });

        if (isStale || controller.signal.aborted) return;
        setSuggestions(nextSuggestions);
        onSuccess?.(nextSuggestions);
      } catch (caughtError) {
        if (caughtError instanceof DOMException && caughtError.name === 'AbortError') {
          return;
        }
        if (isStale) return;
        console.error('Search suggestions error:', caughtError);
        setSuggestions(null);
        setError('Search is temporarily unavailable');
        onError?.(caughtError);
      } finally {
        if (!isStale && !controller.signal.aborted) {
          setIsLoading(false);
        }
      }
    }, debounceMs);

    return () => {
      isStale = true;
      window.clearTimeout(timeoutId);
      abortControllerRef.current?.abort();
    };
  }, [debounceMs, libraryId, minLength, onClear, onError, onSuccess, query]);

  useCompleteJourneyWhen('search_results', suggestions !== null, suggestions);

  return {
    suggestions,
    isLoading,
    error,
  };
}
