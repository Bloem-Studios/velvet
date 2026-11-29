import { defineConfig } from '@hey-api/openapi-ts';

export default defineConfig({
  input: '../../api/openapi.yaml',
  output: {
    path: 'src/generated',
  },
  plugins: ['@hey-api/typescript', '@hey-api/client-fetch', '@hey-api/sdk'],
});
