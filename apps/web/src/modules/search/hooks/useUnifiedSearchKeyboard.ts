import { useEffect } from 'react';
import { getSearchSelectionIntent } from '../searchSession';

export function useUnifiedSearchKeyboard({
  inputRef,
  navItems,
  selectedIndex,
  setSelectedIndex,
  handleNavItemSelect,
  handleSearchAll,
  closeSearch,
  setIsOpen,
  isMobile,
}: any) {
  useEffect(() => {
    const handleGlobalKeydown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === 'k') {
        e.preventDefault();
        inputRef.current?.focus();
        setIsOpen(true);
      }
    };
    document.addEventListener('keydown', handleGlobalKeydown);
    return () => document.removeEventListener('keydown', handleGlobalKeydown);
  }, [inputRef, setIsOpen]);

  return (e: React.KeyboardEvent) => {
    const intent = getSearchSelectionIntent({
      key: e.key,
      selectedIndex,
      itemCount: navItems.length,
    });

    if (intent.type === 'none') return;

    e.preventDefault();

    switch (intent.type) {
      case 'select':
        setSelectedIndex(intent.selectedIndex);
        break;
      case 'choose':
        handleNavItemSelect(navItems[intent.selectedIndex]);
        break;
      case 'search-all':
        handleSearchAll();
        break;
      case 'close':
        if (isMobile) {
          closeSearch();
        } else {
          setIsOpen(false);
          inputRef.current?.blur();
        }
        break;
    }
  };
}
