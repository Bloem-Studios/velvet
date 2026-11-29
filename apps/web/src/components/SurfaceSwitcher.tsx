import React, { useState, useRef, useEffect } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { useSurface } from '../app/context/SurfaceProvider';
import { ComputerDesktopIcon, TvIcon, ShieldCheckIcon } from '@heroicons/react/24/outline';

import { t } from '@lingui/core/macro';

const surfaces = [
  {
    value: 'desktop' as const,
    label: t`Standard`,
    description: t`Desktop & mobile browser`,
    route: '/',
    Icon: ComputerDesktopIcon,
  },
  {
    value: 'sfw' as const,
    label: t`SFW Mode`,
    description: t`Disguised as email client`,
    route: '/sfw',
    Icon: ShieldCheckIcon,
  },
];

const SurfaceSwitcher: React.FC = () => {
  const { surfaceMode, setSurfaceMode } = useSurface();
  const navigate = useNavigate();
  const [isOpen, setIsOpen] = useState(false);
  const dropdownRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const handleClickOutside = (e: MouseEvent) => {
      if (dropdownRef.current && !dropdownRef.current.contains(e.target as Node)) {
        setIsOpen(false);
      }
    };
    document.addEventListener('mousedown', handleClickOutside);
    return () => document.removeEventListener('mousedown', handleClickOutside);
  }, []);

  // Hidden in SFW mode
  if (surfaceMode === 'sfw') return null;

  const handleSelect = (surface: (typeof surfaces)[number]) => {
    if (!surface.route) return;
    setSurfaceMode(surface.value);
    setIsOpen(false);
    if (surface.route !== window.location.pathname) {
      navigate({ to: surface.route });
    }
  };

  return (
    <div className="relative" ref={dropdownRef}>
      <button
        onClick={() => setIsOpen(!isOpen)}
        className="flex items-center gap-1.5 px-2.5 py-1.5 min-h-[44px] rounded-md border border-crimson-700/40 bg-crimson-600/85 text-[11px] font-semibold text-pearl-50 transition-all duration-150 hover:bg-crimson-500"
        aria-label={t`Switch viewing experience`}
      >
        <TvIcon className="h-3.5 w-3.5 flex-shrink-0" />
        <span className="hidden sm:inline">{t`Viewers`}</span>
      </button>

      {isOpen && (
        <div className="absolute top-full end-0 mt-1.5 bg-noir-800 border border-noir-700 rounded-lg shadow-dropdown z-50 w-[220px] py-1 animate-fade-in">
          {surfaces.map((surface) => (
            <button
              key={surface.value}
              onClick={() => handleSelect(surface)}
              className={`w-full flex items-center gap-2.5 px-3 py-2.5 min-h-[44px] text-[13px] transition-all duration-150 ${
                surfaceMode === surface.value
                  ? 'bg-noir-700 text-pearl-50'
                  : 'text-pearl-400 hover:text-pearl-100 hover:bg-noir-700/50'
              }`}
            >
              <surface.Icon className="h-4 w-4 flex-shrink-0 mt-0.5" />
              <div className="flex-1 min-w-0">
                <div className="font-medium">{surface.label}</div>
                <div className="text-[10px] text-pearl-500 leading-tight">
                  {surface.description}
                </div>
              </div>
            </button>
          ))}
        </div>
      )}
    </div>
  );
};

export default SurfaceSwitcher;
