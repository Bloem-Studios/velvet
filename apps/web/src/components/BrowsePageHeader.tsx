import React from 'react';
import { FunnelIcon } from '@heroicons/react/24/outline';
import { t } from '@lingui/core/macro';

interface BrowsePageHeaderProps {
  title: string;
  countLabel?: string;
  filtersOpen?: boolean;
  onToggleFilters?: () => void;
  actions?: React.ReactNode;
}

const BrowsePageHeader: React.FC<BrowsePageHeaderProps> = ({
  title,
  countLabel,
  filtersOpen = false,
  onToggleFilters,
  actions,
}) => (
  <header className="sticky top-0 z-30 -mx-4 border-b border-noir-800/60 bg-noir-950/95 px-4 py-4 backdrop-blur-md sm:-mx-6 sm:px-6 lg:-mx-8 lg:px-8">
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div className="min-w-0">
        <h1 className="text-2xl font-semibold tracking-tight text-pearl-50 sm:text-3xl">{title}</h1>
        {countLabel && <p className="mt-1 text-sm text-pearl-500">{countLabel}</p>}
      </div>
      <div className="flex flex-wrap items-center justify-end gap-2">
        {actions}
        {onToggleFilters && (
          <button
            type="button"
            aria-expanded={filtersOpen}
            onClick={onToggleFilters}
            className="inline-flex min-h-[44px] items-center gap-2 rounded-lg border border-noir-700 bg-noir-800 px-4 text-sm font-medium text-pearl-100 transition-colors hover:border-noir-600 hover:bg-noir-700"
          >
            <FunnelIcon className="h-5 w-5" aria-hidden="true" />
            {t`Filters`}
          </button>
        )}
      </div>
    </div>
  </header>
);

export default BrowsePageHeader;
