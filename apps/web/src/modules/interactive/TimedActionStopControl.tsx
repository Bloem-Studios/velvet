import React from 'react';
import { t } from '@lingui/core/macro';

import { selectedTimedActionPlugin } from './timedActionPlugin';

const TimedActionStopControl: React.FC = () => {
  if (!selectedTimedActionPlugin()) return null;
  return (
    <div className="absolute end-3 top-3 z-30 flex gap-2">
      <button
        type="button"
        onClick={() => window.dispatchEvent(new CustomEvent('velvet:interactive-connect'))}
        className="min-h-11 rounded-md border border-noir-500 bg-noir-950/95 px-4 text-sm font-semibold text-pearl-100 shadow-md hover:bg-noir-800 focus:outline-none focus:ring-2 focus:ring-pearl-300"
      >
        {t`Connect interactive output`}
      </button>
      <button
        type="button"
        onClick={() => window.dispatchEvent(new CustomEvent('velvet:interactive-emergency-stop'))}
        className="min-h-11 rounded-md border border-crimson-500 bg-noir-950/95 px-4 text-sm font-semibold text-crimson-200 shadow-md hover:bg-crimson-950 focus:outline-none focus:ring-2 focus:ring-crimson-300"
      >
        {t`Stop interactive output`}
      </button>
    </div>
  );
};

export default TimedActionStopControl;
