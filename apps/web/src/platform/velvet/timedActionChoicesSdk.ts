import {
  deleteTimedActionChoice as sdkDeleteTimedActionChoice,
  getTimedActionChoices as sdkGetTimedActionChoices,
  putTimedActionChoice as sdkPutTimedActionChoice,
  type TimedActionAxis,
  type TimedActionChoice,
} from './generated';
import { VelvetSdkError } from './sdkTransport';
import {
  readForAccount,
  writeForAccount,
  type AccountCollectionGate,
} from './accountCollectionCalls';
import type { AccountToken } from '../../modules/user-data/accountState';

// The script variant a viewer picked per scene and axis. Core forwards these to the user-data
// plugin (home-rails.v9) and stores none of them. Writes send the settings clear generation.
export type { TimedActionChoice };

/** Whether the server stores choices for this person (user data on, plugin serves v9). */
export const timedActionChoicesAvailable = async (): Promise<boolean> => {
  const { readUserDataCapability, readUserDataStatus } = await import('./userDataCapability');
  try {
    if ((await readUserDataCapability()) !== true) return false;
    return (await readUserDataStatus())?.timedActionChoicesAvailable === true;
  } catch {
    return false;
  }
};

const gate: AccountCollectionGate = {
  available: timedActionChoicesAvailable,
  unavailable: () =>
    new VelvetSdkError(
      'Timed-action choices are unavailable.',
      'timed_action_choices_unavailable',
      {
        status: 503,
        method: 'GET',
      }
    ),
};

export const getTimedActionChoices = async (
  account: AccountToken,
  sceneId: string
): Promise<TimedActionChoice[]> =>
  (
    await readForAccount(account, gate, (options) =>
      sdkGetTimedActionChoices({ path: { sceneId }, ...options, throwOnError: true })
    )
  ).items;

export const putTimedActionChoice = (
  account: AccountToken,
  sceneId: string,
  axis: TimedActionAxis,
  variant: string
): Promise<TimedActionChoice> =>
  writeForAccount(account, gate, 'settings', (query, options) =>
    sdkPutTimedActionChoice({
      path: { sceneId, axis },
      query,
      body: { variant },
      ...options,
      throwOnError: true,
    })
  );

export const deleteTimedActionChoice = (
  account: AccountToken,
  sceneId: string,
  axis: TimedActionAxis
): Promise<void> =>
  writeForAccount(account, gate, 'settings', (query, options) =>
    sdkDeleteTimedActionChoice({ path: { sceneId, axis }, query, ...options, throwOnError: true })
  ).then(() => undefined);
