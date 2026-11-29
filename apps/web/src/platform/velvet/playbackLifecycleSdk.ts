import {
  getPlaybackSessionManifest as sdkGetPlaybackSessionManifest,
  recordPlaybackActivity as sdkRecordPlaybackActivity,
  type PlaybackActivity,
  type PlaybackActivityInput,
} from './generated';
import { callVelvetSdk as callSdk } from './sdkTransport';

export type { PlaybackActivity, PlaybackActivityInput };

export const getPlaybackActivity = async (
  sessionId: string
): Promise<PlaybackActivity | undefined> => {
  const manifest = await callSdk(() =>
    sdkGetPlaybackSessionManifest({ path: { sessionId }, throwOnError: true })
  );
  return manifest.activity;
};

export const recordPlaybackActivity = (
  sessionId: string,
  body: PlaybackActivityInput
): Promise<PlaybackActivity> =>
  callSdk(() => sdkRecordPlaybackActivity({ path: { sessionId }, body, throwOnError: true }));
