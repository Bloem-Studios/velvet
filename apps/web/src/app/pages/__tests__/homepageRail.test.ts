// @vitest-environment node
import { describe, expect, it } from 'vitest';
import {
  getHomepageFeaturedPerformerHeading,
  HOMEPAGE_SECTION_HEADING_CLASS,
  selectHomepageFeaturedPerformer,
} from '../homepageRail';

describe('homepageRail helpers', () => {
  it('prefers a favorited performer for the homepage rail', () => {
    const performer = selectHomepageFeaturedPerformer(
      [{ id: 'perf-1', name: 'Performer One' }],
      [
        { id: 'perf-1', name: 'Performer One' },
        { id: 'perf-2', name: 'Performer Two' },
      ],
      { id: 'perf-2', name: 'Performer Two' }
    );

    expect(performer).toEqual({ id: 'perf-1', name: 'Performer One' });
    expect(
      getHomepageFeaturedPerformerHeading(performer, [{ id: 'perf-1', name: 'Performer One' }])
    ).toBe('Because you liked Performer One');
  });

  it('falls back to the strongest watched performer when there are no favorites', () => {
    const performer = selectHomepageFeaturedPerformer(
      [],
      [{ id: 'perf-2', name: 'Performer Two' }],
      { id: 'perf-2', name: 'Performer Two' }
    );

    expect(performer).toEqual({ id: 'perf-2', name: 'Performer Two' });
    expect(getHomepageFeaturedPerformerHeading(performer, [])).toBe(
      'Because you watch Performer Two'
    );
  });

  it('keeps homepage section headings sticky', () => {
    expect(HOMEPAGE_SECTION_HEADING_CLASS).toContain('homepage-section-heading');
    expect(HOMEPAGE_SECTION_HEADING_CLASS).toContain('sticky');
    expect(HOMEPAGE_SECTION_HEADING_CLASS).toContain('top-0');
    expect(HOMEPAGE_SECTION_HEADING_CLASS).not.toContain('top-14');
  });
});
