import type { CatalogDiscoveryTarget } from '../../platform/velvet/generated';

export const catalogTargetHref = (target: CatalogDiscoveryTarget, libraryId?: string): string => {
  const id = encodeURIComponent(target.entityId);
  const library = libraryId ? `&library=${encodeURIComponent(libraryId)}` : '';
  switch (target.entityKind) {
    case 'scene':
      return `/scene/${id}`;
    case 'performer':
    case 'studio':
    case 'tag':
    case 'group':
    case 'marker':
    case 'file':
    case 'folder':
      return `/search?tab=${target.entityKind}&targetId=${id}${library}`;
    case 'image':
      return `/images?image=${id}${library}`;
    case 'gallery':
      return `/galleries?gallery=${id}${library}`;
  }
};
