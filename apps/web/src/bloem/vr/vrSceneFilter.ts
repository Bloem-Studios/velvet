import { createContext, useContext } from 'react';

import type { CanonicalSceneListItem } from '../../platform/velvet/canonicalScenesSdk';

// Bloem: what the VR library hands to upstream's Scenes page. VrScenesPage provides it:
// CanonicalScenes keeps only the loaded scenes the format filter accepts and titles the page with
// the library's name. Without a provider (every other library, every other page) there is none,
// so the page shows all it loaded under upstream's "Scenes" heading.

export type VrSceneFilter = (scene: CanonicalSceneListItem) => boolean;

export interface VrScenesView {
  /** The format chip's filter; none while "All" is on. */
  filter?: VrSceneFilter;
  /** The page heading: the VR library's name, when known. */
  title?: string;
}

export const VrScenesViewContext = createContext<VrScenesView | undefined>(undefined);

export const useVrSceneFilter = (): VrSceneFilter | undefined =>
  useContext(VrScenesViewContext)?.filter;

export const useVrSceneTitle = (): string | undefined => useContext(VrScenesViewContext)?.title;
