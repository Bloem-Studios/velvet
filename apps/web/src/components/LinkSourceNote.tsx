import React from 'react';

import { linkSourceLabel, type SceneLinkSource } from './linkSource';

interface LinkSourceNoteProps {
  source?: SceneLinkSource;
  className?: string;
}

/** A link's source, shown to administrators; renders nothing for other viewers. */
const LinkSourceNote: React.FC<LinkSourceNoteProps> = ({ source, className = '' }) => {
  const label = linkSourceLabel(source);
  if (!label) return null;
  return (
    <span
      className={`text-xs ${source?.noLongerReturned ? 'text-amber-300' : 'text-pearl-500'} ${className}`}
    >
      {label}
    </span>
  );
};

export default LinkSourceNote;
