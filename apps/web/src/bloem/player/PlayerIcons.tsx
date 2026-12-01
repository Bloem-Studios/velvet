import React from 'react';

// Bloem: the player's icons, drawn after Silo's (lucide-style 1.6-2 px strokes). Silo uses lucide-react, which
// the fork cannot add as a dependency, so the few glyphs it needs are inline SVGs.

type IconProps = React.SVGProps<SVGSVGElement>;

const base = {
  fill: 'none',
  stroke: 'currentColor',
  strokeWidth: 1.8,
  strokeLinecap: 'round' as const,
  strokeLinejoin: 'round' as const,
  'aria-hidden': true,
  viewBox: '0 0 24 24',
};

export const PlayGlyph = (props: IconProps) => (
  <svg {...base} {...props} fill="currentColor" stroke="none">
    <path d="M8 5.14v13.72a1 1 0 0 0 1.52.85l11.05-6.86a1 1 0 0 0 0-1.7L9.52 4.29A1 1 0 0 0 8 5.14Z" />
  </svg>
);

export const PauseGlyph = (props: IconProps) => (
  <svg {...base} {...props} fill="currentColor" stroke="none">
    <rect x="6" y="4.5" width="4" height="15" rx="1.2" />
    <rect x="14" y="4.5" width="4" height="15" rx="1.2" />
  </svg>
);

/** A circular arrow with the seconds inside (Silo's RotateCcw/RotateCw with a number). */
export const SkipGlyph = ({
  seconds,
  forward,
  ...props
}: IconProps & { seconds: number; forward?: boolean }) => (
  <svg {...base} {...props} strokeWidth={1.6}>
    {forward ? (
      <>
        <path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8" />
        <path d="M21 3v5h-5" />
      </>
    ) : (
      <>
        <path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" />
        <path d="M3 3v5h5" />
      </>
    )}
    <text
      x="12"
      y="15.4"
      textAnchor="middle"
      fontSize="8.5"
      fontWeight="700"
      fill="currentColor"
      stroke="none"
      fontFamily="ui-sans-serif, system-ui, sans-serif"
    >
      {seconds}
    </text>
  </svg>
);

export const PreviousGlyph = (props: IconProps) => (
  <svg {...base} {...props}>
    <path d="M19 20 9 12l10-8v16Z" fill="currentColor" />
    <path d="M5 19V5" />
  </svg>
);

export const NextGlyph = (props: IconProps) => (
  <svg {...base} {...props}>
    <path d="m5 4 10 8-10 8V4Z" fill="currentColor" />
    <path d="M19 5v14" />
  </svg>
);

export const VolumeGlyph = ({
  level,
  ...props
}: IconProps & { level: 'muted' | 'low' | 'high' }) => (
  <svg {...base} {...props}>
    <path d="M11 4.7a.7.7 0 0 0-1.2-.5L6.4 7.6A1.4 1.4 0 0 1 5.4 8H3a1 1 0 0 0-1 1v6a1 1 0 0 0 1 1h2.4a1.4 1.4 0 0 1 1 .4l3.4 3.4a.7.7 0 0 0 1.2-.5Z" />
    {level === 'muted' ? (
      <>
        <path d="m22 9-6 6" />
        <path d="m16 9 6 6" />
      </>
    ) : (
      <>
        <path d="M16 9a5 5 0 0 1 0 6" />
        {level === 'high' ? <path d="M19.4 5.6a9 9 0 0 1 0 12.8" /> : null}
      </>
    )}
  </svg>
);

export const CaptionsGlyph = (props: IconProps) => (
  <svg {...base} {...props}>
    <rect x="3" y="5" width="18" height="14" rx="2" />
    <path d="M7 15h4M15 15h2M7 11h2M13 11h4" />
  </svg>
);

export const SettingsGlyph = (props: IconProps) => (
  <svg {...base} {...props}>
    <path d="M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2z" />
    <circle cx="12" cy="12" r="3" />
  </svg>
);

export const PipGlyph = (props: IconProps) => (
  <svg {...base} {...props}>
    <path d="M21 9V6a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h4" />
    <rect x="12" y="13" width="10" height="7" rx="2" />
  </svg>
);

export const FullscreenGlyph = ({ active, ...props }: IconProps & { active: boolean }) => (
  <svg {...base} {...props}>
    {active ? (
      <path d="M8 3v3a2 2 0 0 1-2 2H3m18 0h-3a2 2 0 0 1-2-2V3m0 18v-3a2 2 0 0 1 2-2h3M3 16h3a2 2 0 0 1 2 2v3" />
    ) : (
      <path d="M8 3H5a2 2 0 0 0-2 2v3m18 0V5a2 2 0 0 0-2-2h-3m0 18h3a2 2 0 0 0 2-2v-3M3 16v3a2 2 0 0 0 2 2h3" />
    )}
  </svg>
);

export const CheckGlyph = (props: IconProps) => (
  <svg {...base} {...props} strokeWidth={2.4}>
    <path d="M20 6 9 17l-5-5" />
  </svg>
);

export const ChevronGlyph = ({ back, ...props }: IconProps & { back?: boolean }) => (
  <svg {...base} {...props}>
    <path d={back ? 'm15 18-6-6 6-6' : 'm9 18 6-6-6-6'} />
  </svg>
);
