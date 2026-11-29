// src/components/sfw/SFWSidebar.tsx
import React from 'react';
import { useLocation, useNavigate } from '@tanstack/react-router';
import {
  InboxIcon,
  StarIcon,
  PaperAirplaneIcon,
  DocumentIcon,
  ExclamationTriangleIcon,
  TrashIcon,
  PencilSquareIcon,
  UserGroupIcon,
  BuildingOfficeIcon,
  TagIcon,
  EnvelopeIcon,
  FolderIcon,
} from '@heroicons/react/24/outline';

import { t } from '@lingui/core/macro';

type SfwRoute =
  | '/sfw'
  | '/sfw/starred'
  | '/sfw/all'
  | '/sfw/contacts'
  | '/sfw/senders'
  | '/sfw/labels'
  | '/sfw/folders';

interface SidebarFolder {
  id: string;
  label: string;
  icon: React.ComponentType<{ className?: string }>;
  route: SfwRoute;
  count?: number;
  isFake?: boolean; // Folders that exist only for realism (Sent, Drafts, Spam, Trash)
}

interface SFWSidebarProps {
  inboxCount: number;
  starredCount: number;
  onCompose: () => void;
}

const SFWSidebar: React.FC<SFWSidebarProps> = ({ inboxCount, starredCount, onCompose }) => {
  const location = useLocation();
  const navigate = useNavigate();

  const primaryFolders: SidebarFolder[] = [
    { id: 'inbox', label: t`Inbox`, icon: InboxIcon, route: '/sfw', count: inboxCount },
    {
      id: 'starred',
      label: t`Starred`,
      icon: StarIcon,
      route: '/sfw/starred',
      count: starredCount,
    },
    { id: 'sent', label: t`Sent`, icon: PaperAirplaneIcon, route: '/sfw', count: 0, isFake: true },
    { id: 'drafts', label: t`Drafts`, icon: DocumentIcon, route: '/sfw', count: 3, isFake: true },
    {
      id: 'spam',
      label: t`Spam`,
      icon: ExclamationTriangleIcon,
      route: '/sfw',
      count: 12,
      isFake: true,
    },
    { id: 'trash', label: t`Trash`, icon: TrashIcon, route: '/sfw', count: 0, isFake: true },
  ];

  const browseFolders: SidebarFolder[] = [
    { id: 'all', label: t`All Mail`, icon: EnvelopeIcon, route: '/sfw/all' },
    { id: 'contacts', label: t`Contacts`, icon: UserGroupIcon, route: '/sfw/contacts' },
    { id: 'senders', label: t`Senders`, icon: BuildingOfficeIcon, route: '/sfw/senders' },
    { id: 'labels', label: t`Labels`, icon: TagIcon, route: '/sfw/labels' },
    { id: 'folders', label: t`Folders`, icon: FolderIcon, route: '/sfw/folders' },
  ];

  const isActive = (route: string, id: string) => {
    if (id === 'inbox') return location.pathname === '/sfw';
    return location.pathname === route;
  };

  return (
    <aside className="w-56 flex-shrink-0 bg-gray-50 border-e border-gray-200 flex flex-col h-full">
      {/* Compose button */}
      <div className="p-3">
        <button
          onClick={onCompose}
          className="w-full flex items-center gap-2 px-4 py-2.5 bg-blue-600 hover:bg-blue-700 text-white text-sm font-medium rounded-full shadow-sm transition-colors"
        >
          <PencilSquareIcon className="h-4 w-4" />
          {t`Compose`}
        </button>
      </div>

      {/* Primary folders */}
      <nav className="flex-1 overflow-y-auto px-2">
        <div className="space-y-0.5">
          {primaryFolders.map((folder) => (
            <button
              key={folder.id}
              onClick={() => !folder.isFake && navigate({ to: folder.route })}
              className={`w-full flex items-center gap-3 px-3 py-1.5 text-sm rounded-md transition-colors ${
                isActive(folder.route, folder.id)
                  ? 'bg-blue-100 text-blue-800 font-medium'
                  : 'text-gray-700 hover:bg-gray-100'
              } ${folder.isFake ? 'cursor-default opacity-90' : 'cursor-pointer'}`}
            >
              <folder.icon className="h-4 w-4 flex-shrink-0" />
              <span className="flex-1 text-start">{folder.label}</span>
              {folder.count !== undefined && folder.count > 0 && (
                <span
                  className={`text-xs tabular-nums ${
                    isActive(folder.route, folder.id) ? 'text-blue-700' : 'text-gray-500'
                  }`}
                >
                  {folder.count}
                </span>
              )}
            </button>
          ))}
        </div>

        <div className="h-px bg-gray-200 my-3 mx-2" />

        {/* Browse folders (mapped from real app sections) */}
        <div className="space-y-0.5">
          {browseFolders.map((folder) => (
            <button
              key={folder.id}
              onClick={() => navigate({ to: folder.route })}
              className={`w-full flex items-center gap-3 px-3 py-1.5 text-sm rounded-md transition-colors cursor-pointer ${
                isActive(folder.route, folder.id)
                  ? 'bg-blue-100 text-blue-800 font-medium'
                  : 'text-gray-700 hover:bg-gray-100'
              }`}
            >
              <folder.icon className="h-4 w-4 flex-shrink-0" />
              <span className="flex-1 text-start">{folder.label}</span>
            </button>
          ))}
        </div>
      </nav>

      {/* Storage indicator (fake) */}
      <div className="p-3 border-t border-gray-200">
        <div className="text-xs text-gray-500 mb-1">{t`2.4 GB of 15 GB used`}</div>
        <div className="h-1 bg-gray-200 rounded-full">
          <div className="h-1 bg-blue-500 rounded-full" style={{ width: '16%' }} />
        </div>
      </div>
    </aside>
  );
};

export default SFWSidebar;
