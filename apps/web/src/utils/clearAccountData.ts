import {
  ensureBucketCurrent,
  sendForAccount,
  type AccountBucket,
} from '../modules/user-data/accountBuckets';
import { AccountChangedError } from '../modules/user-data/accountSync';
import {
  ACCOUNT_SYNC_CATEGORIES,
  beginClearing,
  clearGenerationsLearned,
} from '../modules/user-data/clearGenerations';
import { clearRecommendationExposure } from '../modules/user-data/recommendationExposure';
import { clearBrowserRecommendationFeedback } from '../modules/user-data/recommendationFeedback';
import { clearBrowserReleaseFollowing } from '../modules/user-data/releaseFollowing';
import { inUserDataHome } from '../modules/user-data/userDataHome';
import { clearViewingHistoryOf } from '../modules/user-data/viewingHistory';
import { eraseUserData } from '../platform/velvet/accountCollectionsSdk';
import { clearFavorites } from './favorites';
import { clearAllPlaybackProgress } from './playbackUtils';

/**
 * Erases everything Velvet Core's user-data plugin holds for one account, rails, resume and
 * history included (DELETE /api/v1/user-data, naming the account). Without Core user data there is
 * nothing to erase there, and signed-out use has nothing in Core. The erase is sent only while
 * the session names that account and it is current here, checked in the step that sends it
 * (sendForAccount); AccountChangedError otherwise. Every category's writes are held back until
 * the generations the answer reports are adopted, which also drops the account journal's queued
 * changes and this page's server copies.
 */
export const eraseAccountUserData = async (bucket: AccountBucket): Promise<void> => {
  if (bucket.digest === null) return;
  const end = beginClearing(bucket.token, ACCOUNT_SYNC_CATEGORIES);
  try {
    await sendForAccount(bucket, (bound) =>
      inUserDataHome(
        async (scope) => {
          if (scope.account !== bucket.digest) throw new AccountChangedError();
          await eraseUserData(bound);
        },
        () => undefined,
        { signal: bound.signal }
      )
    );
    await clearGenerationsLearned();
  } finally {
    end();
  }
};

/**
 * Clears all user data of one account (signed-out use is an account of its own): its Core user
 * data, its browser buckets (release following, recommendation feedback and exposure, favorites,
 * viewing history) and its server playback progress. Every step is given that account and
 * deletes only what it names; each checks the account is still the one signed in before it
 * deletes, and each server request is sent only while it is. An account change stops the clear
 * with AccountChangedError, before anything of the new account is touched.
 */
export const clearAccountUserData = async (bucket: AccountBucket): Promise<void> => {
  // Writes of every category stay held back until this device's copies are gone too.
  const end = bucket.digest !== null ? beginClearing(bucket.token, ACCOUNT_SYNC_CATEGORIES) : null;
  try {
    await eraseAccountUserData(bucket);
    clearBrowserReleaseFollowing(bucket);
    clearBrowserRecommendationFeedback(bucket);
    clearRecommendationExposure(bucket);
    // Core's favorites and history went with the erase: only this browser's copies remain.
    await clearFavorites(bucket, { core: false });
    await clearAllPlaybackProgress(bucket);
    ensureBucketCurrent(bucket);
    // This tab's caches, not kept per account.
    sessionStorage.removeItem('userHistoryCache');
    sessionStorage.removeItem('foreverHistoryCache');
    await clearViewingHistoryOf(bucket, { core: false });
    ensureBucketCurrent(bucket);
  } finally {
    end?.();
  }
};
