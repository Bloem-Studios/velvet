import {
  accountBoundOptions,
  callVelvetSdk,
  callVelvetSdkWithResponse,
  type VelvetSdkError,
  type VelvetSdkResponse,
} from './sdkTransport';
import type { AccountSyncCategory } from './offline/clearGenerations';
import {
  AccountChangedError,
  accountCurrent,
  type AccountToken,
} from '../../modules/user-data/accountState';
import type {
  ClearGenerationQuery,
  ClearRequestBinding,
} from '../../modules/user-data/clearGenerations';

/**
 * Calls of the account collections the server alone holds: saved searches and saved
 * clips. Each belongs to one signed-in account, the one the person acted as, captured
 * synchronously before any await (`token`), and is made only for it:
 *
 * - nothing is sent once that account stops being the current one here, however long the
 *   capability check before it takes; the request is bound to the account (checked in the very
 *   step that hands it to fetch) and aborts with it;
 * - a write names its account (expectedAccount) and sends that account's clear generation, so
 *   Core refuses it for another account (withAccountBoundClearGeneration);
 * - a read keeps an answer only when Core answered for that account (Velvet-Account), so one made
 *   for another account (a sign-in in another tab) is never shown.
 *
 * Any of those is AccountChangedError.
 */

/** Whether the server holds the collection for this person, and the error when it does not. */
export interface AccountCollectionGate {
  available: () => Promise<boolean>;
  unavailable: () => VelvetSdkError;
}

const loadGenerations = () => import('../../modules/user-data/clearGenerations');
const loadUserData = () => import('./userDataCapability');

// The account must be signed in and current before the capability check and again after it.
const admit = async (token: AccountToken, gate: AccountCollectionGate): Promise<void> => {
  if (!token.subject || !accountCurrent(token)) throw new AccountChangedError();
  const available = await gate.available();
  if (!accountCurrent(token)) throw new AccountChangedError();
  if (!available) throw gate.unavailable();
};

/** Reads the collection for `token`'s account (see above). */
export async function readForAccount<T>(
  token: AccountToken,
  gate: AccountCollectionGate,
  read: (options: ClearRequestBinding['options']) => Promise<VelvetSdkResponse<T>>
): Promise<T> {
  await admit(token, gate);
  const [{ withUserData }, generations] = await Promise.all([loadUserData(), loadGenerations()]);
  const bound = generations.accountBoundRequest(token);
  const { data, response } = await withUserData(() =>
    callVelvetSdkWithResponse(() => read(accountBoundOptions(bound)))
  );
  if (!accountCurrent(token) || !generations.answeredForAccount(token, response))
    throw new AccountChangedError();
  return data;
}

/** Writes `category` of the collection for `token`'s account (see above). */
export async function writeForAccount<T>(
  token: AccountToken,
  gate: AccountCollectionGate,
  category: AccountSyncCategory,
  send: (
    query: ClearGenerationQuery,
    options: ClearRequestBinding['options']
  ) => Promise<VelvetSdkResponse<T>>
): Promise<T> {
  await admit(token, gate);
  const [{ withUserData }, generations] = await Promise.all([loadUserData(), loadGenerations()]);
  return withUserData(() =>
    generations.withAccountBoundClearGeneration(
      category,
      (query, options) => callVelvetSdk(() => send(query, options)),
      token
    )
  );
}
