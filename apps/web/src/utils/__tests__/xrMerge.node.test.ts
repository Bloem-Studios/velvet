// @vitest-environment node

import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

import { describe, expect, it } from 'vitest';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const repoRoot = path.resolve(__dirname, '../../..');

function readRepoFile(relativePath: string) {
  return fs.readFileSync(path.join(repoRoot, relativePath), 'utf8');
}

describe('xr merge into src invariants', () => {
  it('removes legacy standalone XR preview and browse app routes', () => {
    const appRoutes = readRepoFile('src/platform/router/appRouter.tsx');
    expect(appRoutes).not.toContain('/immersive');
    expect(appRoutes).not.toContain('/xr-preview');
    expect(appRoutes).not.toContain('/vr/browse');
    expect(appRoutes).not.toContain("path: '/hub'");
  });

  it('removes immersive static serving from the server', () => {
    const server = readRepoFile('src/server/server.js');

    expect(server).not.toContain("req.path.startsWith('/immersive')");
    expect(server).not.toContain("app.get('/immersive'");
    expect(server).not.toContain("app.get('/immersive/',");
    expect(server).not.toContain("'/immersive',");
  });

  it('removes immersive-only package scripts', () => {
    const packageJson = readRepoFile('package.json');

    expect(packageJson).not.toContain('build:immersive');
    expect(packageJson).not.toContain('dev:immersive');
    expect(packageJson).not.toContain('build:all');
  });

  it('removes the immersive bind mount from the single compose workflow', () => {
    const composeFile = readRepoFile('docker-compose.yml');

    expect(composeFile).not.toContain('./immersive:/app/immersive');
    expect(composeFile).not.toContain('cd immersive');
  });

  it('removes immersive build steps from the shared Dockerfile', () => {
    const dockerfile = readRepoFile('Dockerfile');

    expect(dockerfile).not.toContain("if [ -d 'immersive' ]");
    expect(dockerfile).not.toContain('cd immersive');
  });

  it('offers no in-browser XR entry link', () => {
    const content = readRepoFile('src/components/SurfaceSwitcher.tsx');

    expect(content).not.toContain('/immersive');
    expect(content).not.toContain('/hub');
  });
});
