import { assertNoStartupInstaller } from './plugin-startup.mjs';

assertNoStartupInstaller();
await import('../src/server/server.js');
