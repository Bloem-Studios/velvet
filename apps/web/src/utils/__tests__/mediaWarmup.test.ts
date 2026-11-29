import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { resetMediaWarmupCacheForTests, warmMediaSource } from '../mediaWarmup';

describe('warmMediaSource', () => {
  beforeEach(() => {
    resetMediaWarmupCacheForTests();
    vi.restoreAllMocks();
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('warms a media URL with a tiny range request and dedupes recent repeats', async () => {
    const cancel = vi.fn().mockResolvedValue(undefined);
    const fetchMock = vi.fn().mockResolvedValue({ body: { cancel } });
    vi.stubGlobal('fetch', fetchMock);

    warmMediaSource('/media/scene/1/stream?path=%2Fclip.mp4');
    warmMediaSource('/media/scene/1/stream?path=%2Fclip.mp4');

    await vi.runAllTimersAsync();

    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(
      'http://localhost:3000/media/scene/1/stream?path=%2Fclip.mp4',
      expect.objectContaining({
        method: 'GET',
        headers: { Range: 'bytes=0-1' },
        cache: 'force-cache',
        credentials: 'same-origin',
      })
    );
    expect(cancel).toHaveBeenCalledTimes(1);
  });

  it('skips invalid media URLs', () => {
    const fetchMock = vi.fn();
    vi.stubGlobal('fetch', fetchMock);

    warmMediaSource('');
    warmMediaSource('javascript:alert(1)');

    expect(fetchMock).not.toHaveBeenCalled();
  });
});
