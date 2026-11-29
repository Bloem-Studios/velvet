import { describe, expect, it } from 'vitest';
import { useHomepageFeed } from '../../../modules/homepage/hooks/useHomepageFeed';
import { useHomepageRecommendations } from '../../../modules/homepage/hooks/useHomepageRecommendations';
import { useHomepageFeaturedPerformer } from '../../../modules/homepage/hooks/useHomepageFeaturedPerformer';
import HomepageContinueWatchingSection from '../../../modules/homepage/components/HomepageContinueWatchingSection';
import HomepageRecommendationRail from '../../../modules/homepage/components/HomepageRecommendationRail';
import HomepageFeed from '../../../modules/homepage/components/HomepageFeed';

describe('Homepage split modules', () => {
  it('exports the extracted homepage hooks and section components', () => {
    expect(typeof useHomepageFeed).toBe('function');
    expect(typeof useHomepageRecommendations).toBe('function');
    expect(typeof useHomepageFeaturedPerformer).toBe('function');
    expect(typeof HomepageContinueWatchingSection).toBe('function');
    expect(typeof HomepageRecommendationRail).toBe('function');
    expect(typeof HomepageFeed).toBe('function');
  });
});
