import React from 'react';
import { useSearch } from '@tanstack/react-router';

import Search from '../../app/pages/Search';
import SearchPage from './SearchPage';

// Bloem: /search is the Bloem search page; /search?advanced=1 keeps upstream's catalog lookup (every kind,
// query modes, saved views), which the search page links to.
const BloemSearchRoute: React.FC = () => {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  return search.advanced === '1' || search.advanced === 1 ? <Search /> : <SearchPage />;
};

export default BloemSearchRoute;
