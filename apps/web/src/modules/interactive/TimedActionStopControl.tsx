import React from 'react';
import { t } from '@lingui/core/macro';

import type { TimedActionPlaybackState } from './useTimedActionPlugin';

interface TimedActionStopControlProps {
  interactive: TimedActionPlaybackState;
}

// Connect happens only from this tap; Stop is always shown while a driver is chosen.
const TimedActionStopControl: React.FC<TimedActionStopControlProps> = ({ interactive }) => {
  if (!interactive.available || !interactive.plugin) return null;
  const { status, plugin, variants } = interactive;
  const connected = status === 'active' || status === 'held';
  return (
    <div className="absolute end-3 top-3 z-30 flex max-w-[calc(100%-1.5rem)] flex-col items-end gap-2">
      <div className="flex flex-wrap justify-end gap-2">
        {!connected && interactive.canConnect ? (
          <button
            type="button"
            onClick={interactive.connect}
            disabled={status === 'connecting'}
            title={plugin.notice?.()}
            className="min-h-11 rounded-md border border-noir-500 bg-noir-950/95 px-4 text-sm font-semibold text-pearl-100 shadow-md hover:bg-noir-800 focus:outline-none focus:ring-2 focus:ring-pearl-300 disabled:opacity-60"
          >
            {status === 'connecting' ? t`Connecting…` : t`Connect interactive output`}
          </button>
        ) : null}
        <button
          type="button"
          onClick={interactive.stop}
          className="min-h-11 rounded-md border border-crimson-500 bg-noir-950/95 px-4 text-sm font-semibold text-crimson-200 shadow-md hover:bg-crimson-950 focus:outline-none focus:ring-2 focus:ring-crimson-300"
        >
          {t`Stop interactive output`}
        </button>
      </div>
      {connected
        ? variants.map((choice) => (
            <label
              key={choice.axis}
              className="flex items-center gap-2 rounded-md bg-noir-950/95 px-3 py-1 text-xs text-pearl-300"
            >
              {t`Script`}
              <select
                value={choice.selected}
                onChange={(event) => interactive.chooseVariant(choice.axis, event.target.value)}
                className="min-h-9 rounded border border-noir-600 bg-noir-900 px-2 text-xs text-pearl-100"
              >
                {choice.options.map((option) => (
                  <option key={option.key} value={option.key}>
                    {option.label || t`Default`}
                  </option>
                ))}
              </select>
            </label>
          ))
        : null}
      {status === 'held' ? (
        <p role="status" className="rounded-md bg-noir-950/95 px-3 py-1 text-xs text-pearl-200">
          {t`Interactive paused at this speed`}
        </p>
      ) : null}
      {status === 'error' ? (
        <p role="alert" className="rounded-md bg-noir-950/95 px-3 py-1 text-xs text-crimson-200">
          {t`Interactive output stopped. Check the device, then connect again.`}
        </p>
      ) : null}
      {!connected && interactive.canConnect && plugin.notice ? (
        <p className="max-w-xs rounded-md bg-noir-950/95 px-3 py-1 text-xs text-pearl-400">
          {plugin.notice()}
        </p>
      ) : null}
    </div>
  );
};

export default TimedActionStopControl;
