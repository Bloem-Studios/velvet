export const PLAYBACK_MODULE_NAME = 'playback';

export {
  createPlaybackProgressStore,
  type PlaybackProgress,
  type PlaybackProgressStore,
} from '../../hooks/playbackProgressStore';
export { useContinueWatching } from '../../hooks/usePlaybackProgress';
export { getPlaybackProgressClearedEventName } from '../../utils/playbackUtils';
