import { i18n } from '@lingui/core';

// Keep the catalog and document language as tlh, with predictable English Intl formatting.
export const getFormattingLocale = (locale: string = i18n.locale): string =>
  locale === 'tlh' ? 'en' : locale || 'en';
