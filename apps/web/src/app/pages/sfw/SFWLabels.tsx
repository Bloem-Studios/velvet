// src/pages/sfw/SFWLabels.tsx
import React, { useMemo } from 'react';
import { useQuery } from '@tanstack/react-query';
import { getFormattingLocale } from '../../../i18n/formattingLocale';
import { useSFWSearch } from '../../../components/sfw/SFWContext';
import { TagIcon, PencilIcon, TrashIcon } from '@heroicons/react/24/outline';
import { listEntityViews } from '../../../platform/velvet/catalogViewModels';
import { queryKeys } from '../../../platform/query/keys';

import { plural, t } from '@lingui/core/macro';
import { useAppLocale } from '../../../i18n/LinguiAppProvider';

interface Tag {
  id: string;
  name: string;
  sceneCount?: number;
  description?: string;
}

// Deterministic label color from tag name
const getLabelColor = (name: string): string => {
  const colors = [
    'bg-red-100 text-red-700',
    'bg-orange-100 text-orange-700',
    'bg-amber-100 text-amber-700',
    'bg-green-100 text-green-700',
    'bg-teal-100 text-teal-700',
    'bg-blue-100 text-blue-700',
    'bg-indigo-100 text-indigo-700',
    'bg-purple-100 text-purple-700',
    'bg-pink-100 text-pink-700',
    'bg-gray-100 text-gray-700',
  ];

  let hash = 0;
  for (let i = 0; i < name.length; i++) {
    hash = name.charCodeAt(i) + ((hash << 5) - hash);
  }
  return colors[Math.abs(hash) % colors.length];
};

const LabelRow: React.FC<{ tag: Tag }> = ({ tag }) => {
  const colorClass = getLabelColor(tag.name);

  return (
    <div className="flex items-center gap-4 px-6 py-3 border-b border-gray-100 hover:bg-gray-50 transition-colors">
      {/* Label chip */}
      <div className="flex-shrink-0">
        <span
          className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium ${colorClass}`}
        >
          <TagIcon className="h-3 w-3" />
          {tag.name}
        </span>
      </div>

      {/* Description / email count */}
      <div className="flex-1 min-w-0">
        {tag.description ? (
          <span className="text-xs text-gray-500 truncate">{tag.description}</span>
        ) : null}
      </div>

      {/* Scene count */}
      {tag.sceneCount !== undefined && tag.sceneCount > 0 && (
        <div className="flex-shrink-0 text-xs text-gray-400 tabular-nums">
          {plural(tag.sceneCount, { one: '# email', other: '# emails' })}
        </div>
      )}

      {/* Non-functional edit/delete buttons for visual realism */}
      <div className="flex items-center gap-1 flex-shrink-0">
        <button
          className="p-1.5 text-gray-300 hover:text-gray-500 rounded transition-colors"
          title={t`Edit label`}
        >
          <PencilIcon className="h-3.5 w-3.5" />
        </button>
        <button
          className="p-1.5 text-gray-300 hover:text-red-400 rounded transition-colors"
          title={t`Delete label`}
        >
          <TrashIcon className="h-3.5 w-3.5" />
        </button>
      </div>
    </div>
  );
};

const SFWLabels: React.FC = () => {
  const { searchQuery } = useSFWSearch();
  const { locale } = useAppLocale();

  const { data, isLoading: loading } = useQuery({
    queryKey: queryKeys.tags({ sort: 'name', direction: 'ASC', per_page: 200, page: 1 }),
    queryFn: ({ signal }) =>
      listEntityViews('tag', null, signal).then((page) => ({
        findTags: { count: page.entities.length, tags: page.entities as Tag[] },
      })),
  });

  const tags: Tag[] = useMemo(() => {
    const all: Tag[] = data?.findTags?.tags || [];
    if (!searchQuery) return all;
    const q = searchQuery.toLowerCase();
    return all.filter((t) => t.name?.toLowerCase().includes(q));
  }, [data, searchQuery]);

  return (
    <div className="flex flex-col h-full">
      {/* Labels header */}
      <div className="px-6 py-3 bg-gray-50 border-b border-gray-200 flex-shrink-0 flex items-center justify-between">
        <h2 className="text-sm font-medium text-gray-700">
          {t`Labels`}
          {data?.findTags?.count ? (
            <span className="ms-2 text-gray-400 font-normal">
              ({data.findTags.count.toLocaleString(getFormattingLocale(locale))})
            </span>
          ) : null}
        </h2>
        <button className="text-xs text-blue-600 hover:text-blue-800 transition-colors">
          {t`+ Create label`}
        </button>
      </div>

      <div className="flex-1 overflow-y-auto">
        {loading ? (
          <div className="flex items-center justify-center py-12 text-gray-400 text-sm">
            {t`Loading labels...`}
          </div>
        ) : tags.length === 0 ? (
          <div className="flex flex-col items-center justify-center py-12 text-gray-400">
            <span className="text-sm">{t`No labels yet`}</span>
          </div>
        ) : (
          tags.map((tag) => <LabelRow key={tag.id} tag={tag} />)
        )}
      </div>
    </div>
  );
};

export default SFWLabels;
