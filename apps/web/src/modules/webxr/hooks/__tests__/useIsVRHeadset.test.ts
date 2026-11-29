import { renderHook, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { useIsVRHeadset, useVRHeadsetDetection } from '../useVRHeadsetDetection';

afterEach(() => {
  localStorage.clear();
  vi.restoreAllMocks();
});

const safari =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15';
const quest =
  'Mozilla/5.0 (X11; Linux x86_64; Quest 3) AppleWebKit/537.36 (KHTML, like Gecko) OculusBrowser/35.0 Chrome/126.0 VR Safari/537.36';

it.each([
  ['Mac Safari', safari, false, false],
  ['Quest Browser', quest, false, true],
  ['DeoVR', `${safari} [DEO2.6.3]`, false, true],
  ['Pico', `${safari} Pico`, false, true],
  ['the manual VR mode', safari, true, true],
])(
  'answers at once, as headset detection does, on %s',
  async (_name, userAgent, manual, headset) => {
    vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(userAgent);
    vi.spyOn(console, 'log').mockImplementation(() => {});
    if (manual) localStorage.setItem('vr_mode', 'true');
    // The first render already knows, so a card never starts its preview in the wrong mode.
    expect(renderHook(() => useIsVRHeadset()).result.current).toBe(headset);
    const detection = renderHook(() => useVRHeadsetDetection());
    await waitFor(() => expect(detection.result.current.isLoading).toBe(false));
    expect(detection.result.current.isVRHeadset).toBe(headset);
  }
);
