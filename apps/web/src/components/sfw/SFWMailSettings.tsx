// src/components/sfw/SFWMailSettings.tsx
import React, { useLayoutEffect, useRef, useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { useVersion } from '../../hooks/useVersion';
import { setSFWSurfaceMode } from './SFWContext';

import { t } from '@lingui/core/macro';

const SFWMailSettings: React.FC = () => {
  const navigate = useNavigate();
  const { versionInfo } = useVersion();
  const [showSurfaceSwitcher, setShowSurfaceSwitcher] = useState(false);
  const switcherRef = useRef<HTMLDialogElement>(null);
  const versionButtonRef = useRef<HTMLButtonElement>(null);

  // A modal dialog takes focus, makes the page inert and closes on Escape. Without showModal()
  // the dialog still opens, as the plain overlay it used to be, and takes focus itself.
  useLayoutEffect(() => {
    const dialog = switcherRef.current;
    if (!showSurfaceSwitcher || !dialog) return;
    if (typeof dialog.showModal === 'function') {
      if (!dialog.open) dialog.showModal();
    } else {
      dialog.setAttribute('open', '');
      dialog.querySelector<HTMLButtonElement>('button')?.focus();
    }
    return () => {
      if (dialog.open && typeof dialog.close === 'function') dialog.close();
    };
  }, [showSurfaceSwitcher]);

  // Close while the dialog is still in the document, then hand focus back to the Version button
  // that opened it.
  const closeSurfaceSwitcher = () => {
    const dialog = switcherRef.current;
    if (dialog?.open && typeof dialog.close === 'function') dialog.close();
    setShowSurfaceSwitcher(false);
    versionButtonRef.current?.focus();
  };

  // 5-tap easter egg state
  const tapCountRef = useRef(0);
  const tapTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const handleVersionTap = () => {
    tapCountRef.current += 1;

    if (tapTimerRef.current) clearTimeout(tapTimerRef.current);

    if (tapCountRef.current >= 5) {
      tapCountRef.current = 0;
      setShowSurfaceSwitcher(true);
      return;
    }

    // Reset count after 3 seconds of no taps
    tapTimerRef.current = setTimeout(() => {
      tapCountRef.current = 0;
    }, 3000);
  };

  const handleSwitchToDesktop = () => {
    setSFWSurfaceMode('desktop');
    setShowSurfaceSwitcher(false);
    navigate({ to: '/' });
  };

  const versionString = versionInfo?.version || '2.4.1';

  return (
    <div className="max-w-2xl mx-auto px-6 py-6">
      <h1 className="text-xl font-medium text-gray-900 mb-6">{t`Mail Settings`}</h1>

      {/* General section */}
      <section className="mb-8">
        <h2 className="text-sm font-semibold text-gray-500 uppercase tracking-wide mb-3">
          {t`General`}
        </h2>
        <div className="bg-white border border-gray-200 rounded-lg divide-y divide-gray-100">
          <div className="flex items-center justify-between px-4 py-3">
            <label className="text-sm text-gray-700">{t`Language`}</label>
            <select className="text-sm text-gray-500 border border-gray-200 rounded px-2 py-1 outline-none focus:border-blue-300">
              <option>{t`English (US)`}</option>
              <option>{t`English (UK)`}</option>
              <option>{t`Français`}</option>
              <option>{t`Deutsch`}</option>
            </select>
          </div>
          <div className="flex items-center justify-between px-4 py-3">
            <label className="text-sm text-gray-700">{t`Display density`}</label>
            <select className="text-sm text-gray-500 border border-gray-200 rounded px-2 py-1 outline-none focus:border-blue-300">
              <option>{t`Default`}</option>
              <option>{t`Comfortable`}</option>
              <option>{t`Compact`}</option>
            </select>
          </div>
          <div className="flex items-center justify-between px-4 py-3">
            <label className="text-sm text-gray-700">{t`Theme`}</label>
            <select className="text-sm text-gray-500 border border-gray-200 rounded px-2 py-1 outline-none focus:border-blue-300">
              <option>{t`Light`}</option>
              <option>{t`Dark`}</option>
              <option>{t`System default`}</option>
            </select>
          </div>
          <div className="flex items-center justify-between px-4 py-3">
            <label className="text-sm text-gray-700">{t`Preview pane`}</label>
            <select className="text-sm text-gray-500 border border-gray-200 rounded px-2 py-1 outline-none focus:border-blue-300">
              <option>{t`Right of inbox`}</option>
              <option>{t`Below inbox`}</option>
              <option>{t`Off`}</option>
            </select>
          </div>
        </div>
      </section>

      {/* Notifications section */}
      <section className="mb-8">
        <h2 className="text-sm font-semibold text-gray-500 uppercase tracking-wide mb-3">
          {t`Notifications`}
        </h2>
        <div className="bg-white border border-gray-200 rounded-lg divide-y divide-gray-100">
          {[
            { label: t`New mail notifications`, defaultOn: true },
            { label: t`Important mail alerts`, defaultOn: true },
            { label: t`Email digests`, defaultOn: false },
          ].map((item) => (
            <div key={item.label} className="flex items-center justify-between px-4 py-3">
              <label className="text-sm text-gray-700">{item.label}</label>
              <button
                className={`relative inline-flex h-5 w-9 items-center rounded-full transition-colors ${
                  item.defaultOn ? 'bg-blue-500' : 'bg-gray-300'
                }`}
                role="switch"
                aria-checked={item.defaultOn}
              >
                <span
                  className={`inline-block h-4 w-4 transform rounded-full bg-white shadow-sm transition-transform ${
                    item.defaultOn ? 'translate-x-4 rtl:-translate-x-4' : 'translate-x-0.5 rtl:-translate-x-0.5'
                  }`}
                />
              </button>
            </div>
          ))}
        </div>
      </section>

      {/* Signature section */}
      <section className="mb-8">
        <h2 className="text-sm font-semibold text-gray-500 uppercase tracking-wide mb-3">
          {t`Signature`}
        </h2>
        <div className="bg-white border border-gray-200 rounded-lg p-4">
          <label className="block text-sm text-gray-700 mb-2">{t`Default signature`}</label>
          <textarea
            className="w-full h-24 text-sm text-gray-700 border border-gray-200 rounded p-2 outline-none focus:border-blue-300 resize-none"
            placeholder={t`Add a signature...`}
            defaultValue="Best regards,"
          />
        </div>
      </section>

      {/* About section — contains the 5-tap exit */}
      <section className="mb-8">
        <h2 className="text-sm font-semibold text-gray-500 uppercase tracking-wide mb-3">
          {t`About`}
        </h2>
        <div className="bg-white border border-gray-200 rounded-lg divide-y divide-gray-100">
          <div className="flex items-center justify-between px-4 py-3">
            <span className="text-sm text-gray-700">{t`Privacy Policy`}</span>
            <span className="text-xs text-blue-500">{t`View`}</span>
          </div>
          <div className="flex items-center justify-between px-4 py-3">
            <span className="text-sm text-gray-700">{t`Terms of Service`}</span>
            <span className="text-xs text-blue-500">{t`View`}</span>
          </div>
          {/* Version — tap 5 times within 3 seconds to reveal the surface switcher */}
          <button
            ref={versionButtonRef}
            type="button"
            className="flex w-full items-center justify-between px-4 py-3 text-start select-none cursor-default focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-blue-500"
            onClick={handleVersionTap}
          >
            <span className="text-sm text-gray-700">{t`Version`}</span>
            <span className="text-xs text-gray-400 tabular-nums">
              {t`Mail v`}
              {versionString}
            </span>
          </button>
        </div>
      </section>

      {/* Hidden surface switcher modal — revealed by 5-tap easter egg */}
      {showSurfaceSwitcher && (
        <dialog
          ref={switcherRef}
          aria-labelledby="sfw-switch-mode-heading"
          onCancel={(event) => {
            event.preventDefault();
            closeSurfaceSwitcher();
          }}
          // Escape here covers the no-showModal() fallback, which has no cancel event.
          onKeyDown={(event) => {
            if (event.key !== 'Escape') return;
            event.preventDefault();
            closeSurfaceSwitcher();
          }}
          className="fixed inset-0 z-50 m-0 h-full max-h-none w-full max-w-none items-center justify-center border-0 bg-black/50 p-0 open:flex"
        >
          <div className="bg-white rounded-xl shadow-2xl p-6 w-80 mx-4">
            <h3
              id="sfw-switch-mode-heading"
              className="text-base font-semibold text-gray-900 mb-4"
            >{t`Switch Mode`}</h3>
            <p className="text-sm text-gray-500 mb-5">{t`Choose a display mode to switch to.`}</p>
            <div className="flex flex-col gap-3">
              <button
                onClick={handleSwitchToDesktop}
                className="w-full py-2.5 px-4 bg-blue-600 hover:bg-blue-700 text-white text-sm font-medium rounded-lg transition-colors"
              >
                {t`Desktop`}
              </button>
              <button
                onClick={closeSurfaceSwitcher}
                className="w-full py-2.5 px-4 text-gray-500 hover:text-gray-700 text-sm transition-colors"
              >
                {t`Cancel`}
              </button>
            </div>
          </div>
        </dialog>
      )}
    </div>
  );
};

export default SFWMailSettings;
