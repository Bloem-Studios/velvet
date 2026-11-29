import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';
import babel from '@rolldown/plugin-babel';
import { lingui } from '@lingui/vite-plugin';
import { fileURLToPath, URL } from 'node:url';

// React commit-count ratchet (npm run perf:react). Compares against perf/react-commit-baseline.json.
// PERF_REACT_UPDATE=1 lowers the baseline; add PERF_REACT_ALLOW_REGRESSION=1 to raise it.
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
    include: ['src/perf/**/*.perf.test.tsx'],
    // The DevTools hook must exist before react-dom is first imported.
    setupFiles: ['./src/perf/setupReactPerf.ts', './src/test/setup.ts'],
    fileParallelism: false,
  },
});
