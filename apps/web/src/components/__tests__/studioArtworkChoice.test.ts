import { describe, expect, it } from 'vitest';
import { chooseStudioArtwork, studioMonogram } from '../studioArtworkChoice';

// The studio size table and monogram rule: catches a wide logo
// shown in a chip, a monogram on a large tile that has a logo, a header that
// stops preferring the logo, and initials taken from the wrong words. Pure
// functions; a few milliseconds.
describe('chooseStudioArtwork', () => {
  const logo = { artworkUrl: '/logo.png', artworkState: 'ready', artworkTone: 'dark' as const };
  const mark = { markUrl: '/mark.png', markTone: 'light' as const };

  it.each([16, 24, 32, 48, 63])('uses the mark, else the monogram, below 64 px (%i px)', (size) => {
    expect(chooseStudioArtwork({ name: 'Aida Winters', ...logo, ...mark }, size)).toEqual({
      kind: 'mark',
      url: '/mark.png',
      tone: 'light',
    });
    expect(chooseStudioArtwork({ name: 'Aida Winters', ...logo }, size)).toEqual({
      kind: 'monogram',
      letters: 'AW',
    });
  });

  it.each([64, 96, 160])('uses the mark, else the letterboxed logo, from 64 px (%i px)', (size) => {
    expect(chooseStudioArtwork({ name: 'Studio', ...logo, ...mark }, size).kind).toBe('mark');
    expect(chooseStudioArtwork({ name: 'Studio', ...logo }, size)).toEqual({
      kind: 'logo',
      url: '/logo.png',
      tone: 'dark',
    });
    // Nothing to letterbox: the monogram stands in.
    expect(chooseStudioArtwork({ name: 'Studio' }, size).kind).toBe('monogram');
  });

  it('keeps the wide logo on wide surfaces, the mark only when there is no logo', () => {
    expect(chooseStudioArtwork({ name: 'Studio', ...logo, ...mark }, 84, 'wide').kind).toBe('logo');
    expect(chooseStudioArtwork({ name: 'Studio', ...mark }, 84, 'wide').kind).toBe('mark');
    expect(chooseStudioArtwork({ name: 'Studio' }, 84, 'wide').kind).toBe('none');
  });

  it('ignores a logo that is not ready', () => {
    expect(
      chooseStudioArtwork({ name: 'Pending', artworkUrl: '/logo.png', artworkState: 'pending' }, 96)
    ).toEqual({ kind: 'monogram', letters: 'P' });
    // A summary row has no state: its URL is ready.
    expect(chooseStudioArtwork({ name: 'Row', artworkUrl: '/logo.png' }, 96).kind).toBe('logo');
  });
});

describe('studioMonogram', () => {
  it.each([
    ['Aida Winters', 'AW'],
    ['Brambles', 'B'],
    ['girls out west', 'GO'],
    ['21Sundays', '2'],
    ['Reality-Kings', 'RK'],
    ['  Évasion  ', 'É'],
    ['***', '*'],
    ['', ''],
  ])('%s is %s', (name, letters) => {
    expect(studioMonogram(name)).toBe(letters);
  });
});
