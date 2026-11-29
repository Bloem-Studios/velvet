import { renderHook, act } from '@testing-library/react';
import { useRecentSearches } from '../useRecentSearches';

const STORAGE_KEY = 'recentSearches';

describe('useRecentSearches', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('returns empty array when no searches stored', () => {
    const { result } = renderHook(() => useRecentSearches());
    expect(result.current.searches).toEqual([]);
  });

  it('adds a search to the list', () => {
    const { result } = renderHook(() => useRecentSearches());
    act(() => result.current.addSearch('test query'));
    expect(result.current.searches[0]).toBe('test query');
  });

  it('deduplicates searches (moves to front)', () => {
    const { result } = renderHook(() => useRecentSearches());
    act(() => result.current.addSearch('first'));
    act(() => result.current.addSearch('second'));
    act(() => result.current.addSearch('first'));
    expect(result.current.searches).toEqual(['first', 'second']);
  });

  it('limits to 10 entries', () => {
    const { result } = renderHook(() => useRecentSearches());
    for (let i = 0; i < 15; i++) {
      act(() => result.current.addSearch(`query-${i}`));
    }
    expect(result.current.searches.length).toBe(10);
  });

  it('removes a specific search', () => {
    const { result } = renderHook(() => useRecentSearches());
    act(() => result.current.addSearch('keep'));
    act(() => result.current.addSearch('remove'));
    act(() => result.current.removeSearch('remove'));
    expect(result.current.searches).toEqual(['keep']);
  });

  it('clears all searches', () => {
    const { result } = renderHook(() => useRecentSearches());
    act(() => result.current.addSearch('one'));
    act(() => result.current.addSearch('two'));
    act(() => result.current.clearAll());
    expect(result.current.searches).toEqual([]);
  });

  it('persists to localStorage', () => {
    const { result } = renderHook(() => useRecentSearches());
    act(() => result.current.addSearch('persistent'));
    const stored = JSON.parse(localStorage.getItem(STORAGE_KEY) || '[]');
    expect(stored).toContain('persistent');
  });
});
