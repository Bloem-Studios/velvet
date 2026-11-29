import React, { useState } from 'react';
import { t } from '@lingui/core/macro';

import { listTimedActionPlugins } from './timedActionPlugin';

const TimedActionPluginSettings: React.FC = () => {
  const [selected, setSelected] = useState(() => {
    try {
      return window.localStorage.getItem('velvet.interactive.plugin') ?? '';
    } catch {
      return '';
    }
  });

  const update = (value: string) => {
    try {
      if (value) window.localStorage.setItem('velvet.interactive.plugin', value);
      else window.localStorage.removeItem('velvet.interactive.plugin');
      setSelected(value);
    } catch {
      // The current value remains visible when browser storage is unavailable.
    }
  };

  return (
    <section className="space-y-2">
      <h3 className="px-1 text-sm font-medium text-pearl-300">{t`Interactive playback`}</h3>
      <div className="space-y-3 rounded-lg border border-noir-700 bg-noir-850 p-4">
        <p className="text-sm text-pearl-200">{t`Local interactive driver`}</p>
        <p className="text-xs text-pearl-500">
          {t`Choose a driver here, then use Connect in the player to activate it. Device-specific drivers can be installed separately.`}
        </p>
        <label className="block text-xs text-pearl-400" htmlFor="interactive-plugin">
          {t`Driver`}
        </label>
        <select
          id="interactive-plugin"
          value={selected}
          onChange={(event) => update(event.target.value)}
          className="min-h-11 w-full rounded-md border border-noir-600 bg-noir-950 px-3 text-sm text-pearl-100"
        >
          <option value="">{t`Disabled`}</option>
          {listTimedActionPlugins().map((plugin) => (
            <option key={plugin.id} value={plugin.id}>
              {plugin.name}
            </option>
          ))}
        </select>
      </div>
    </section>
  );
};

export default TimedActionPluginSettings;
