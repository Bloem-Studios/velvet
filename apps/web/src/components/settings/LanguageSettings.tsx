import React from 'react';
import { t } from '@lingui/core/macro';

import { useAppLocale } from '../../i18n/LinguiAppProvider';
import type { AppLocale } from '../../i18n/runtime';
import { SettingsRow } from './SettingsControls';

interface LanguageSettingsProps {
  easterEggsEnabled: boolean;
}

/**
 * The app language, one option per locale in its own language (English, Español, العربية…).
 * Each option carries its `lang`, so assistive tech reads the name in that language and
 * right-to-left names (Arabic, Hebrew, Persian) render in their own direction.
 */
const LanguageSettings: React.FC<LanguageSettingsProps> = ({ easterEggsEnabled }) => {
  const { locale, availableLocales, labels, isSwitchingLocale, setLocale } = useAppLocale();

  return (
    <SettingsRow className="space-y-2">
      <label htmlFor="settings-language-select" className="block text-sm text-pearl-200">
        {t`App language`}
      </label>
      <p id="settings-language-select-help" className="text-xs text-pearl-500">
        {t`Switch app language. Current language persists for your next visit.`}
      </p>
      <select
        id="settings-language-select"
        value={locale}
        disabled={isSwitchingLocale}
        aria-describedby="settings-language-select-help"
        onChange={(event) => {
          void setLocale(event.target.value as AppLocale);
        }}
        className="min-h-[44px] w-full rounded-lg border border-noir-600 bg-noir-900 px-3 text-sm text-pearl-100 focus:border-crimson-500 focus:outline-none disabled:opacity-70 sm:max-w-xs"
      >
        {availableLocales.map((candidateLocale) => (
          <option key={candidateLocale} value={candidateLocale} lang={candidateLocale}>
            {candidateLocale === 'ar' && easterEggsEnabled
              ? `${labels[candidateLocale]} 🏳️‍🌈`
              : labels[candidateLocale]}
          </option>
        ))}
      </select>
    </SettingsRow>
  );
};

export default LanguageSettings;
