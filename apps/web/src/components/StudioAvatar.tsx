import PolicyImage from './PolicyImage';
import React, { useState } from 'react';
import { BuildingOfficeIcon } from '@heroicons/react/24/outline';
import { getProxyPath } from '../utils/media';

interface StudioAvatarProps {
  studio: {
    id: string;
    name: string;
    image_path?: string;
  };
  className?: string;
  fallbackClassName?: string;
  showGradient?: boolean;
}

const StudioAvatar: React.FC<StudioAvatarProps> = ({
  studio,
  className = 'w-12 h-16',
  fallbackClassName,
  showGradient = true,
}) => {
  const [imageError, setImageError] = useState(false);

  const handleImageError = () => {
    setImageError(true);
  };

  const shouldShowFallback = !studio.image_path || imageError;

  // Generate consistent solid background colors based on studio name
  const getInitialsColor = (name: string) => {
    const colors = [
      'bg-crimson-800',
      'bg-stone-800',
      'bg-emerald-800',
      'bg-amber-800',
      'bg-slate-700',
      'bg-zinc-700',
      'bg-blue-900',
      'bg-teal-800',
    ];
    const index = name.split('').reduce((acc, char) => acc + char.charCodeAt(0), 0) % colors.length;
    return colors[index];
  };

  const baseClasses = `${className} object-contain rounded bg-noir-800`;
  const fallbackClasses =
    fallbackClassName ||
    `${className} ${showGradient ? getInitialsColor(studio.name) : 'bg-noir-700'} rounded flex items-center justify-center border border-noir-600`;

  return (
    <>
      {!shouldShowFallback && (
        <PolicyImage
          src={getProxyPath(studio.image_path!) || ''}
          alt={`Studio: ${studio.name}`}
          className={baseClasses}
          onError={handleImageError}
          style={{ display: imageError ? 'none' : 'block' }}
        />
      )}
      {shouldShowFallback && (
        <div className={fallbackClasses}>
          <BuildingOfficeIcon className="h-8 w-8 text-pearl-400" />
        </div>
      )}
    </>
  );
};

export default StudioAvatar;
