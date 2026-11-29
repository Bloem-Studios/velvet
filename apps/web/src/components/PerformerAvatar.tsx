import PolicyImage from './PolicyImage';
import React, { useState } from 'react';
import { UserIcon } from '@heroicons/react/24/outline';
import { getProxyPath } from '../utils/media';

interface PerformerAvatarProps {
  performer: {
    id: string;
    name: string;
    image_path?: string;
    gender?: string;
  };
  className?: string;
  fallbackClassName?: string;
  showGradient?: boolean;
}

const PerformerAvatar: React.FC<PerformerAvatarProps> = ({
  performer,
  className = 'w-12 h-16',
  fallbackClassName,
  showGradient = true,
}) => {
  const [imageError, setImageError] = useState(false);

  const handleImageError = () => {
    setImageError(true);
  };

  const shouldShowFallback = !performer.image_path || imageError;

  // Generate consistent solid background colors based on performer name
  const getInitialsColor = (name: string) => {
    const colors = [
      'bg-crimson-800',
      'bg-blue-900',
      'bg-emerald-800',
      'bg-stone-800',
      'bg-amber-800',
      'bg-zinc-700',
      'bg-slate-700',
      'bg-teal-800',
    ];
    const index = name.split('').reduce((acc, char) => acc + char.charCodeAt(0), 0) % colors.length;
    return colors[index];
  };

  // Get gender-specific icon
  const getGenderIcon = () => {
    const gender = performer.gender?.toLowerCase();
    const iconSize = 'h-8 w-8';

    if (gender === 'female') {
      return <UserIcon className={`${iconSize} text-pink-300`} />;
    } else if (gender === 'male') {
      return <UserIcon className={`${iconSize} text-blue-300`} />;
    } else {
      return <UserIcon className={`${iconSize} text-pearl-300`} />;
    }
  };

  const baseClasses = `${className} object-cover rounded`;
  const fallbackClasses =
    fallbackClassName ||
    `${className} ${showGradient ? getInitialsColor(performer.name) : 'bg-noir-700'} rounded flex items-center justify-center border border-noir-600`;

  return (
    <>
      {!shouldShowFallback && (
        <PolicyImage
          src={getProxyPath(performer.image_path!) || ''}
          alt={`Performer: ${performer.name}`}
          className={baseClasses}
          onError={handleImageError}
          style={{ display: imageError ? 'none' : 'block' }}
        />
      )}
      {shouldShowFallback && <div className={fallbackClasses}>{getGenderIcon()}</div>}
    </>
  );
};

export default PerformerAvatar;
