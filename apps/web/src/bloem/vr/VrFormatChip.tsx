import React from 'react';
import { t } from '@lingui/core/macro';

import type { CanonicalSceneListItem } from '../../platform/velvet/canonicalScenesSdk';
import { vrFormatChipText, vrFormatLabel } from './vrFormat';

// Bloem: on a VR scene's card, under upstream's VR angle badge (top end corner), the rest of the
// format: "SBS", "TB", "Fisheye", "Fisheye · SBS". Its title and accessible name are the whole
// format ("180° · SBS"). Nothing for a flat scene or when the badge already says it all.

// Upstream's thumbnail badge look (CanonicalSceneCard's thumbnailBadge).
const badge =
  'inline-flex items-center gap-1 rounded bg-noir-950/85 px-1.5 py-0.5 font-mono text-xs text-pearl-100';

const VrFormatChip: React.FC<{ scene: CanonicalSceneListItem }> = ({ scene }) => {
  if (!scene.isVr) return null;
  const text = vrFormatChipText(scene);
  if (!text) return null;
  const label = vrFormatLabel(scene);
  return (
    <span
      role="img"
      aria-label={t`VR format: ${label}`}
      title={label}
      className={`absolute end-2 top-8 ${badge}`}
    >
      {text}
    </span>
  );
};

export default VrFormatChip;
