import React from 'react';

interface IconProps {
  className?: string;
  size?: number;
}

export const AllIcon: React.FC<IconProps> = ({ className, size = 16 }) => (
  <svg width={size} height={size} viewBox="0 0 16 16" fill="none" className={className}>
    {/* Two people silhouette = "all" */}
    <circle cx="6" cy="4.5" r="2.5" fill="currentColor" opacity="0.8" />
    <path d="M1 13.5c0-2.5 2.2-4.5 5-4.5s5 2 5 4.5" fill="currentColor" opacity="0.6" />
    <circle cx="11" cy="4" r="2" fill="currentColor" opacity="0.6" />
    <path d="M9 13c0-1.5.8-2.8 2-3.7 2.2.5 3.8 2 3.8 3.7" fill="currentColor" opacity="0.4" />
  </svg>
);

export const StraightIcon: React.FC<IconProps> = ({ className, size = 16 }) => (
  <svg width={size} height={size} viewBox="0 0 16 16" fill="none" className={className}>
    <circle cx="8" cy="9.5" r="4" stroke="currentColor" strokeWidth="1.5" fill="none" />
    <line
      x1="8"
      y1="5.5"
      x2="8"
      y2="1"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
    <line
      x1="8"
      y1="1"
      x2="10.5"
      y2="3.5"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
    <line
      x1="8"
      y1="1"
      x2="5.5"
      y2="3.5"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
  </svg>
);

export const GayIcon: React.FC<IconProps> = ({ className, size = 16 }) => (
  <svg width={size} height={size} viewBox="0 0 16 16" fill="none" className={className}>
    <rect x="2" y="2" width="12" height="2" rx="0.5" fill="#E40303" />
    <rect x="2" y="4" width="12" height="2" rx="0.5" fill="#FF8C00" />
    <rect x="2" y="6" width="12" height="2" rx="0.5" fill="#FFED00" />
    <rect x="2" y="8" width="12" height="2" rx="0.5" fill="#008026" />
    <rect x="2" y="10" width="12" height="2" rx="0.5" fill="#004DFF" />
    <rect x="2" y="12" width="12" height="2" rx="0.5" fill="#750787" />
  </svg>
);

export const NeutralCategoryIcon: React.FC<IconProps> = ({ className, size = 16 }) => (
  <svg width={size} height={size} viewBox="0 0 16 16" fill="none" className={className}>
    <circle cx="8" cy="8" r="5" stroke="currentColor" strokeWidth="1.5" />
    <circle cx="8" cy="8" r="1.5" fill="currentColor" />
  </svg>
);

export const TransIcon: React.FC<IconProps> = ({ className, size = 16 }) => (
  <svg width={size} height={size} viewBox="0 0 16 16" fill="none" className={className}>
    <circle cx="8" cy="8" r="3.5" stroke="currentColor" strokeWidth="1.5" fill="none" />
    <line
      x1="10.5"
      y1="5.5"
      x2="14"
      y2="2"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
    <line
      x1="12"
      y1="2"
      x2="14"
      y2="2"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
    <line
      x1="14"
      y1="2"
      x2="14"
      y2="4"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
    <line
      x1="8"
      y1="4.5"
      x2="8"
      y2="1"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
    <line
      x1="6.5"
      y1="2.5"
      x2="9.5"
      y2="2.5"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
  </svg>
);
