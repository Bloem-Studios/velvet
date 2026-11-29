import { getFormattingLocale } from '../../../i18n/formattingLocale';
import { useAccountKey } from '../../../platform/query/accountQueries';
// src/pages/sfw/SFWFolders.tsx
import React, { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { FolderIcon, FolderOpenIcon } from '@heroicons/react/24/outline';
import { useSFWSearch } from '../../../components/sfw/SFWContext';
import { playlistFoldersQueryOptions } from '../../../platform/query/playlistFoldersQueryOptions';
import { t } from '@lingui/core/macro';
import { useAppLocale } from '../../../i18n/LinguiAppProvider';

const SFWFolders: React.FC = () => {
  const { searchQuery } = useSFWSearch();
  const { locale } = useAppLocale();
  const account = useAccountKey();
  const { data: playlists = [], isLoading: loading } = useQuery({
    ...playlistFoldersQueryOptions(account),
    enabled: account.settled,
  });
  const [selectedId, setSelectedId] = useState<string | null>(null);

  const filtered = useMemo(() => {
    if (!searchQuery) return playlists;
    const q = searchQuery.toLowerCase();
    return playlists.filter(
      (p) => p.name.toLowerCase().includes(q) || (p.description ?? '').toLowerCase().includes(q)
    );
  }, [playlists, searchQuery]);

  return (
    <div className="flex flex-col h-full">
      {/* Header */}
      <div className="px-6 py-3 bg-gray-50 border-b border-gray-200 flex-shrink-0 flex items-center justify-between">
        <h2 className="text-sm font-medium text-gray-700">
          {t`Folders`}
          {playlists.length > 0 && (
            <span className="ms-2 text-gray-400 font-normal">
              ({playlists.length.toLocaleString(getFormattingLocale(locale))})
            </span>
          )}
        </h2>
      </div>

      <div className="flex-1 overflow-y-auto">
        {loading ? (
          <div className="flex items-center justify-center py-12 text-gray-400 text-sm">
            {t`Loading folders...`}
          </div>
        ) : filtered.length === 0 ? (
          <div className="flex flex-col items-center justify-center py-12 text-gray-400">
            <FolderIcon className="h-8 w-8 mb-2 opacity-40" />
            <span className="text-sm">{t`No folders yet`}</span>
          </div>
        ) : (
          filtered.map((playlist) => {
            const isOpen = selectedId === playlist.id;
            return (
              <button
                key={playlist.id}
                className="w-full flex items-center gap-4 px-6 py-3 border-b border-gray-100 hover:bg-gray-50 transition-colors text-start"
                onClick={() => setSelectedId(isOpen ? null : playlist.id)}
              >
                {/* Folder icon */}
                <div className="flex-shrink-0 text-blue-500">
                  {isOpen ? (
                    <FolderOpenIcon className="h-5 w-5" />
                  ) : (
                    <FolderIcon className="h-5 w-5" />
                  )}
                </div>

                {/* Name + description */}
                <div className="flex-1 min-w-0">
                  <span className="text-sm font-medium text-gray-800 truncate block">
                    {playlist.name}
                  </span>
                  {playlist.description && (
                    <span className="text-xs text-gray-400 truncate block">
                      {playlist.description}
                    </span>
                  )}
                </div>

                {/* Item count badge */}
                {playlist.itemCount > 0 && (
                  <div className="flex-shrink-0">
                    <span className="inline-flex items-center justify-center min-w-[20px] h-5 px-1.5 rounded-full bg-blue-100 text-blue-700 text-[11px] font-medium tabular-nums">
                      {playlist.itemCount}
                    </span>
                  </div>
                )}
              </button>
            );
          })
        )}
      </div>
    </div>
  );
};

export default SFWFolders;
