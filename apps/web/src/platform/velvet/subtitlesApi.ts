import { queryKeys } from '../query/keys';
import {
  listSceneSubtitles as list,
  attachSceneSubtitle as attach,
  deleteSceneSubtitle as remove,
  type AttachSceneSubtitleRequest,
} from './generated';
import { callVelvetSdk, compatibleVelvetSignal } from './sdkTransport';
export type { SceneSubtitle } from './generated';
export const subtitleKey = queryKeys.sceneSubtitles;
export const listSceneSubtitles = async (
  libraryId: string,
  sceneId: string,
  signal?: AbortSignal
) =>
  (
    await callVelvetSdk(() =>
      list({
        path: { libraryId, sceneId },
        signal: compatibleVelvetSignal(signal),
        throwOnError: true,
      })
    )
  ).items;
export const attachSceneSubtitle = (
  libraryId: string,
  sceneId: string,
  body: AttachSceneSubtitleRequest
) => callVelvetSdk(() => attach({ path: { libraryId, sceneId }, body, throwOnError: true }));
export const deleteSceneSubtitle = (libraryId: string, sceneId: string, subtitleId: string) =>
  callVelvetSdk(() => remove({ path: { libraryId, sceneId, subtitleId }, throwOnError: true }));
