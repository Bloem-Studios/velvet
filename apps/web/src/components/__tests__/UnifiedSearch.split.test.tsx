import { describe, expect, it } from 'vitest';
import { useUnifiedSearch } from '../../modules/search/hooks/useUnifiedSearch';
import { useUnifiedSearchKeyboard } from '../../modules/search/hooks/useUnifiedSearchKeyboard';
import SearchOverlay from '../../modules/search/components/SearchOverlay';
import SearchResultsPanel from '../../modules/search/components/SearchResultsPanel';

describe('UnifiedSearch split modules', () => {
  it('exports extracted search hooks and components', () => {
    expect(typeof useUnifiedSearch).toBe('function');
    expect(typeof useUnifiedSearchKeyboard).toBe('function');
    expect(typeof SearchOverlay).toBe('function');
    expect(typeof SearchResultsPanel).toBe('function');
  });
});
