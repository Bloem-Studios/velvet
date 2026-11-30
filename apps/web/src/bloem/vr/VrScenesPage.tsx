import React, { useMemo, useState } from 'react';
import { t } from '@lingui/core/macro';

import CanonicalScenes from '../../app/pages/CanonicalScenes';
import { VR_FORMATS, sceneHasVrFormat, type VrFormat } from './vrFormat';
import { VrScenesViewContext, type VrSceneFilter, type VrScenesView } from './vrSceneFilter';

// Bloem: /scenes in a VR library is upstream's Scenes page with a row of format chips above it:
// All, 180°, 360°, Fisheye. Core has no projection filter, so a chip narrows what the page has
// loaded (CanonicalScenes keeps the scenes VrSceneFilterContext accepts); the server is asked the
// same thing whichever chip is on, and "Load more" still reads the next page. A scene with
// several projections shows under each of them. The choice lasts while the page is open. The
// page heading is the library's name (upstream's "Scenes" until the name is known).

const formatName = (format: VrFormat): string => (format === 'fisheye' ? t`Fisheye` : `${format}°`);

const chipClass = (pressed: boolean): string =>
  `inline-flex min-h-11 items-center rounded-full border px-4 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 ${
    pressed
      ? 'border-crimson-500 bg-crimson-600/20 text-pearl-50'
      : 'border-noir-600 bg-noir-850 text-pearl-300 hover:bg-noir-800'
  }`;

const VrScenesPage: React.FC<{ libraryName?: string }> = ({ libraryName }) => {
  const [format, setFormat] = useState<VrFormat | 'all'>('all');
  const filter = useMemo<VrSceneFilter | undefined>(
    () => (format === 'all' ? undefined : (scene) => sceneHasVrFormat(scene, format)),
    [format]
  );
  const view = useMemo<VrScenesView>(
    () => ({ filter, title: libraryName || undefined }),
    [filter, libraryName]
  );
  const choices: Array<{ value: VrFormat | 'all'; label: string }> = [
    { value: 'all', label: t`All` },
    ...VR_FORMATS.map((value) => ({ value, label: formatName(value) })),
  ];
  return (
    <>
      <div className="mx-auto max-w-7xl px-4 pt-6 sm:px-6 lg:px-8">
        <div role="group" aria-label={t`VR format`} className="flex flex-wrap gap-2">
          {choices.map(({ value, label }) => (
            <button
              key={value}
              type="button"
              aria-pressed={format === value}
              onClick={() => setFormat(value)}
              className={chipClass(format === value)}
            >
              {label}
            </button>
          ))}
        </div>
      </div>
      <VrScenesViewContext.Provider value={view}>
        <CanonicalScenes />
      </VrScenesViewContext.Provider>
    </>
  );
};

export default VrScenesPage;
