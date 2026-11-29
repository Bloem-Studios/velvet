import { describe, expect, it } from 'vitest';

import type { SceneMarker } from '../../../platform/velvet/canonicalScenesSdk';
import { sceneChapters } from '../../../modules/playback/scenePlayback';
import {
  POSITION_GROUPS,
  POSITION_TAGS,
  foldPositionTag,
  nextSectionStart,
  positionSections,
  scenePositions,
  sectionsPassed,
} from '../scenePositions';

const tags = (...names: string[]) => names.map((name) => ({ name }));

describe('position icons', () => {
  it('maps the reviewed tag names to their groups in display order', () => {
    expect(
      scenePositions(tags('Standing Sex', 'Reverse Cowgirl', 'Blonde', 'Missionary', 'Cowgirl'))
    ).toEqual([
      { group: 'riding', tags: ['Reverse Cowgirl', 'Cowgirl'] },
      { group: 'lying', tags: ['Missionary'] },
      { group: 'standing', tags: ['Standing Sex'] },
    ]);
  });

  it('folds case, accents and punctuation but never matches part of a name', () => {
    expect(scenePositions(tags('DOGGY-STYLE'))).toEqual([
      { group: 'fromBehind', tags: ['DOGGY-STYLE'] },
    ]);
    expect(scenePositions(tags('Missionáry'))).toEqual([{ group: 'lying', tags: ['Missionáry'] }]);
    expect(scenePositions(tags('Standing Ovation', 'Cowgirl Costume', 'Doggystyle POV'))).toEqual(
      []
    );
  });

  it('shows nothing for a scene without mapped tags', () => {
    expect(scenePositions(tags('Outdoor', 'Blonde'))).toEqual([]);
    expect(scenePositions([])).toEqual([]);
  });

  it('keeps the table well formed', () => {
    for (const [name, group] of Object.entries(POSITION_TAGS)) {
      expect(foldPositionTag(name)).toBe(name);
      expect(POSITION_GROUPS).toContain(group);
    }
    expect(new Set(Object.values(POSITION_TAGS))).toEqual(new Set(POSITION_GROUPS));
  });
});

const section = (title: string, startSeconds: number) => ({
  id: `${title}-${startSeconds}`,
  title,
  startTime: startSeconds,
});

const marker = (
  title: string,
  startMs: number,
  editionTimings: Array<{ editionId: string; startMs: number; endMs: number | null }> = []
): SceneMarker => ({
  id: `marker-${title}-${startMs}`,
  sceneId: 'scene-1',
  title,
  startMs,
  endMs: null,
  tags: [],
  artwork: { id: '', status: 'missing', url: '' },
  editionTimings,
  createdAt: '2026-11-13T00:00:00Z',
  updatedAt: '2026-11-13T00:00:00Z',
});

describe('position sections', () => {
  it('maps whole folded section titles to every group', () => {
    const sections = positionSections([
      section('Cowgirl', 812),
      section('Reverse Cowgirl', 300),
      section('DOGGY-STYLE', 100),
      section('Missionáry', 50),
      section('Stand and Carry', 900),
      section('Intro', 0),
    ]);
    expect(Object.fromEntries(sections)).toEqual({
      riding: [300, 812],
      fromBehind: [100],
      lying: [50],
      standing: [900],
    });
  });

  it('never matches part of a title', () => {
    expect(
      positionSections([
        section('Cowgirl Costume', 10),
        section('Doggystyle POV', 20),
        section('Standing Ovation', 30),
      ]).size
    ).toBe(0);
  });

  it('ignores sections without a usable start and lists each start once', () => {
    const sections = positionSections([
      section('Cowgirl', Number.NaN),
      section('Cowgirl', -1),
      section('Cowgirl', 40),
      section('Reverse Cowgirl', 40),
    ]);
    expect(sections.get('riding')).toEqual([40]);
  });

  it("uses the active edition's timings, the same values as the chapter track", () => {
    const markers = [
      marker('Cowgirl', 600_000, [{ editionId: 'edition-2', startMs: 540_000, endMs: null }]),
      marker('Missionary', 120_000),
    ];
    expect(positionSections(sceneChapters(markers, 'edition-2')).get('riding')).toEqual([540]);
    expect(positionSections(sceneChapters(markers, 'edition-1')).get('riding')).toEqual([600]);
    expect(positionSections(sceneChapters(markers, 'edition-2')).get('lying')).toEqual([120]);
  });

  it('picks the first section that starts after the position, wrapping to the first', () => {
    const starts = [100, 300, 812];
    expect(nextSectionStart(starts, 0)).toBe(100);
    expect(nextSectionStart(starts, 150)).toBe(300);
    expect(nextSectionStart(starts, 300)).toBe(812);
    expect(nextSectionStart(starts, 812)).toBe(100);
    expect(nextSectionStart(starts, 2000)).toBe(100);
    expect(nextSectionStart([], 0)).toBeUndefined();
  });

  it('treats a section starting at the position, give or take a seek, as the current one', () => {
    expect(nextSectionStart([100, 300], 99.8)).toBe(300);
    expect(nextSectionStart([100, 300], 98)).toBe(100);
  });

  it('counts the sections already passed, so the targets change only at a section start', () => {
    const sections = positionSections([
      section('Cowgirl', 100),
      section('Doggy', 200),
      section('Cowgirl', 300),
    ]);
    expect(sectionsPassed(sections, 0)).toBe(0);
    expect(sectionsPassed(sections, 99)).toBe(0);
    expect(sectionsPassed(sections, 150)).toBe(1);
    expect(sectionsPassed(sections, 250)).toBe(2);
    expect(sectionsPassed(sections, 1000)).toBe(3);
    expect(sectionsPassed(new Map(), 1000)).toBe(0);
  });
});
