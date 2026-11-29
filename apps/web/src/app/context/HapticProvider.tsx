import React, { createContext, useContext, useEffect, useState, useRef, useMemo } from 'react';
import { HapticService, type HapticState } from '../../modules/haptics';
import type { LovenseConfig } from '../../modules/haptics';

interface HapticContextValue {
  state: HapticState;
  connectHandy: (key: string) => Promise<boolean>;
  connectLovense: (config: LovenseConfig) => Promise<boolean>;
  disconnectAll: () => void;
  loadFunscript: (sceneId: string) => Promise<boolean>;
  startSync: (videoElement: HTMLVideoElement) => void;
  stopSync: () => void;
  service: HapticService;
}

const HapticContext = createContext<HapticContextValue | undefined>(undefined);

interface HapticProviderProps {
  children: React.ReactNode;
}

export const HapticProvider: React.FC<HapticProviderProps> = ({ children }) => {
  const serviceRef = useRef<HapticService | null>(null);
  if (serviceRef.current === null) {
    serviceRef.current = new HapticService();
  }
  const service = serviceRef.current;

  const [state, setState] = useState<HapticState>(() => service.getState());

  useEffect(() => {
    const unsubscribe = service.onStateChange(setState);
    return () => {
      unsubscribe();
      service.dispose();
    };
  }, [service]);

  // Consumers use these commands in effects. State notifications must not
  // replace the commands and restart their loads or video attachments.
  const commands = useMemo(
    () => ({
      connectHandy: (key: string) => service.connectHandy(key),
      connectLovense: (config: LovenseConfig) => service.connectLovense(config),
      disconnectAll: () => service.disconnectAll(),
      loadFunscript: (sceneId: string) => service.loadFunscript(sceneId),
      startSync: (videoElement: HTMLVideoElement) => service.startSync(videoElement),
      stopSync: () => service.stopSync(),
      service,
    }),
    [service]
  );
  const value = useMemo<HapticContextValue>(() => ({ state, ...commands }), [state, commands]);

  return <HapticContext.Provider value={value}>{children}</HapticContext.Provider>;
};

// eslint-disable-next-line react-refresh/only-export-components
export const useHaptics = (): HapticContextValue => {
  const context = useContext(HapticContext);
  if (!context) {
    throw new Error('useHaptics must be used within a HapticProvider');
  }
  return context;
};
