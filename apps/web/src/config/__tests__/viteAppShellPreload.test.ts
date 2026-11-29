// @vitest-environment node
import { describe, expect, it } from 'vitest';

import { appShellFiles } from '../viteAppShellPreload';

const chunk = (
  fileName: string,
  imports: string[] = [],
  extra: { facadeModuleId?: string; moduleIds?: string[]; isEntry?: boolean } = {}
) => ({
  type: 'chunk' as const,
  fileName,
  imports,
  facadeModuleId: extra.facadeModuleId ?? null,
  moduleIds: extra.moduleIds ?? (extra.facadeModuleId ? [extra.facadeModuleId] : []),
  isEntry: extra.isEntry ?? false,
});

describe('appShellFiles', () => {
  it('lists the App chunk and its static imports, minus what the entry already loads', () => {
    const bundle = {
      'assets/index.js': chunk('assets/index.js', ['assets/vendor-react.js'], {
        facadeModuleId: '/repo/apps/web/index.html',
        isEntry: true,
      }),
      'assets/vendor-react.js': chunk('assets/vendor-react.js'),
      'assets/App.js': chunk(
        'assets/App.js',
        ['assets/vendor-icons.js', 'assets/index.js', 'assets/sdk.js'],
        // Rollup leaves the facade empty when it merges other modules into the dynamic entry.
        { moduleIds: ['/repo/apps/web/src/app/AppProviders.tsx', '/repo/apps/web/src/app/App.tsx'] }
      ),
      'assets/vendor-icons.js': chunk('assets/vendor-icons.js', ['assets/vendor-react.js']),
      'assets/sdk.js': chunk('assets/sdk.js', ['assets/vendor-icons.js']),
      'assets/Route.js': chunk('assets/Route.js', [], {
        facadeModuleId: '/repo/apps/web/src/app/pages/Route.tsx',
      }),
      'assets/index.css': { type: 'asset' as const },
    };

    expect(appShellFiles(bundle, '/')).toEqual([
      '/assets/App.js',
      '/assets/vendor-icons.js',
      '/assets/sdk.js',
    ]);
  });

  it('lists nothing when the bundle has no App chunk', () => {
    expect(
      appShellFiles({ 'assets/index.js': chunk('assets/index.js', [], { isEntry: true }) })
    ).toEqual([]);
  });
});
