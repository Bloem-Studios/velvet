import { prioritizeSceneScrubbers } from './generated';
import { callVelvetSdk } from './sdkTransport';

/**
 * Asks Core to generate the pending scrubbers of scenes on screen ahead of its backlog.
 * Core only reorders work it already queued; it reports how many jobs moved.
 */
export const requestSceneScrubberPriority = (
  libraryId: string,
  sceneIds: string[],
  signal?: AbortSignal
) =>
  callVelvetSdk(() =>
    prioritizeSceneScrubbers({
      path: { libraryId },
      body: { sceneIds },
      signal,
      throwOnError: true,
    })
  );
