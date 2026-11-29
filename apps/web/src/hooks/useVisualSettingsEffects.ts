import { useEffect } from 'react';
import { configService } from '../config/runtime';

export const useVisualSettingsEffects = ({ blurImagesEnabled }: { blurImagesEnabled: boolean }) => {
  useEffect(() => {
    if (blurImagesEnabled) {
      document.body.classList.add('blur-mode');
    } else {
      document.body.classList.remove('blur-mode');
    }
  }, [blurImagesEnabled]);

  useEffect(() => {
    const rtCfg = configService.getConfigSync();
    const customAppName = rtCfg.VITE_CUSTOM_APP_NAME || rtCfg.VITE_APP_NAME || 'STASH';
    document.title = customAppName;
  }, []);
};
