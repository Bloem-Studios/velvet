import type { ArtworkTone } from '../platform/velvet/generated';
import PolicyImage from './PolicyImage';

interface StudioLogoProps {
  src: string;
  /** How the logo's visible pixels read; absent for opaque or unmeasured images. */
  tone?: ArtworkTone;
  allowed?: boolean;
  alt: string;
  loading?: 'lazy' | 'eager';
  /** Classes for a logo shown as it is: every tone but dark. */
  className: string;
}

/**
 * A studio logo on the dark theme. Server-measured dark logos (dark
 * lettering on transparency, drawn for light pages) sit on a small warm
 * plate that hugs the logo, so they stay readable; every other logo is shown
 * exactly as before. The plate is the image's own padded background, so it
 * keeps the logo's shape and never fills the letterbox around it.
 */
export default function StudioLogo({
  src,
  tone,
  allowed,
  alt,
  loading,
  className,
}: StudioLogoProps) {
  if (tone !== 'dark') {
    return (
      <PolicyImage src={src} allowed={allowed} alt={alt} loading={loading} className={className} />
    );
  }
  return (
    <PolicyImage
      src={src}
      allowed={allowed}
      alt={alt}
      loading={loading}
      data-logo-backdrop="dark"
      className="max-h-full max-w-full rounded-md bg-pearl-200/90 object-contain px-3 py-2 shadow-[0_1px_2px_rgba(0,0,0,0.45)]"
    />
  );
}
