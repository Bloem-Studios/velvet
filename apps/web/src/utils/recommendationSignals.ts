import { isFavorited, isPerformerFavorited, isStudioFavorited, isTagFavorited } from './favorites';
import { getUserPreferences } from './userPreferences';
import type { RecommendationSignals } from './recommendations';

/** Read the current favorites signals from browser storage. */
export const readRecommendationSignals = (): RecommendationSignals => ({
  collectionsEnabled: getUserPreferences().recommendationMode !== 'off',
  isSceneFavorited: isFavorited,
  isPerformerFavorited,
  isStudioFavorited,
  isTagFavorited,
});
