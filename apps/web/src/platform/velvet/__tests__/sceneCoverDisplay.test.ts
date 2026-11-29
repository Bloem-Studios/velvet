import { describe, expect, it } from 'vitest';
import { sceneCoverDisplay, sceneCoverDisplayUrl } from '../sceneCoverDisplay';

const cover = '/api/v1/libraries/lib-1/generated-assets/cover-1/content';
const backup = '/api/v1/libraries/lib-1/generated-assets/sprite-1/backup-still?v=abc123';

// A ready cover wins, a held cover shows the backup still, and
// anything else is the neutral placeholder.
describe('sceneCoverDisplay', () => {
  it('shows a ready cover, even while a backup is offered', () => {
    expect(
      sceneCoverDisplay({
        artworkState: 'ready',
        artworkUrl: cover,
        artworkWaiting: { backupUrl: backup },
      })
    ).toEqual({ kind: 'cover', url: cover });
  });

  it('shows the backup still while the cover is held', () => {
    expect(
      sceneCoverDisplay({
        artworkState: 'missing',
        artworkUrl: '',
        artworkWaiting: { backupUrl: backup },
      })
    ).toEqual({ kind: 'backup', url: backup });
  });

  it('shows the placeholder while held without a sprite', () => {
    expect(
      sceneCoverDisplay({ artworkState: 'missing', artworkWaiting: { backupUrl: '' } })
    ).toEqual({ kind: 'placeholder' });
  });

  it('shows the placeholder when nothing holds the cover', () => {
    expect(sceneCoverDisplay({ artworkState: 'pending', artworkUrl: '' })).toEqual({
      kind: 'placeholder',
    });
  });

  it('never shows a backup URL that is not the server route', () => {
    for (const backupUrl of [
      'https://elsewhere.example/still.jpg',
      '//elsewhere.example/api/v1/libraries/lib-1/generated-assets/sprite-1/backup-still',
      '/api/v1/libraries/lib-1/generated-assets/sprite-1/content',
    ]) {
      expect(sceneCoverDisplayUrl({ artworkWaiting: { backupUrl } })).toBe('');
    }
  });
});
