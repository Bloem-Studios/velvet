/**
 * Hook to detect if the app is running inside a Jellyfin/Emby WebView
 *
 * This checks for common indicators that the app is being displayed
 * inside a media player app's WebView rather than a regular browser.
 */

import { useMemo } from 'react';

interface JellyfinModeInfo {
  isJellyfinMode: boolean;
  isMobileApp: boolean;
  clientType: 'jellyfin' | 'emby' | 'infuse' | 'vidhub' | 'browser';
}

export function useJellyfinMode(): JellyfinModeInfo {
  return useMemo(() => {
    const userAgent = navigator.userAgent.toLowerCase();

    // Check for Jellyfin/Emby app WebViews
    const isJellyfinApp = userAgent.includes('jellyfin');
    const isEmbyApp = userAgent.includes('emby');
    const isInfuse = userAgent.includes('infuse');
    const isVidHub = userAgent.includes('vidhub');

    // Check for Android WebView (Jellyfin Android uses Dalvik)
    const isAndroidWebView = userAgent.includes('dalvik');

    // Check for iOS WebView (CFNetwork indicates native app)
    const isIOSWebView = userAgent.includes('cfnetwork') && !userAgent.includes('safari');

    // Determine if we're in Jellyfin mode
    const isJellyfinMode =
      isJellyfinApp || isEmbyApp || isInfuse || isVidHub || isAndroidWebView || isIOSWebView;

    // Determine client type
    let clientType: JellyfinModeInfo['clientType'] = 'browser';
    if (isJellyfinApp) clientType = 'jellyfin';
    else if (isEmbyApp) clientType = 'emby';
    else if (isInfuse) clientType = 'infuse';
    else if (isVidHub) clientType = 'vidhub';

    return {
      isJellyfinMode,
      isMobileApp: isAndroidWebView || isIOSWebView,
      clientType,
    };
  }, []);
}

export default useJellyfinMode;
