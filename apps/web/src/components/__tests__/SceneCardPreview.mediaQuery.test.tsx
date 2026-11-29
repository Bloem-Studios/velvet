import { cleanup, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';

import { useSceneCardPreview } from '../SceneCardPreview';

vi.mock('../../app/context/SettingsProvider', () => ({
  useSettings: () => ({ videoPreviewEnabled: true, blurImagesEnabled: false }),
}));
vi.mock('../SceneStreamPreview', () => ({ default: () => null }));

const addEventListener = vi.fn();

beforeEach(() => {
  addEventListener.mockClear();
  vi.stubGlobal(
    'matchMedia',
    vi.fn((query: string) => ({
      matches: query === '(hover: hover) and (pointer: fine)',
      media: query,
      addEventListener,
      removeEventListener: vi.fn(),
    }))
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it('shares one hover-capability listener across a grid of cards', () => {
  const url = '/api/v1/libraries/library-1/generated-assets/preview-1/content';
  for (let index = 0; index < 20; index += 1) renderHook(() => useSceneCardPreview(url));
  expect(addEventListener).toHaveBeenCalledTimes(1);
});
