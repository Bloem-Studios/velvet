import React, { useEffect } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { useUnifiedSearch } from '../modules/search/hooks/useUnifiedSearch';
import SearchOverlay from '../modules/search/components/SearchOverlay';

interface UnifiedSearchProps {
  externalOpen?: boolean;
  onClose?: () => void;
  compact?: boolean;
  onOpenChange?: (isOpen: boolean) => void;
}

const UnifiedSearch: React.FC<UnifiedSearchProps> = ({
  externalOpen,
  onClose,
  compact = false,
  onOpenChange,
}) => {
  const navigate = useNavigate();
  const search = useUnifiedSearch({ externalOpen, onClose });

  useEffect(() => {
    onOpenChange?.(search.isOpen);
  }, [onOpenChange, search.isOpen]);

  return (
    <SearchOverlay
      isMobile={search.isMobile}
      compact={compact}
      isOpen={search.isOpen}
      inputRef={search.inputRef}
      query={search.query}
      setQuery={search.setQuery}
      handleKeyDown={search.handleKeyDown}
      selectedIndex={search.selectedIndex}
      isLoading={search.isLoading}
      setIsOpen={search.setIsOpen}
      closeSearch={search.closeSearch}
      recentSearches={search.recentSearches}
      removeSearch={search.removeSearch}
      clearAll={search.clearAll}
      suggestions={search.suggestions}
      hasResults={search.hasResults}
      topResult={search.topResult}
      setSelectedIndex={search.setSelectedIndex}
      sceneBaseIndex={search.sceneBaseIndex}
      performerBaseIndex={search.performerBaseIndex}
      studioBaseIndex={search.studioBaseIndex}
      navigate={navigate}
      handleSearchAll={search.handleSearchAll}
      handleRecentSearchSelect={search.handleRecentSearchSelect}
      panelRef={search.panelRef}
      panelId={search.panelId}
      optionIdPrefix={search.optionIdPrefix}
    />
  );
};

export default UnifiedSearch;
