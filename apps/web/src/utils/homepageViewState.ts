import type { ContentFilter, VRFilter } from '../types/filters';

const HOMEPAGE_VIEW_STATE_PREFIX = 'homepage-view-state:';
const HOMEPAGE_VIEW_STATE_MAX_AGE_MS = 30 * 60 * 1000;

interface HomepageViewStateKeyOptions {
  contentCategory: ContentFilter;
  vrFilter: VRFilter;
  recommendationMode: string;
  thumbnailSize: string;
}

interface StoredHomepageViewState {
  feedPage: number;
  savedAt: number;
}

export const getHomepageViewStateKey = ({
  contentCategory,
  vrFilter,
  recommendationMode,
  thumbnailSize,
}: HomepageViewStateKeyOptions) =>
  `${HOMEPAGE_VIEW_STATE_PREFIX}${contentCategory}:${vrFilter}:${recommendationMode}:${thumbnailSize}`;

export const readHomepageFeedPage = (key: string, now = Date.now()) => {
  try {
    const raw = window.sessionStorage.getItem(key);
    if (!raw) return 1;

    const parsed = JSON.parse(raw) as StoredHomepageViewState;
    if (typeof parsed.feedPage !== 'number' || typeof parsed.savedAt !== 'number') {
      return 1;
    }

    if (now - parsed.savedAt > HOMEPAGE_VIEW_STATE_MAX_AGE_MS) {
      window.sessionStorage.removeItem(key);
      return 1;
    }

    return Math.max(1, Math.floor(parsed.feedPage));
  } catch {
    return 1;
  }
};

export const saveHomepageFeedPage = (key: string, feedPage: number, now = Date.now()) => {
  try {
    window.sessionStorage.setItem(
      key,
      JSON.stringify({
        feedPage: Math.max(1, Math.floor(feedPage)),
        savedAt: now,
      } satisfies StoredHomepageViewState)
    );
  } catch {
    // Best-effort browse state; private mode/storage quotas should not affect browsing.
  }
};
