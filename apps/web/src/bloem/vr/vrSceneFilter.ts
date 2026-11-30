import { createContext, useContext } from 'react';

import type { CanonicalSceneListItem } from '../../platform/velvet/canonicalScenesSdk';

// Bloem: the VR library's format filter, handed to upstream's Scenes page. VrScenesPage provides
// it; CanonicalScenes keeps only the loaded scenes it accepts. Without a provider (every other
// library, every other page) there is none and the page shows all it loaded.

export type VrSceneFilter = (scene: CanonicalSceneListItem) => boolean;

export const VrSceneFilterContext = createContext<VrSceneFilter | undefined>(undefined);

export const useVrSceneFilter = (): VrSceneFilter | undefined => useContext(VrSceneFilterContext);
