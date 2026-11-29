// src/components/sfw/SFWCompose.tsx
import React, { useState } from 'react';
import { XMarkIcon, MinusIcon, TrashIcon } from '@heroicons/react/24/outline';

import { t } from '@lingui/core/macro';

interface SFWComposeProps {
  onClose: () => void;
}

const SFWCompose: React.FC<SFWComposeProps> = ({ onClose }) => {
  const [minimized, setMinimized] = useState(false);

  return (
    <div
      className={`fixed bottom-0 end-6 z-50 bg-white rounded-t-lg shadow-2xl border border-gray-300 transition-all ${
        minimized ? 'w-72 h-10' : 'w-[540px] h-[400px]'
      }`}
    >
      {/* Title bar */}
      <div
        className="h-10 bg-gray-800 rounded-t-lg flex items-center justify-between px-3 cursor-pointer"
        onClick={() => minimized && setMinimized(false)}
      >
        <span className="text-white text-sm font-medium">{t`New Message`}</span>
        <div className="flex items-center gap-1">
          <button
            onClick={(e) => {
              e.stopPropagation();
              setMinimized(!minimized);
            }}
            className="p-1 text-gray-400 hover:text-white transition-colors"
          >
            <MinusIcon className="h-4 w-4" />
          </button>
          <button
            onClick={(e) => {
              e.stopPropagation();
              onClose();
            }}
            className="p-1 text-gray-400 hover:text-white transition-colors"
          >
            <XMarkIcon className="h-4 w-4" />
          </button>
        </div>
      </div>

      {!minimized && (
        <div className="flex flex-col h-[calc(100%-40px)]">
          <div className="border-b border-gray-200 px-3 py-2">
            <input
              type="text"
              placeholder={t`Recipients`}
              className="w-full text-sm text-gray-800 placeholder-gray-400 outline-none"
            />
          </div>
          <div className="border-b border-gray-200 px-3 py-2">
            <input
              type="text"
              placeholder={t`Subject`}
              className="w-full text-sm text-gray-800 placeholder-gray-400 outline-none"
            />
          </div>
          <div className="flex-1 px-3 py-2">
            <textarea
              placeholder=""
              className="w-full h-full text-sm text-gray-800 outline-none resize-none"
            />
          </div>
          <div className="border-t border-gray-200 px-3 py-2 flex items-center gap-2">
            <button className="px-5 py-1.5 bg-blue-600 hover:bg-blue-700 text-white text-sm font-medium rounded-md transition-colors">
              {t`Send`}
            </button>
            <button
              onClick={onClose}
              className="p-2 text-gray-500 hover:text-gray-700 transition-colors"
            >
              <TrashIcon className="h-4 w-4" />
            </button>
          </div>
        </div>
      )}
    </div>
  );
};

export default SFWCompose;
