import { defineConfig } from '@lingui/cli';

export default defineConfig({
  sourceLocale: 'en',
  locales: ['en', 'en-GB', 'es', 'fr', 'de', 'ja', 'ru', 'fa', 'it', 'pt', 'ar', 'he', 'tlh'],
  catalogs: [
    {
      path: '<rootDir>/src/locales/{locale}/messages',
      include: ['src'],
      exclude: ['**/*.test.*', '**/__tests__/**', '**/test/**'],
    },
  ],
});
