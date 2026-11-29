import { i18n } from '@lingui/core';

import { getFormattingLocale } from './formattingLocale';

const ALL_APP_LOCALES = [
  'en',
  'en-GB',
  'es',
  'fr',
  'de',
  'ja',
  'ru',
  'fa',
  'it',
  'pt',
  'he',
  'ar',
  'tlh',
] as const;
export type AppLocale = (typeof ALL_APP_LOCALES)[number];

// The build injects this marker ahead of the entry script once Klingon is complete.
const klingonAvailable =
  typeof document !== 'undefined' && document.querySelector('meta[name="velvet-klingon-complete"]');
export const APP_LOCALES: readonly AppLocale[] = ALL_APP_LOCALES.filter(
  (locale) => locale !== 'tlh' || klingonAvailable
);

export const APP_LOCALE_LABELS: Record<AppLocale, string> = {
  en: 'English',
  'en-GB': 'English (UK)',
  es: 'Español',
  fr: 'Français',
  de: 'Deutsch',
  ja: '日本語',
  ru: 'Русский',
  fa: 'فارسی',
  it: 'Italiano',
  pt: 'Português',
  ar: 'العربية',
  he: 'עברית',
  tlh: 'tlhIngan Hol (Klingon)',
};

export const DEFAULT_APP_LOCALE: AppLocale = 'en';
const APP_LOCALE_STORAGE_KEY = 'app_locale';
type LinguiMessages = Parameters<typeof i18n.load>[1];

const normalizeLocale = (value: string | null): AppLocale | undefined => {
  const normalized = value?.toLowerCase();
  if (!normalized) return undefined;
  if (/^en-(?:[a-z]{4}-)?(?:gb|au|nz)(?:-|$)/.test(normalized)) return 'en-GB';
  const language = normalized.split('-')[0];
  // Legacy browser language tag for Hebrew.
  return language === 'iw' ? 'he' : APP_LOCALES.find((locale) => locale === language);
};

export const resolveInitialLocale = (): AppLocale => {
  if (typeof window === 'undefined') {
    return DEFAULT_APP_LOCALE;
  }

  try {
    const stored = normalizeLocale(window.localStorage.getItem(APP_LOCALE_STORAGE_KEY));
    if (stored) {
      return stored;
    }
  } catch {
    // Ignore storage failures; we'll fall back to browser locale.
  }

  return normalizeLocale(window.navigator.language) ?? DEFAULT_APP_LOCALE;
};

const persistLocale = (locale: AppLocale): void => {
  if (typeof window === 'undefined') {
    return;
  }

  try {
    window.localStorage.setItem(APP_LOCALE_STORAGE_KEY, locale);
  } catch {
    // Ignore storage failures; translations can still run for this session.
  }
};

const loadLocaleMessages = async (locale: AppLocale): Promise<LinguiMessages> => {
  const { messages } = await import(`../locales/${locale}/messages.po`);
  return messages as LinguiMessages;
};

// Each request takes a generation; only the most recent request may activate its catalog.
let activationGeneration = 0;

const activateLocale = async (locale: AppLocale, persist: boolean): Promise<void> => {
  const generation = ++activationGeneration;
  const [localeMessages, fallbackMessages] = await Promise.all([
    loadLocaleMessages(locale),
    locale === DEFAULT_APP_LOCALE ? null : loadLocaleMessages(DEFAULT_APP_LOCALE),
  ]);
  if (generation !== activationGeneration) return;

  const messages = fallbackMessages ? { ...fallbackMessages, ...localeMessages } : localeMessages;

  if (persist) persistLocale(locale);
  if (typeof document !== 'undefined') {
    document.documentElement.lang = locale;
    document.documentElement.dir =
      locale === 'ar' || locale === 'fa' || locale === 'he' ? 'rtl' : 'ltr';
  }
  i18n.loadAndActivate({ locale, locales: [getFormattingLocale(locale)], messages });
};

export const dynamicActivate = (locale: AppLocale): Promise<void> => {
  if (!APP_LOCALES.includes(locale)) {
    return Promise.reject(new Error(`Unavailable app locale: ${locale}`));
  }
  return activateLocale(locale, true);
};

export const activateInitialLocale = async (): Promise<AppLocale> => {
  const initialLocale = resolveInitialLocale();
  await activateLocale(initialLocale, false);
  return initialLocale;
};
