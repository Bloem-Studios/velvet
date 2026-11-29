import React from 'react';
import { Link } from '@tanstack/react-router';
import type { SearchNavigationIntent } from '../searchContracts';

interface SearchSectionHeaderProps {
  title: string;
  compact?: boolean;
  action?: SearchNavigationIntent;
  actionLabel?: string;
}

const SearchSectionHeader: React.FC<SearchSectionHeaderProps> = ({
  title,
  compact = false,
  action,
  actionLabel,
}) => {
  if (compact) {
    return (
      <div className="flex items-center justify-between gap-3 bg-noir-900/50 px-3 py-2">
        <h3 className="text-xs font-medium uppercase tracking-wider text-pearl-400">{title}</h3>
        {action && actionLabel ? (
          <Link
            to={action.to}
            params={'params' in action ? action.params : undefined}
            search={'search' in action ? action.search : undefined}
            className="text-[11px] font-medium text-pearl-400 hover:text-pearl-200"
          >
            {actionLabel}
          </Link>
        ) : null}
      </div>
    );
  }

  return (
    <div className="mb-4 flex items-center justify-between gap-3">
      <h2 className="font-display text-2xl text-pearl-50">{title}</h2>
      {action && actionLabel ? (
        <Link
          to={action.to}
          params={'params' in action ? action.params : undefined}
          search={'search' in action ? action.search : undefined}
          className="rounded-lg bg-crimson-600 px-4 py-2 text-sm font-medium text-pearl-50 transition-colors duration-150 hover:bg-crimson-500"
        >
          {actionLabel}
        </Link>
      ) : null}
    </div>
  );
};

export default SearchSectionHeader;
