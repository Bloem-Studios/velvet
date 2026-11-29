import React, { createContext, useContext, useMemo } from 'react';
import { usePlaybackProgressItems } from '../../hooks/usePlaybackProgressItems';
import type { PlaybackProgress } from '../../hooks/playbackProgressStore';
import { canUsePersonalization } from '../../platform/settings/capabilities';
import { useSettings } from './SettingsProvider';

const SceneCardProgressContext = createContext<ReadonlyMap<string, PlaybackProgress>>(new Map());

// All cards share the account's existing batched resume read.
export function SceneCardProgressProvider({ children }: { children: React.ReactNode }) {
  const { recommendationMode } = useSettings();
  const { items } = usePlaybackProgressItems(canUsePersonalization(recommendationMode));
  const progress = useMemo(() => new Map(items.map((item) => [item.sceneId, item])), [items]);
  return (
    <SceneCardProgressContext.Provider value={progress}>
      {children}
    </SceneCardProgressContext.Provider>
  );
}

// eslint-disable-next-line react-refresh/only-export-components
export function useSceneCardProgress(sceneId: string): PlaybackProgress | undefined {
  return useContext(SceneCardProgressContext).get(sceneId);
}
