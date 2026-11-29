import { useState, useEffect } from 'react';

// WebXR type declarations are provided by @types/three and lib.dom
// No manual declaration needed

export type HeadsetType = 'quest' | 'pico' | 'deovr' | 'unknown' | null;

interface VRHeadsetDetectionState {
  /** Is this browser running on a VR headset? */
  isVRHeadset: boolean;
  /** Can we launch WebXR immersive sessions? */
  isWebXRSupported: boolean;
  /** Detected headset type, or null if not a headset */
  headsetType: HeadsetType;
  /** True while detection is in progress */
  isLoading: boolean;
}

/**
 * Whether this browser runs on a VR headset, from its user agent and the manual VR mode. It
 * needs no WebXR probe, so it is known at once.
 */
export function detectVRHeadset(): { isVRHeadset: boolean; headsetType: HeadsetType } {
  const userAgent = typeof navigator === 'undefined' ? '' : navigator.userAgent;
  // DeoVR browser pattern: [DEO2.6.3]
  if (/\[DEO[\d.]+\]/.test(userAgent)) return { isVRHeadset: true, headsetType: 'deovr' };
  if (userAgent.includes('OculusBrowser')) return { isVRHeadset: true, headsetType: 'quest' };
  if (userAgent.includes('Pico')) return { isVRHeadset: true, headsetType: 'pico' };
  try {
    // The user manually enabled VR mode.
    if (localStorage.getItem('vr_mode') === 'true') {
      return { isVRHeadset: true, headsetType: 'unknown' };
    }
  } catch {
    // Storage unavailable: not a manual VR mode.
  }
  return { isVRHeadset: false, headsetType: null };
}

/**
 * The same answer as `useVRHeadsetDetection().isVRHeadset`, from the first render and without
 * the WebXR probe or its log, so every scene card can ask.
 */
export function useIsVRHeadset(): boolean {
  const [isVRHeadset] = useState(() => detectVRHeadset().isVRHeadset);
  return isVRHeadset;
}

/**
 * Centralized hook for detecting VR headset browsers and WebXR support.
 *
 * Detection signals:
 * - DeoVR user-agent pattern: `[DEO<version>]`
 * - Quest Browser: "OculusBrowser" in user agent
 * - Pico: "Pico" in user agent
 * - WebXR API: navigator.xr?.isSessionSupported('immersive-vr')
 * - localStorage flag: `vr_mode` (user can manually enable)
 */
export function useVRHeadsetDetection(): VRHeadsetDetectionState {
  const [state, setState] = useState<VRHeadsetDetectionState>({
    isVRHeadset: false,
    isWebXRSupported: false,
    headsetType: null,
    isLoading: true,
  });

  useEffect(() => {
    let mounted = true;

    const detectVREnvironment = async () => {
      const userAgent = navigator.userAgent;
      const detected = detectVRHeadset();
      let headsetType = detected.headsetType;
      const isVRHeadset = detected.isVRHeadset;

      // Check WebXR support asynchronously
      let isWebXRSupported = false;
      if (navigator.xr) {
        try {
          isWebXRSupported = await navigator.xr.isSessionSupported('immersive-vr');
        } catch (err) {
          console.warn('WebXR support check failed:', err);
        }
      }

      // If WebXR is supported but no headset detected, user might be on desktop with VR hardware
      // We still consider them capable of VR, just not auto-redirect them
      if (!isVRHeadset && isWebXRSupported) {
        headsetType = 'unknown';
      }

      if (mounted) {
        setState({
          isVRHeadset,
          isWebXRSupported,
          headsetType,
          isLoading: false,
        });

        // Log detection results for debugging
        console.log('🎮 VR Detection:', {
          isVRHeadset,
          isWebXRSupported,
          headsetType,
          userAgent: userAgent.substring(0, 100) + '...',
        });
      }
    };

    detectVREnvironment();

    return () => {
      mounted = false;
    };
  }, []);

  return state;
}

/**
 * Helper to enable/disable VR mode manually.
 * Useful for testing or when user wants to force VR mode.
 */
export function setVRModeOverride(enabled: boolean): void {
  if (enabled) {
    localStorage.setItem('vr_mode', 'true');
  } else {
    localStorage.removeItem('vr_mode');
  }
}

/**
 * Check if manual VR mode override is active.
 */
export function hasVRModeOverride(): boolean {
  return localStorage.getItem('vr_mode') === 'true';
}
