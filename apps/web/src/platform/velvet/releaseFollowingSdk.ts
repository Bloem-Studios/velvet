import {
  getReleaseFollowing,
  updateReleaseFollowing,
  getJavdbPerformerReleases,
  type ReleaseFollowingRequest,
} from './generated';
import { callVelvetSdk } from './sdkTransport';
import { captureAccount } from '../../modules/user-data/accountSync';
export type {
  ReleaseFollow,
  ReleaseEntry,
  ReleaseInboxItem,
  ReleaseFollowing,
  ReleaseFollowingRequest,
} from './generated';
export const readCoreReleaseFollowing = () =>
  callVelvetSdk(() => getReleaseFollowing({ throwOnError: true }));
// An erase is the release-following clear: it sends no clear generation, names its account
// (expectedAccount) and is sent only while that account is current, and holds the category's
// writes back until the generation its answer reports is adopted. Follow, unfollow and state send
// the release_following generation (a clear made since refuses it: UserDataClearedError).
export const writeCoreReleaseFollowing = async (
  body: ReleaseFollowingRequest,
  account = captureAccount()
) => {
  const generations = await import('../../modules/user-data/clearGenerations');
  if (body.operation === 'erase')
    return generations.whileClearing(
      ['release_following'],
      ({ query, options }) =>
        callVelvetSdk(() =>
          updateReleaseFollowing({ body, query, ...options, throwOnError: true })
        ),
      account
    );
  // It names its account too (expectedAccount: Core refuses it for another one) and, like the
  // erase, is sent only while that account is current.
  return generations.withAccountBoundClearGeneration(
    'release_following',
    (query, options) =>
      callVelvetSdk(() => updateReleaseFollowing({ body, query, ...options, throwOnError: true })),
    account
  );
};
export const readJavdbPerformerReleases = (actorId: string) =>
  callVelvetSdk(() => getJavdbPerformerReleases({ path: { actorId }, throwOnError: true }));
