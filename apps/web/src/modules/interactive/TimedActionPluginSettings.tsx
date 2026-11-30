import React, { useState } from 'react';
import { t } from '@lingui/core/macro';

import { useClientPolicy } from '../../app/context/ClientPolicyProvider';
import {
  LATENCY_LIMIT_MS,
  readDeviceTuning,
  readDriverSettings,
  writeDeviceTuning,
  writeDriverSettings,
  type TimedActionDeviceTuning,
} from './deviceSettings';
import {
  listTimedActionPlugins,
  TIMED_ACTION_PLUGIN_STORAGE_KEY,
  type TimedActionPluginDescriptor,
} from './timedActionPlugin';
import './drivers';

const inputClass =
  'min-h-11 w-full rounded-md border border-noir-600 bg-noir-950 px-3 text-sm text-pearl-100';

const optionalNumber = (value: string): number | undefined => {
  const parsed = Number(value);
  return value.trim() === '' || !Number.isFinite(parsed) ? undefined : parsed;
};

const DriverFields: React.FC<{ plugin: TimedActionPluginDescriptor }> = ({ plugin }) => {
  const [settings, setSettings] = useState(() => readDriverSettings(plugin));
  const [tuning, setTuning] = useState(() => readDeviceTuning(plugin.id));
  const updateSetting = (key: string, value: string) => {
    const next = { ...settings, [key]: value };
    if (writeDriverSettings(plugin.id, next)) setSettings(next);
  };
  const updateTuning = (patch: Partial<TimedActionDeviceTuning>) => {
    const next = { ...tuning, ...patch };
    if (writeDeviceTuning(plugin.id, next)) setTuning(readDeviceTuning(plugin.id));
  };
  return (
    <div className="space-y-3">
      {plugin.notice ? (
        <p className="rounded-md border border-noir-600 p-3 text-xs text-pearl-300">
          {plugin.notice()}
        </p>
      ) : null}
      {(plugin.settings ?? []).map((field) => {
        const id = `interactive-${plugin.id}-${field.key}`;
        return (
          <div key={field.key} className="space-y-1">
            <label className="block text-xs text-pearl-400" htmlFor={id}>
              {field.label()}
            </label>
            {field.kind === 'select' ? (
              <select
                id={id}
                value={settings[field.key] ?? field.options?.[0]?.value ?? ''}
                onChange={(event) => updateSetting(field.key, event.target.value)}
                className={inputClass}
              >
                {(field.options ?? []).map((option) => (
                  <option key={option.value} value={option.value}>
                    {option.label()}
                  </option>
                ))}
              </select>
            ) : (
              <input
                id={id}
                type={field.kind === 'secret' ? 'password' : 'text'}
                autoComplete="off"
                spellCheck={false}
                placeholder={field.placeholder}
                value={settings[field.key] ?? ''}
                onChange={(event) => updateSetting(field.key, event.target.value)}
                className={inputClass}
              />
            )}
            {field.help ? <p className="text-xs text-pearl-500">{field.help()}</p> : null}
          </div>
        );
      })}
      <div className="space-y-1">
        <label
          className="block text-xs text-pearl-400"
          htmlFor={`interactive-${plugin.id}-latency`}
        >
          {t`Latency offset (ms)`}
        </label>
        <input
          id={`interactive-${plugin.id}-latency`}
          type="number"
          step={10}
          min={-LATENCY_LIMIT_MS}
          max={LATENCY_LIMIT_MS}
          value={tuning.latencyMs}
          onChange={(event) => updateTuning({ latencyMs: Number(event.target.value) || 0 })}
          className={inputClass}
        />
        <p className="text-xs text-pearl-500">
          {t`Positive values send motion earlier. Saved on this device only.`}
        </p>
      </div>
      <fieldset className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <legend className="mb-1 text-xs text-pearl-400">
          {t`Limits (these can only narrow what the device allows)`}
        </legend>
        {(
          [
            ['minimumPosition', t`Lowest position`],
            ['maximumPosition', t`Highest position`],
            ['maximumSpeed', t`Top speed`],
          ] as const
        ).map(([key, label]) => (
          <label key={key} className="block space-y-1 text-xs text-pearl-400">
            <span>{label}</span>
            <input
              type="number"
              min={key === 'maximumSpeed' ? 1 : 0}
              max={key === 'maximumSpeed' ? 1000 : 100}
              value={tuning[key] ?? ''}
              onChange={(event) => updateTuning({ [key]: optionalNumber(event.target.value) })}
              className={inputClass}
            />
          </label>
        ))}
      </fieldset>
    </div>
  );
};

const TimedActionPluginSettings: React.FC = () => {
  const policy = useClientPolicy();
  const [selected, setSelected] = useState(() => {
    try {
      return window.localStorage.getItem(TIMED_ACTION_PLUGIN_STORAGE_KEY) ?? '';
    } catch {
      return '';
    }
  });

  if (!policy.interactiveDevicesAllowed) return null;

  const update = (value: string) => {
    try {
      if (value) window.localStorage.setItem(TIMED_ACTION_PLUGIN_STORAGE_KEY, value);
      else window.localStorage.removeItem(TIMED_ACTION_PLUGIN_STORAGE_KEY);
      setSelected(value);
    } catch {
      // The current value remains visible when browser storage is unavailable.
    }
  };
  const plugins = listTimedActionPlugins();
  const plugin = plugins.find((item) => item.id === selected);

  return (
    <section className="space-y-2">
      <h3 className="px-1 text-sm font-medium text-pearl-300">{t`Interactive playback`}</h3>
      <div className="space-y-3 rounded-lg border border-noir-700 bg-noir-850 p-4">
        <p className="text-sm text-pearl-200">{t`Interactive device`}</p>
        <p className="text-xs text-pearl-500">
          {t`Choose a device here, then use Connect in the player. Nothing connects until you tap Connect.`}
        </p>
        <label className="block text-xs text-pearl-400" htmlFor="interactive-plugin">
          {t`Driver`}
        </label>
        <select
          id="interactive-plugin"
          value={selected}
          onChange={(event) => update(event.target.value)}
          className={inputClass}
        >
          <option value="">{t`Disabled`}</option>
          {plugins.map((item) => (
            <option key={item.id} value={item.id}>
              {item.name}
            </option>
          ))}
        </select>
        {plugin ? <DriverFields key={plugin.id} plugin={plugin} /> : null}
      </div>
    </section>
  );
};

export default TimedActionPluginSettings;
