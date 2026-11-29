// src/components/sfw/SFWLayout.tsx
import React, { useState, useCallback, useEffect } from 'react';
import { Outlet, useNavigate } from '@tanstack/react-router';
import {
  InboxIcon,
  StarIcon,
  EnvelopeIcon,
  UserGroupIcon,
  Cog6ToothIcon,
} from '@heroicons/react/24/outline';
import SFWSidebar from './SFWSidebar';
import SFWHeader from './SFWHeader';
import SFWCompose from './SFWCompose';
import { SFWSearchContext, setSFWSurfaceMode } from './SFWContext';
import { t } from '@lingui/core/macro';

const SFWLayout: React.FC<{ children?: React.ReactNode }> = ({ children }) => {
  const [searchQuery, setSearchQuery] = useState('');
  const [composeOpen, setComposeOpen] = useState(false);

  // Set surfaceMode to 'sfw' when this layout mounts (ensures consistency when navigating directly to /sfw)
  useEffect(() => {
    setSFWSurfaceMode('sfw');
  }, []);

  // Counts would come from TanStack Query-backed requests in a real implementation.
  // For now, use plausible fake counts for non-mapped folders.
  const inboxCount = 24;
  const starredCount = 7;

  const handleSearchChange = useCallback((query: string) => {
    setSearchQuery(query);
  }, []);

  const handleSearchSubmit = useCallback((query: string) => {
    setSearchQuery(query);
  }, []);

  return (
    <div
      className="flex flex-col bg-white text-gray-800 overflow-hidden"
      style={{ height: '100dvh' }}
    >
      <SFWHeader
        searchQuery={searchQuery}
        onSearchChange={handleSearchChange}
        onSearchSubmit={handleSearchSubmit}
        currentFolder="Inbox"
      />

      <div className="flex flex-1 overflow-hidden">
        {/* Sidebar — hidden on mobile */}
        <div className="hidden md:block">
          <SFWSidebar
            inboxCount={inboxCount}
            starredCount={starredCount}
            onCompose={() => setComposeOpen(true)}
          />
        </div>

        {/* Main content area */}
        <main className="flex-1 overflow-y-auto bg-white">
          <SFWSearchContext.Provider value={{ searchQuery }}>
            {children ?? <Outlet />}
          </SFWSearchContext.Provider>
        </main>
      </div>

      {/* Compose modal */}
      {composeOpen && <SFWCompose onClose={() => setComposeOpen(false)} />}

      {/* Mobile bottom nav — simplified folder tabs */}
      <MobileBottomNav />
    </div>
  );
};

const MobileBottomNav: React.FC = () => {
  const navigate = useNavigate();

  const tabs = [
    { label: t`Inbox`, icon: InboxIcon, route: '/sfw' },
    { label: t`Starred`, icon: StarIcon, route: '/sfw/starred' },
    { label: t`All Mail`, icon: EnvelopeIcon, route: '/sfw/all' },
    { label: t`Contacts`, icon: UserGroupIcon, route: '/sfw/contacts' },
    { label: t`Settings`, icon: Cog6ToothIcon, route: '/sfw/settings' },
  ];

  return (
    <nav
      className="md:hidden flex items-center justify-around bg-white border-t border-gray-200 py-2"
      style={{ paddingBottom: 'calc(env(safe-area-inset-bottom, 0px) + 8px)' }}
    >
      {tabs.map((tab) => (
        <button
          key={tab.route}
          onClick={() => navigate({ to: tab.route })}
          className="flex flex-col items-center gap-0.5 px-3 py-1 text-gray-500 hover:text-blue-600 transition-colors min-w-[44px] min-h-[44px] justify-center"
        >
          <tab.icon className="h-5 w-5" />
          <span className="text-xs">{tab.label}</span>
        </button>
      ))}
    </nav>
  );
};

export default SFWLayout;
