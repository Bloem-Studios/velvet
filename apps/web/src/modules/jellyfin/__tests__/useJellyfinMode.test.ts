import { renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { useJellyfinMode } from '../hooks/useJellyfinMode';

const withUserAgent = (userAgent: string) =>
  vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue(userAgent);

describe('useJellyfinMode', () => {
  afterEach(() => vi.restoreAllMocks());

  it('detects a Jellyfin app WebView', () => {
    withUserAgent('Mozilla/5.0 Jellyfin-Web/10.9');
    const { result } = renderHook(() => useJellyfinMode());
    expect(result.current).toEqual({
      isJellyfinMode: true,
      isMobileApp: false,
      clientType: 'jellyfin',
    });
  });

  it('detects an Android WebView as a mobile app', () => {
    withUserAgent('Dalvik/2.1.0 (Linux; U; Android 14)');
    const { result } = renderHook(() => useJellyfinMode());
    expect(result.current).toEqual({
      isJellyfinMode: true,
      isMobileApp: true,
      clientType: 'browser',
    });
  });

  // Web has no TV surface, so the hook no longer reports a TV mode from /tv or TV
  // user agents; nothing read it.
  it('reports no TV mode for a smart-TV browser', () => {
    withUserAgent('Mozilla/5.0 (SMART-TV; Linux; Tizen 7.0) AppleWebKit/537.36');
    const { result } = renderHook(() => useJellyfinMode());
    expect(result.current).toEqual({
      isJellyfinMode: false,
      isMobileApp: false,
      clientType: 'browser',
    });
    expect(result.current).not.toHaveProperty('isTVMode');
  });
});
