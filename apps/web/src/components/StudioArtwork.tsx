import PolicyImage from './PolicyImage';
import StudioLogo from './StudioLogo';
import {
  chooseStudioArtwork,
  type StudioArtworkSource,
  type StudioArtworkSurface,
} from './studioArtworkChoice';

interface StudioArtworkProps {
  studio: StudioArtworkSource;
  /** The square's side in CSS pixels; for a wide surface, the box's height. */
  size: number;
  surface?: StudioArtworkSurface;
  allowed?: boolean;
  /** Empty when the studio's name is already next to it. */
  alt?: string;
  loading?: 'lazy' | 'eager';
  className?: string;
}

/**
 * A studio's mark, logo or monogram by chooseStudioArtwork. A square surface
 * is a box of size px; a wide one fills the box the caller sizes. A dark
 * mark sits on the same warm plate as a dark logo; the
 * monogram is drawn on the neutral surface of the theme and never stored.
 */
export default function StudioArtwork({
  studio,
  size,
  surface = 'square',
  allowed,
  alt = '',
  loading,
  className = '',
}: StudioArtworkProps) {
  const choice = chooseStudioArtwork(studio, size, surface);
  const box = surface === 'square' ? { width: size, height: size } : undefined;
  if (choice.kind === 'none') return null;
  if (choice.kind === 'monogram') {
    return (
      <span
        data-studio-artwork="monogram"
        role={alt ? 'img' : undefined}
        aria-label={alt || undefined}
        aria-hidden={alt ? undefined : true}
        style={{ ...box, fontSize: Math.max(9, Math.round(size * 0.4)) }}
        className={`inline-flex shrink-0 select-none items-center justify-center rounded border border-noir-700 bg-noir-800 font-semibold leading-none tracking-tight text-pearl-300 ${className}`}
      >
        {choice.letters}
      </span>
    );
  }
  if (choice.kind === 'logo') {
    // Letterboxed: the whole logo inside the square, its plate hugging it.
    return (
      <span
        data-studio-artwork="logo"
        style={box}
        className={`inline-flex shrink-0 items-center justify-center overflow-hidden ${className}`}
      >
        <StudioLogo
          src={choice.url}
          tone={choice.tone}
          allowed={allowed}
          alt={alt}
          loading={loading}
          className="max-h-full max-w-full object-contain"
        />
      </span>
    );
  }
  const dark = choice.tone === 'dark';
  return (
    <span
      data-studio-artwork="mark"
      style={box}
      className={`inline-flex shrink-0 items-center justify-center overflow-hidden ${className}`}
    >
      <PolicyImage
        src={choice.url}
        allowed={allowed}
        alt={alt}
        loading={loading}
        data-logo-backdrop={dark ? 'dark' : undefined}
        style={dark ? { padding: Math.max(1, Math.round(size * 0.08)) } : undefined}
        className={`max-h-full max-w-full object-contain ${dark ? 'rounded bg-pearl-200/90 shadow-[0_1px_2px_rgba(0,0,0,0.45)]' : ''}`}
      />
    </span>
  );
}
