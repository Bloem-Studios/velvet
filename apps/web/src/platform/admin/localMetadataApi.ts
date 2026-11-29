import {
  importLocalSceneMetadata,
  type LocalMetadataRequest,
  type LocalMetadataResult,
} from '../velvet/generated';
import { callVelvetSdk } from '../velvet/sdkTransport';
export type { LocalMetadataResult };
export const importLocalMetadata = (
  libraryId: string,
  sceneId: string,
  body: LocalMetadataRequest
): Promise<LocalMetadataResult> =>
  callVelvetSdk(() =>
    importLocalSceneMetadata({ path: { libraryId, sceneId }, body, throwOnError: true })
  );
