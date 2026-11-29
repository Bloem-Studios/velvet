// Position icons on the scene page. Velvet has no position field, so a scene shows a
// position icon only when it carries one of the tags in this reviewed table. Matching is on the
// whole tag name after folding case, accents and punctuation ("Doggy-Style" is "doggy style"),
// never on parts of a name, so "Standing Ovation" or "Cowgirl Costume" match nothing.
//
// Changing this table changes what every scene page shows: add names only after checking them
// against the library's tag directory, and keep each group to postures a viewer recognises from
// its icon.

export type PositionGroup = 'riding' | 'fromBehind' | 'lying' | 'standing';

/** Display order of the groups. */
export const POSITION_GROUPS: readonly PositionGroup[] = [
  'riding',
  'fromBehind',
  'lying',
  'standing',
];

/** The reviewed table: folded tag name to group. */
export const POSITION_TAGS: Readonly<Record<string, PositionGroup>> = {
  cowgirl: 'riding',
  'reverse cowgirl': 'riding',
  'asian cowgirl': 'riding',
  'reverse asian cowgirl': 'riding',
  riding: 'riding',
  doggystyle: 'fromBehind',
  'doggy style': 'fromBehind',
  doggy: 'fromBehind',
  'prone bone': 'fromBehind',
  missionary: 'lying',
  'mating press': 'lying',
  spooning: 'lying',
  piledriver: 'lying',
  standing: 'standing',
  'standing sex': 'standing',
  'standing doggystyle': 'standing',
  'standing doggy style': 'standing',
  'standing missionary': 'standing',
  'stand and carry': 'standing',
  'lift and carry': 'standing',
};

/** Folds a tag name the way the table's keys are written. */
export const foldPositionTag = (name: string): string =>
  name
    .normalize('NFKD')
    .replace(/\p{M}/gu, '')
    .toLowerCase()
    .replace(/[^\p{L}\p{N}]+/gu, ' ')
    .trim();

export interface ScenePosition {
  group: PositionGroup;
  /** The scene's tag names that put it in this group. */
  tags: string[];
}

/** The position groups a scene's tags map to, in display order; empty when none match. */
export const scenePositions = (tags: ReadonlyArray<{ name: string }>): ScenePosition[] => {
  const matched = new Map<PositionGroup, string[]>();
  for (const tag of tags) {
    const group = POSITION_TAGS[foldPositionTag(tag.name)];
    if (!group) continue;
    matched.set(group, [...(matched.get(group) ?? []), tag.name]);
  }
  return POSITION_GROUPS.filter((group) => matched.has(group)).map((group) => ({
    group,
    tags: matched.get(group) ?? [],
  }));
};

// Position chips jump to their sections. A section belongs to a group when its whole
// folded title is a key of the table above, exactly as for tags: "Cowgirl Costume" is no section.

/** Each group's section start times in seconds, ascending and without repeats. */
export type PositionSections = ReadonlyMap<PositionGroup, readonly number[]>;

/**
 * The position sections among a scene's chapters. Pass the chapters the player uses
 * (`useScenePlayback().chapters`), so the starts are the active edition's timings.
 */
export const positionSections = (
  chapters: ReadonlyArray<{ title: string; startTime: number }>
): PositionSections => {
  const starts = new Map<PositionGroup, Set<number>>();
  for (const chapter of chapters) {
    const group = POSITION_TAGS[foldPositionTag(chapter.title)];
    if (!group || !Number.isFinite(chapter.startTime) || chapter.startTime < 0) continue;
    starts.set(group, (starts.get(group) ?? new Set<number>()).add(chapter.startTime));
  }
  return new Map(
    POSITION_GROUPS.filter((group) => starts.has(group)).map((group) => [
      group,
      [...(starts.get(group) ?? [])].sort((left, right) => left - right),
    ])
  );
};

// A section that starts this close after the position is the one playing: a seek can land a
// fraction before its target, and pressing the chip again should move on, not stay.
const SECTION_START_TOLERANCE_SECONDS = 0.5;

/** The first start after the position, wrapping to the first; undefined when there is none. */
export const nextSectionStart = (starts: readonly number[], position: number): number | undefined =>
  starts.find((start) => start > position + SECTION_START_TOLERANCE_SECONDS) ?? starts[0];

/**
 * How many position sections, across all groups, start at or before the position. Every
 * group's next start stays the same while this count does, so a page can follow playback
 * without re-rendering on each time update.
 */
export const sectionsPassed = (sections: PositionSections, position: number): number => {
  let passed = 0;
  for (const starts of sections.values()) {
    for (const start of starts) {
      if (start <= position + SECTION_START_TOLERANCE_SECONDS) passed += 1;
    }
  }
  return passed;
};
