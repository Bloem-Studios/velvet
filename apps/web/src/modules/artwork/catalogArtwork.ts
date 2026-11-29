import type { CatalogGallery, CatalogImage } from '../../platform/velvet/imageGallerySdk';
import type { ImageAsset } from '../../platform/velvet/generated';

export type CatalogArtworkState =
  | 'regenerating'
  | 'original-unavailable'
  | 'failed'
  | 'stale'
  | 'unavailable';

export interface CatalogArtworkPreview {
  url: string;
  state: CatalogArtworkState;
  originalMissing: boolean;
}

export type CatalogArtworkViewer =
  | { kind: 'image'; url: string; cachedThumbnail: boolean }
  | { kind: 'clip'; url: string }
  | null;

export interface CatalogImageArtwork extends CatalogArtworkPreview {
  viewer: CatalogArtworkViewer;
}

const readyUrl = (asset: ImageAsset | undefined): string =>
  asset?.status === 'ready' ? asset.url : '';

const artworkState = (
  status: ImageAsset['status'],
  originalMissing: boolean
): CatalogArtworkState => {
  if (status === 'pending' || status === 'running') return 'regenerating';
  if (originalMissing) return 'original-unavailable';
  if (status === 'failed') return 'failed';
  if (status === 'stale') return 'stale';
  return 'unavailable';
};

/** Viewing never generates an asset. A rebuilding preview may use a cached thumbnail,
 * but must not silently download the original just to fill a browse card. */
export function catalogImageArtwork(
  image: CatalogImage,
  imagesAllowed: boolean
): CatalogImageArtwork {
  const status =
    !image.artwork || image.artwork.status === 'missing'
      ? image.assets.thumbnail.status
      : image.artwork.status;
  const originalMissing = image.assets.original.status === 'missing';
  const state = artworkState(status, originalMissing);
  if (!imagesAllowed) return { url: '', state, originalMissing, viewer: null };

  const thumbnail = readyUrl(image.artwork) || readyUrl(image.assets.thumbnail);
  const original = readyUrl(image.assets.original);
  const clip = readyUrl(image.assets.clip);
  const rebuilding = status === 'pending' || status === 'running';
  return {
    url: thumbnail || (!rebuilding ? original : ''),
    state,
    originalMissing,
    viewer: original
      ? { kind: 'image', url: original, cachedThumbnail: false }
      : clip
        ? { kind: 'clip', url: clip }
        : thumbnail
          ? { kind: 'image', url: thumbnail, cachedThumbnail: true }
          : null,
  };
}

/** Gallery artwork is authoritative; otherwise the selected cover (or first item)
 * follows the same image eligibility and fallback rules as album photos. */
export function catalogGalleryArtwork(
  gallery: CatalogGallery,
  imagesAllowed: boolean
): CatalogArtworkPreview {
  const cover =
    gallery.items.find((item) => item.image.id === gallery.coverImageId)?.image ??
    gallery.items[0]?.image;
  const fallback = cover
    ? catalogImageArtwork(cover, imagesAllowed)
    : {
        url: '',
        state: artworkState(gallery.artwork.status, false),
        originalMissing: false,
      };
  return {
    url: imagesAllowed ? readyUrl(gallery.artwork) || fallback.url : '',
    state: fallback.state,
    originalMissing: fallback.originalMissing,
  };
}
