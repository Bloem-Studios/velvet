import { VelvetSdkError } from './velvetSdkError';

/**
 * The limit a write was refused at, when Core refused it because the account already holds as
 * many records as its collection allows (409 clip_limit_reached, saved_search_limit_reached);
 * otherwise undefined. Only that write was refused: the account's user data stays available.
 */
export const collectionLimit = (error: unknown, code: string): number | undefined => {
  if (!(error instanceof VelvetSdkError) || error.code !== code) return undefined;
  const limit = error.details?.limit;
  return typeof limit === 'number' && Number.isInteger(limit) && limit > 0 ? limit : undefined;
};
