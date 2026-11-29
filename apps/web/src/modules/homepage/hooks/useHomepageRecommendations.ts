import { useMemo } from 'react';
import type { ContentFilter, VRFilter } from '../../../types/filters';
import type { RecommendationMode } from '../../../utils/userPreferences';
import type { Scene as RecommendationScene, ViewingHistory } from '../../../utils/recommendations';
import {
  HOMEPAGE_HISTORY_WINDOW,
  homepagePerformerList,
  homepagePersonalHistory,
  homepageRecommendations,
  homepageStrongestPerformer,
  latestViewingHistory,
} from '../homeFeed';
import { readRecommendationSignals } from '../../../utils/recommendationSignals';

interface HomepagePerformer {
  id: string;
  name: string;
  sceneCount: number;
  image_path?: string;
  gender?: string;
  tags?: Array<{ id: string; name: string }>;
}

interface HomepagePerformersData {
  findPerformers?: {
    performers?: HomepagePerformer[];
  };
}

interface UseHomepageRecommendationsOptions {
  history: ViewingHistory[];
  contentCategory: ContentFilter;
  vrFilter: VRFilter;
  recommendationMode: RecommendationMode;
  performersData: HomepagePerformersData | undefined;
  newContentPool: RecommendationScene[];
}

export function useHomepageRecommendations({
  history,
  contentCategory,
  vrFilter,
  recommendationMode,
  performersData,
  newContentPool,
}: UseHomepageRecommendationsOptions) {
  const latestHistory = useMemo(() => latestViewingHistory(history, history.length), [history]);

  // Viewing history is the account's own record, not a Core list, so the browser applies its copy
  // of Core's content category rule to it.
  const filteredHistory = useMemo(
    () =>
      homepagePersonalHistory({
        latestHistory: latestHistory.slice(0, HOMEPAGE_HISTORY_WINDOW),
        contentCategory,
        vrFilter,
        recommendationMode,
      }),
    [latestHistory, contentCategory, vrFilter, recommendationMode]
  );

  // The performer directory arrives already filtered by Core (the `category` parameter).
  const performerList = useMemo(
    () =>
      homepagePerformerList({
        personalHistory: filteredHistory,
        directory: performersData?.findPerformers?.performers || [],
        recommendationMode,
        now: Date.now(),
      }),
    [performersData, recommendationMode, filteredHistory]
  );

  const strongestPerformer = useMemo(
    () =>
      homepageStrongestPerformer({
        recommendationMode,
        personalHistory: filteredHistory,
        performerList,
      }),
    [filteredHistory, performerList, recommendationMode]
  );

  const recommendations = useMemo(
    () =>
      homepageRecommendations(
        newContentPool,
        filteredHistory,
        readRecommendationSignals(),
        Date.now()
      ),
    [newContentPool, filteredHistory]
  );

  return {
    latestHistory,
    filteredHistory,
    performerList,
    strongestPerformer,
    recommendations,
  };
}
