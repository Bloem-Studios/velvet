import {
  listPlaybackTargets as sdkListTargets,
  listExternalPlayback as sdkListExternal,
  createExternalPlayback as sdkCreate,
  revokeExternalPlayback as sdkRevoke,
  type ExternalPlaybackRequest,
} from './generated';
import { callVelvetSdk, compatibleVelvetSignal } from './sdkTransport';

export type { ExternalPlayback, ExternalPlaybackRequest, PlaybackTarget } from './generated';

export const listPlaybackTargets = async (signal?: AbortSignal) =>
  (
    await callVelvetSdk(() =>
      sdkListTargets({ signal: compatibleVelvetSignal(signal), throwOnError: true })
    )
  ).items;

export const createExternalPlayback = (sceneId: string, body: ExternalPlaybackRequest) =>
  callVelvetSdk(() => sdkCreate({ path: { sceneId }, body, throwOnError: true }));

export const listExternalPlayback = async (signal?: AbortSignal) =>
  (
    await callVelvetSdk(() =>
      sdkListExternal({ signal: compatibleVelvetSignal(signal), throwOnError: true })
    )
  ).items;

export const revokeExternalPlayback = (grantId: string) =>
  callVelvetSdk(() => sdkRevoke({ path: { grantId }, throwOnError: true }));
