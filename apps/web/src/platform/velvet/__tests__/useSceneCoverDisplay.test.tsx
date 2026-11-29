import { act, renderHook } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { useSceneCoverDisplay, type SceneCoverFields } from '../sceneCoverDisplay';

const backup = '/api/v1/libraries/lib-1/generated-assets/sprite-1/backup-still?v=abc123';
const newer = '/api/v1/libraries/lib-1/generated-assets/sprite-1/backup-still?v=def456';
const cover = '/api/v1/libraries/lib-1/generated-assets/cover-1/content';

// Every cover slot (the card, the scene page's poster and
// the player's poster) gives a failed backup still up for the placeholder, tries a new backup URL
// again, and lets the cover replace it.
describe('useSceneCoverDisplay', () => {
  it('falls back to the placeholder when the backup still fails, and retries a new URL', () => {
    const { result, rerender } = renderHook(
      ({ scene }: { scene: SceneCoverFields }) => useSceneCoverDisplay(scene),
      {
        initialProps: { scene: { artworkState: 'missing', artworkWaiting: { backupUrl: backup } } },
      }
    );
    expect(result.current.display).toEqual({ kind: 'backup', url: backup });
    act(() => result.current.onError());
    expect(result.current.display).toEqual({ kind: 'placeholder' });
    rerender({ scene: { artworkState: 'missing', artworkWaiting: { backupUrl: newer } } });
    expect(result.current.display).toEqual({ kind: 'backup', url: newer });
  });

  it('lets the cover replace a failed backup still', () => {
    const { result, rerender } = renderHook(
      ({ scene }: { scene: SceneCoverFields }) => useSceneCoverDisplay(scene),
      {
        initialProps: { scene: { artworkState: 'missing', artworkWaiting: { backupUrl: backup } } },
      }
    );
    act(() => result.current.onError());
    rerender({ scene: { artworkState: 'ready', artworkUrl: cover } });
    expect(result.current.display).toEqual({ kind: 'cover', url: cover });
    act(() => result.current.onError());
    expect(result.current.display).toEqual({ kind: 'cover', url: cover });
  });
});
