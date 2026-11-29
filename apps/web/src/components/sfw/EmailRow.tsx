// src/components/sfw/EmailRow.tsx
import React from 'react';
import { getFormattingLocale } from '../../i18n/formattingLocale';
import { useAppLocale } from '../../i18n/LinguiAppProvider';
import { StarIcon as StarOutline, PaperClipIcon } from '@heroicons/react/24/outline';
import { StarIcon as StarSolid } from '@heroicons/react/24/solid';
import { useNavigate } from '@tanstack/react-router';

export interface EmailRowScene {
  id: string;
  libraryId?: string;
  title: string;
  createdAt: string;
  studio?: { name: string };
  performers?: { name: string }[];
  tags?: { name: string }[];
  artworkUrl?: string;
}

interface EmailRowProps {
  scene: EmailRowScene;
  isRead: boolean; // Based on viewing history
  isStarred: boolean; // Based on favorites
  onToggleStar: (sceneId: string) => void;
  selected?: boolean;
  onSelect?: (sceneId: string) => void;
}

const EmailRow: React.FC<EmailRowProps> = ({
  scene,
  isRead,
  isStarred,
  onToggleStar,
  selected,
  onSelect,
}) => {
  const navigate = useNavigate();
  const { locale } = useAppLocale();

  const formatDate = (dateStr: string): string => {
    const date = new Date(dateStr);
    const now = new Date();
    const diffDays = Math.floor((now.getTime() - date.getTime()) / (1000 * 60 * 60 * 24));
    if (diffDays === 0) {
      return date.toLocaleTimeString(getFormattingLocale(locale), { hour: 'numeric', minute: '2-digit' });
    }
    if (diffDays < 365) {
      return date.toLocaleDateString(getFormattingLocale(locale), { month: 'short', day: 'numeric' });
    }
    return date.toLocaleDateString(getFormattingLocale(locale), { month: 'short', day: 'numeric', year: 'numeric' });
  };

  const performerNames = scene.performers?.map((p) => p.name).join(', ') || '';
  const tagSnippet =
    scene.tags
      ?.slice(0, 3)
      .map((t) => t.name)
      .join(', ') || '';
  const snippet = [performerNames, tagSnippet].filter(Boolean).join(' - ');

  return (
    <div
      className={`flex items-center gap-3 px-4 py-2 border-b border-gray-100 cursor-pointer transition-colors hover:bg-gray-50 ${
        selected ? 'bg-blue-50' : isRead ? 'bg-white' : 'bg-blue-50/30'
      }`}
      onClick={() => navigate({ to: '/sfw/mail/$id', params: { id: scene.id } })}
    >
      {/* Checkbox */}
      <input
        type="checkbox"
        checked={selected || false}
        onChange={(e) => {
          e.stopPropagation();
          onSelect?.(scene.id);
        }}
        className="h-4 w-4 rounded border-gray-300 text-blue-600 flex-shrink-0"
      />

      {/* Star */}
      <button
        onClick={(e) => {
          e.stopPropagation();
          onToggleStar(scene.id);
        }}
        className="p-1 flex-shrink-0 min-h-[44px] min-w-[44px] flex items-center justify-center"
        aria-label={isStarred ? 'Unstar' : 'Star'}
      >
        {isStarred ? (
          <StarSolid className="h-4 w-4 text-yellow-400" />
        ) : (
          <StarOutline className="h-4 w-4 text-gray-400 hover:text-yellow-400" />
        )}
      </button>

      {/* Sender (studio) */}
      <span
        className={`w-40 flex-shrink-0 text-sm truncate ${isRead ? 'text-gray-600' : 'text-gray-900 font-semibold'}`}
      >
        {scene.studio?.name || 'Unknown Sender'}
      </span>

      {/* Subject + snippet */}
      <div className="flex-1 flex items-baseline gap-2 min-w-0 overflow-hidden">
        <span
          className={`text-sm truncate flex-shrink-0 max-w-[50%] ${isRead ? 'text-gray-700' : 'text-gray-900 font-semibold'}`}
        >
          {scene.title || '(no subject)'}
        </span>
        {snippet && <span className="text-sm text-gray-400 truncate">{snippet}</span>}
      </div>

      {/* Attachment icon */}
      <PaperClipIcon className="h-4 w-4 text-gray-400 flex-shrink-0" />

      {/* Date */}
      <span
        className={`text-xs flex-shrink-0 tabular-nums ${isRead ? 'text-gray-500' : 'text-gray-900 font-semibold'}`}
      >
        {formatDate(scene.createdAt)}
      </span>
    </div>
  );
};

export default EmailRow;
