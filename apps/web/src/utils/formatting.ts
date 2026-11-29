import { getFormattingLocale } from '../i18n/formattingLocale';

// Dates follow the app's chosen language (the active Lingui locale), not the browser's.
export const formatShortDate = (
  value: string | number | Date,
  locale?: string,
  options: Intl.DateTimeFormatOptions = { month: 'short', day: 'numeric', year: 'numeric' }
): string =>
  new Intl.DateTimeFormat(getFormattingLocale(locale), { timeZone: 'UTC', ...options }).format(
    new Date(value)
  );
