import React, { useState, useRef, useEffect } from 'react';
import { useHaptics } from '../../../app/context/HapticProvider';

/** Small vibration/signal SVG icon — three curved arcs. */
import { t } from '@lingui/core/macro';
const VibrationIcon: React.FC<{ className?: string }> = ({ className }) => (
  <svg
    viewBox="0 0 20 20"
    fill="none"
    xmlns="http://www.w3.org/2000/svg"
    className={className}
    aria-hidden="true"
  >
    {/* Center dot */}
    <circle cx="10" cy="10" r="1.5" fill="currentColor" />
    {/* Inner arc */}
    <path
      d="M7 7.5a3.5 3.5 0 0 0 0 5"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />

    <path
      d="M13 7.5a3.5 3.5 0 0 1 0 5"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />

    {/* Outer arc */}
    <path d="M4.5 5a7 7 0 0 0 0 10" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    <path
      d="M15.5 5a7 7 0 0 1 0 10"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
  </svg>
);

const HapticPlayerStatus: React.FC = () => {
  const { state, disconnectAll } = useHaptics();
  const [popoverOpen, setPopoverOpen] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);

  const isConnected = state.handy.connected || state.lovense.connected;
  const isSyncing = state.syncing && state.funscriptLoaded;

  // Close popover on outside click
  useEffect(() => {
    if (!popoverOpen) return;
    const handleClickOutside = (e: MouseEvent) => {
      if (containerRef.current && !containerRef.current.contains(e.target as Node)) {
        setPopoverOpen(false);
      }
    };
    document.addEventListener('mousedown', handleClickOutside);
    return () => document.removeEventListener('mousedown', handleClickOutside);
  }, [popoverOpen]);

  // Render nothing when no device is connected
  if (!isConnected) return null;

  // Build device name list for the popover
  const deviceNames: string[] = [];
  if (state.handy.connected) {
    const model = state.handy.deviceInfo?.hardwareModel;
    deviceNames.push(model ? `Handy (${model})` : 'Handy');
  }
  if (state.lovense.connected) {
    if (state.lovense.toys.length > 0) {
      state.lovense.toys.forEach((t) => deviceNames.push(t.name));
    } else {
      deviceNames.push('Lovense');
    }
  }

  return (
    <div ref={containerRef} className="relative flex items-center">
      <button
        onClick={() => setPopoverOpen((prev) => !prev)}
        className={`flex items-center justify-center transition-colors ${
          isSyncing
            ? 'text-crimson-400 hover:text-crimson-300'
            : 'text-pearl-500 hover:text-pearl-300'
        }`}
        style={{ width: 20, height: 20 }}
        aria-label={isSyncing ? 'Haptic sync active' : 'Haptic device connected'}
        aria-haspopup="true"
        aria-expanded={popoverOpen}
      >
        <VibrationIcon className="w-5 h-5" />
      </button>

      {popoverOpen && (
        <div
          className="absolute bottom-full mb-2 end-0 bg-noir-800 border border-noir-700 rounded-lg p-3 shadow-lg z-50 min-w-[160px]"
          role="dialog"
          aria-label={t`Haptic devices`}
        >
          <p className="text-xs text-pearl-400 mb-2 font-medium">
            {isSyncing ? 'Syncing' : 'Connected'}
          </p>
          <ul className="space-y-1 mb-3">
            {deviceNames.map((name) => (
              <li key={name} className="flex items-center gap-1.5">
                <span className="inline-block h-1.5 w-1.5 rounded-full bg-green-400 flex-shrink-0" />
                <span className="text-xs text-pearl-200">{name}</span>
              </li>
            ))}
          </ul>
          <button
            onClick={() => {
              disconnectAll();
              setPopoverOpen(false);
            }}
            className="w-full text-xs text-pearl-400 hover:text-pearl-200 bg-noir-700 hover:bg-noir-600 rounded px-2 py-1.5 transition-colors"
          >
            {t`Disconnect`}
          </button>
        </div>
      )}
    </div>
  );
};

export default HapticPlayerStatus;
