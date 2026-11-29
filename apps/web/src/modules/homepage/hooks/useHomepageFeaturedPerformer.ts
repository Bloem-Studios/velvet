import { useMemo } from 'react';
import type { RecommendationMode } from '../../../utils/userPreferences';
import {
  getHomepageFeaturedPerformerHeading,
  selectHomepageFeaturedPerformer,
} from '../../../app/pages/homepageRail';
import { homepageFeaturedPerformer, homepagePerformerRail } from '../homeFeed';

export function useHomepageFeaturedPerformer({
  favoritePerformers,
  performerList,
  strongestPerformer,
  recommendationMode,
  newContentPool,
  thumbnailSize,
}: {
  favoritePerformers: any[];
  performerList: any[];
  strongestPerformer: any;
  recommendationMode: string;
  newContentPool: any[];
  thumbnailSize: string;
}) {
  const strongestFavoritePerformer = useMemo(() => {
    if (recommendationMode === 'off' || favoritePerformers.length === 0) {
      return null;
    }

    return selectHomepageFeaturedPerformer(favoritePerformers, performerList, null);
  }, [favoritePerformers, performerList, recommendationMode]);

  // Nobody is featured while personalization is off, so the feed keeps every scene.
  const featuredPerformer = useMemo(
    () =>
      homepageFeaturedPerformer({
        recommendationMode: recommendationMode as RecommendationMode,
        favoritePerformers,
        performerList,
        strongestPerformer,
      }),
    [favoritePerformers, performerList, recommendationMode, strongestPerformer]
  );

  const featuredPerformerHeading = useMemo(
    () => getHomepageFeaturedPerformerHeading(featuredPerformer, favoritePerformers),
    [favoritePerformers, featuredPerformer]
  );

  const performerRailScenes = useMemo(
    () => homepagePerformerRail(featuredPerformer, newContentPool, thumbnailSize),
    [featuredPerformer, newContentPool, thumbnailSize]
  );

  const performerRailIds = useMemo(
    () => new Set(performerRailScenes.map((scene: any) => scene.id)),
    [performerRailScenes]
  );

  return {
    strongestFavoritePerformer,
    featuredPerformer,
    featuredPerformerHeading,
    performerRailScenes,
    performerRailIds,
  };
}
