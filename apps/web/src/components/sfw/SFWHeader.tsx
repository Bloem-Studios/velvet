// src/components/sfw/SFWHeader.tsx
import React, { useState } from 'react';
import { MagnifyingGlassIcon, Cog6ToothIcon } from '@heroicons/react/24/outline';
import { useNavigate } from '@tanstack/react-router';

import { t } from '@lingui/core/macro';

interface SFWHeaderProps {
  searchQuery: string;
  onSearchChange: (query: string) => void;
  onSearchSubmit: (query: string) => void;
  currentFolder: string; // Display name for the current folder
}

const SFWHeader: React.FC<SFWHeaderProps> = ({
  searchQuery,
  onSearchChange,
  onSearchSubmit,
  currentFolder: _currentFolder,
}) => {
  void _currentFolder;
  const navigate = useNavigate();
  const [localQuery, setLocalQuery] = useState(searchQuery);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    onSearchSubmit(localQuery);
  };

  return (
    <header className="h-14 bg-white border-b border-gray-200 flex items-center px-4 gap-4 flex-shrink-0">
      {/* Logo area */}
      <div className="flex items-center gap-2 flex-shrink-0">
        <div className="h-8 w-8 bg-blue-600 rounded-md flex items-center justify-center">
          <span className="text-white text-sm font-bold">{t`M`}</span>
        </div>
        <span className="text-lg font-medium text-gray-800 hidden sm:inline">{t`Mail`}</span>
      </div>

      {/* Search bar */}
      <form onSubmit={handleSubmit} className="flex-1 max-w-2xl">
        <div className="relative">
          <MagnifyingGlassIcon className="absolute start-3 top-1/2 -translate-y-1/2 h-4 w-4 text-gray-400" />
          <input
            type="text"
            value={localQuery}
            onChange={(e) => {
              setLocalQuery(e.target.value);
              onSearchChange(e.target.value);
            }}
            placeholder={t`Search mail`}
            className="w-full h-10 ps-10 pe-4 bg-gray-100 hover:bg-gray-200 focus:bg-white border border-transparent focus:border-blue-300 rounded-full text-sm text-gray-800 placeholder-gray-500 outline-none transition-colors"
          />
        </div>
      </form>

      {/* Right side actions */}
      <div className="flex items-center gap-2 flex-shrink-0">
        <button
          onClick={() => navigate({ to: '/sfw/settings' })}
          className="p-2 min-h-[44px] min-w-[44px] flex items-center justify-center text-gray-500 hover:text-gray-700 hover:bg-gray-100 rounded-full transition-colors"
          aria-label={t`Mail Settings`}
        >
          <Cog6ToothIcon className="h-5 w-5" />
        </button>

        {/* User avatar (fake) */}
        <button className="h-8 w-8 bg-purple-500 rounded-full flex items-center justify-center text-white text-sm font-medium flex-shrink-0">
          {t`J`}
        </button>
      </div>
    </header>
  );
};

export default SFWHeader;
