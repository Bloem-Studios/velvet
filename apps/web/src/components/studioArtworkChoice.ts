import type { ArtworkTone } from '../platform/velvet/generated';

/**
 * What a studio shows at a given size. A studio has a wide
 * logo and, optionally, a square mark. A 5:1 wordmark shrunk into a chip is
 * illegible lines, so small squares use the mark or a monogram drawn from
 * the name; large squares use the mark or the logo letterboxed; wide spots
 * keep the logo.
 *
 * | Surface                       | Shows                               |
 * | ----------------------------- | ----------------------------------- |
 * | square, under 64 px           | mark, else monogram                 |
 * | square, 64 px and over        | mark, else letterboxed logo         |
 * | wide (headers, cards)         | logo, else letterboxed mark         |
 *
 * The note's table names under ~48 px and from ~96 px; between them the
 * monogram holds to 64 px, where a letterboxed 5:1 logo is still under
 * 13 px tall, and the letterbox takes over from there.
 */
export const STUDIO_MONOGRAM_BELOW_PX = 64;

/** The studio fields the choice reads: a catalog entity or summary row. */
export interface StudioArtworkSource {
  name: string;
  artworkUrl?: string;
  artworkState?: string;
  artworkTone?: ArtworkTone;
  markUrl?: string;
  markTone?: ArtworkTone;
}

export type StudioArtworkChoice =
  | { kind: 'mark'; url: string; tone?: ArtworkTone }
  | { kind: 'logo'; url: string; tone?: ArtworkTone }
  | { kind: 'monogram'; letters: string }
  | { kind: 'none' };

export type StudioArtworkSurface = 'square' | 'wide';

/** The logo URL when it is ready; a summary row's URL is ready by definition. */
function readyLogo(studio: StudioArtworkSource): string | undefined {
  if (!studio.artworkUrl) return undefined;
  return studio.artworkState === undefined || studio.artworkState === 'ready'
    ? studio.artworkUrl
    : undefined;
}

/**
 * One or two letters from a studio's name: the first letters of its first
 * two words ("Aida Winters" is AW), or of its one word ("Brambles" is B).
 * Digits count as letters; punctuation separates words.
 */
export function studioMonogram(name: string): string {
  const words = name
    .trim()
    .split(/[^\p{L}\p{N}]+/u)
    .filter(Boolean);
  if (words.length === 0) {
    const first = Array.from(name.trim())[0];
    return first ? first.toLocaleUpperCase() : '';
  }
  return words
    .slice(0, 2)
    .map((word) => Array.from(word)[0])
    .join('')
    .toLocaleUpperCase();
}

/** The size table above, as a choice. */
export function chooseStudioArtwork(
  studio: StudioArtworkSource,
  sizePx: number,
  surface: StudioArtworkSurface = 'square'
): StudioArtworkChoice {
  const logo = readyLogo(studio);
  const mark = studio.markUrl
    ? { kind: 'mark' as const, url: studio.markUrl, tone: studio.markTone }
    : undefined;
  if (surface === 'wide') {
    if (logo) return { kind: 'logo', url: logo, tone: studio.artworkTone };
    return mark ?? { kind: 'none' };
  }
  if (mark) return mark;
  if (sizePx >= STUDIO_MONOGRAM_BELOW_PX && logo) {
    return { kind: 'logo', url: logo, tone: studio.artworkTone };
  }
  return { kind: 'monogram', letters: studioMonogram(studio.name) };
}
