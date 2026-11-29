import { configDefaults, defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import babel from '@rolldown/plugin-babel';
import { lingui } from '@lingui/vite-plugin';
import { fileURLToPath, URL } from 'node:url';

export default defineConfig({
  resolve: {
    alias: {
      '@router': fileURLToPath(new URL('./src/platform/router', import.meta.url)),
    },
  },
  plugins: [
    react(),
    // plugin-react 6 no longer runs Babel; the Lingui macro needs it.
    babel({ plugins: ['@lingui/babel-plugin-lingui-macro'] }),
    lingui(),
  ],
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test/setup.ts'],
    // React commit-count benchmarks need their own setup; run them with `npm run perf:react`.
    exclude: [...configDefaults.exclude, 'src/perf/**/*.perf.test.tsx'],
    coverage: {
      provider: 'v8',
      reporter: ['text', 'lcov'],
      include: ['src/utils/**', 'src/hooks/**'],
    },
  },
});
