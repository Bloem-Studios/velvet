import React, { createContext, useCallback, useContext, useMemo, useRef, useState } from 'react';
import { i18n } from '@lingui/core';
import { I18nProvider } from '@lingui/react';
import {
  APP_LOCALE_LABELS,
  APP_LOCALES,
  DEFAULT_APP_LOCALE,
  dynamicActivate,
  resolveInitialLocale,
  type AppLocale,
} from './runtime';

interface AppLocaleContextValue {
  locale: AppLocale;
  availableLocales: readonly AppLocale[];
  labels: Record<AppLocale, string>;
  isSwitchingLocale: boolean;
  setLocale: (locale: AppLocale) => Promise<void>;
}

const AppLocaleContext = createContext<AppLocaleContextValue | undefined>(undefined);

const resolveCurrentLocale = (): AppLocale => {
  if (typeof i18n.locale === 'string' && (APP_LOCALES as readonly string[]).includes(i18n.locale)) {
    return i18n.locale as AppLocale;
  }

  return resolveInitialLocale();
};

export const LinguiAppProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const [locale, setLocaleState] = useState<AppLocale>(resolveCurrentLocale);
  const [isSwitchingLocale, setIsSwitchingLocale] = useState(false);
  const switchGeneration = useRef(0);
  const switching = useRef(false);

  const setLocale = useCallback(
    async (nextLocale: AppLocale) => {
      if (nextLocale === locale && !switching.current) return;

      const generation = ++switchGeneration.current;
      switching.current = true;
      setIsSwitchingLocale(true);
      try {
        await dynamicActivate(nextLocale);
        if (generation === switchGeneration.current) setLocaleState(nextLocale);
      } finally {
        if (generation === switchGeneration.current) {
          switching.current = false;
          setIsSwitchingLocale(false);
        }
      }
    },
    [locale]
  );

  const contextValue = useMemo<AppLocaleContextValue>(
    () => ({
      locale: locale || DEFAULT_APP_LOCALE,
      availableLocales: APP_LOCALES,
      labels: APP_LOCALE_LABELS,
      isSwitchingLocale,
      setLocale,
    }),
    [isSwitchingLocale, locale, setLocale]
  );

  return (
    <I18nProvider i18n={i18n}>
      <AppLocaleContext.Provider value={contextValue}>{children}</AppLocaleContext.Provider>
    </I18nProvider>
  );
};

// eslint-disable-next-line react-refresh/only-export-components
export const useAppLocale = (): AppLocaleContextValue => {
  const context = useContext(AppLocaleContext);
  if (!context) {
    return {
      locale: resolveCurrentLocale(),
      availableLocales: APP_LOCALES,
      labels: APP_LOCALE_LABELS,
      isSwitchingLocale: false,
      setLocale: async (nextLocale: AppLocale) => {
        await dynamicActivate(nextLocale);
      },
    };
  }

  return context;
};
