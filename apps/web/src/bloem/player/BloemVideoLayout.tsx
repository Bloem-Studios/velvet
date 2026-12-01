import React, { type ReactNode } from 'react';
import { Controls, Gesture, TimeSlider } from '@vidstack/react';

import { BloemPlayerLayout, type BloemPlayerLayoutProps } from './BloemPlayerLayout';

// Bloem: VidstackVideoPlayer renders this where upstream rendered Vidstack's DefaultVideoLayout. It draws the
// Silo-style controls, or the given fallback (upstream's DefaultVideoLayout, with its slots) when Vidstack's
// control primitives are missing: the unit tests replace @vidstack/react with a few stand-ins, and a build
// without them still plays.

const primitivesAvailable = (): boolean => {
  try {
    const parts: unknown[] = [Controls.Root, Gesture, TimeSlider.Root, TimeSlider.Thumbnail.Root];
    return parts.every((part) => typeof part === 'function' || (typeof part === 'object' && part !== null));
  } catch {
    return false;
  }
};

export function BloemVideoLayout({
  fallback,
  ...props
}: BloemPlayerLayoutProps & { fallback: ReactNode }) {
  return primitivesAvailable() ? <BloemPlayerLayout {...props} /> : <>{fallback}</>;
}

export default BloemVideoLayout;
