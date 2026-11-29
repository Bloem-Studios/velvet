import {
  createTimedActionDeviceLink as sdkCreateTimedActionDeviceLink,
  deleteRenditionTimedAction as sdkDeleteRenditionTimedAction,
  getPlaybackSessionManifest as sdkGetPlaybackSessionManifest,
  listTimedActionCandidates as sdkListTimedActionCandidates,
  listRenditionTimedActions as sdkListRenditionTimedActions,
  setRenditionTimedAction as sdkSetRenditionTimedAction,
  type PlaybackSessionManifest,
  type RenditionTimedAction,
  type SetRenditionTimedActionRequest,
  type TimedActionAxis,
  type TimedActionCandidate,
  type TimedActionDeviceLink,
} from './generated';
import {
  callVelvetSdk as callSdk,
  compatibleVelvetSignal as compatibleSignal,
} from './sdkTransport';

export type {
  PlaybackSessionManifest,
  RenditionTimedAction,
  SetRenditionTimedActionRequest,
  TimedActionAxis,
  TimedActionCandidate,
  TimedActionDeviceLink,
};

export const listTimedActionCandidates = async (
  libraryId: string,
  signal?: AbortSignal
): Promise<TimedActionCandidate[]> => {
  const result = await callSdk(() =>
    sdkListTimedActionCandidates({
      path: { libraryId },
      signal: compatibleSignal(signal),
      throwOnError: true,
    })
  );
  return result.items;
};

export const listRenditionTimedActions = async (
  libraryId: string,
  renditionId: string,
  signal?: AbortSignal
): Promise<RenditionTimedAction[]> => {
  const result = await callSdk(() =>
    sdkListRenditionTimedActions({
      path: { libraryId, renditionId },
      signal: compatibleSignal(signal),
      throwOnError: true,
    })
  );
  return result.items;
};

export const setRenditionTimedAction = (
  libraryId: string,
  renditionId: string,
  body: SetRenditionTimedActionRequest
): Promise<RenditionTimedAction> =>
  callSdk(() =>
    sdkSetRenditionTimedAction({ path: { libraryId, renditionId }, body, throwOnError: true })
  );

export const deleteRenditionTimedAction = (
  libraryId: string,
  renditionId: string,
  axis: TimedActionAxis,
  variant?: string
): Promise<void> =>
  callSdk(() =>
    sdkDeleteRenditionTimedAction({
      path: { libraryId, renditionId, axis },
      query: variant === undefined ? undefined : { variant },
      throwOnError: true,
    })
  );

// A short-lived link a device can fetch one session script from.
export const createTimedActionDeviceLink = (
  sessionId: string,
  resourceId: string,
  signal?: AbortSignal
): Promise<TimedActionDeviceLink> =>
  callSdk(() =>
    sdkCreateTimedActionDeviceLink({
      path: { sessionId, resourceId },
      signal: compatibleSignal(signal),
      throwOnError: true,
    })
  );

export const getPlaybackSessionManifest = (
  sessionId: string,
  signal?: AbortSignal
): Promise<PlaybackSessionManifest> =>
  callSdk(() =>
    sdkGetPlaybackSessionManifest({
      path: { sessionId },
      signal: compatibleSignal(signal),
      throwOnError: true,
    })
  );
