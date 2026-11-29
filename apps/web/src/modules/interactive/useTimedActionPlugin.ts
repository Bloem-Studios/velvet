import { useEffect } from 'react';

import { getPlaybackSessionManifest } from '../../platform/velvet/timedActionsSdk';
import {
  loadTimedActionTracks,
  selectedTimedActionPlugin,
  TimedActionPlaybackController,
} from './timedActionPlugin';

const playbackSessionId = (source: string): string | null => {
  const match = source.match(/\/api\/v1\/playback-sessions\/([A-Za-z0-9-]+)\/master\.m3u8(?:\?|$)/);
  return match?.[1] ?? null;
};

export const useTimedActionPlugin = (
  video: HTMLVideoElement | null,
  source: string,
  enabled = true
): void => {
  useEffect(() => {
    if (!enabled) return;
    const sessionId = playbackSessionId(source);
    const plugin = selectedTimedActionPlugin();
    if (!video || !sessionId || !plugin) return;

    const abort = new AbortController();
    let controller: TimedActionPlaybackController | null = null;
    let driver: ReturnType<typeof plugin.createDriver> | null = null;
    let loading: Promise<void> | null = null;
    let connectionAbort: AbortController | null = null;
    let connectionGeneration = 0;

    const ensureLoaded = async () => {
      if (controller) return;
      if (loading) return loading;
      const generation = ++connectionGeneration;
      connectionAbort = new AbortController();
      const signal = connectionAbort.signal;
      loading = (async () => {
        let connectingDriver: ReturnType<typeof plugin.createDriver> | null = null;
        let nextController: TimedActionPlaybackController | null = null;
        try {
          const manifest = await getPlaybackSessionManifest(sessionId, signal);
          if (manifest.status !== 'ready' || manifest.timedActions.length === 0) return;
          const tracks = await loadTimedActionTracks(manifest.timedActions, signal);
          if (signal.aborted || generation !== connectionGeneration) return;
          connectingDriver = plugin.createDriver();
          driver = connectingDriver;
          await connectingDriver.connect(signal);
          if (signal.aborted || generation !== connectionGeneration) return;
          nextController = new TimedActionPlaybackController(connectingDriver, tracks);
          controller = nextController;
          await nextController.seek(video.currentTime);
        } catch (error) {
          await nextController?.stop().catch(() => undefined);
          if (!nextController) await connectingDriver?.stop().catch(() => undefined);
          await connectingDriver?.disconnect().catch(() => undefined);
          if (generation === connectionGeneration) {
            controller = null;
            driver = null;
          }
          throw error;
        } finally {
          if (
            (signal.aborted || generation !== connectionGeneration) &&
            connectingDriver &&
            connectingDriver === driver
          ) {
            await nextController?.stop().catch(() => undefined);
            if (!nextController) await connectingDriver.stop().catch(() => undefined);
            await connectingDriver.disconnect().catch(() => undefined);
            if (connectingDriver === driver) driver = null;
            if (nextController === controller) controller = null;
          }
        }
      })();
      try {
        await loading;
      } finally {
        if (generation === connectionGeneration) {
          loading = null;
          connectionAbort = null;
        }
      }
    };

    const onConnect = () => {
      void ensureLoaded().catch((error: unknown) => {
        if (
          !abort.signal.aborted &&
          !(error instanceof DOMException && error.name === 'AbortError')
        )
          console.warn('Interactive plugin could not start', error);
      });
    };
    const onPlay = () => void controller?.seek(video.currentTime);
    const onTimeUpdate = () => {
      void controller?.sync(video.currentTime).catch((error: unknown) => {
        console.warn('Interactive plugin synchronization stopped', error);
        void controller?.stop();
      });
    };
    const onSeek = () => void controller?.seek(video.currentTime);
    const onPause = () => void controller?.pause();
    const onVisibility = () => {
      if (document.hidden) void controller?.pause();
      else void controller?.seek(video.currentTime);
    };
    const onEmergencyStop = () => {
      connectionGeneration += 1;
      connectionAbort?.abort();
      connectionAbort = null;
      loading = null;
      const activeController = controller;
      const activeDriver = driver;
      controller = null;
      driver = null;
      void activeController?.stop().finally(() => activeDriver?.disconnect());
      if (!activeController) void activeDriver?.disconnect();
    };

    video.addEventListener('play', onPlay);
    video.addEventListener('timeupdate', onTimeUpdate);
    video.addEventListener('seeking', onSeek);
    for (const event of ['pause', 'waiting', 'ended', 'error'])
      video.addEventListener(event, onPause);
    document.addEventListener('visibilitychange', onVisibility);
    window.addEventListener('velvet:interactive-connect', onConnect);
    window.addEventListener('velvet:interactive-emergency-stop', onEmergencyStop);
    return () => {
      abort.abort();
      connectionGeneration += 1;
      connectionAbort?.abort();
      video.removeEventListener('play', onPlay);
      video.removeEventListener('timeupdate', onTimeUpdate);
      video.removeEventListener('seeking', onSeek);
      for (const event of ['pause', 'waiting', 'ended', 'error'])
        video.removeEventListener(event, onPause);
      document.removeEventListener('visibilitychange', onVisibility);
      window.removeEventListener('velvet:interactive-connect', onConnect);
      window.removeEventListener('velvet:interactive-emergency-stop', onEmergencyStop);
      void controller?.stop().finally(() => driver?.disconnect());
    };
  }, [enabled, source, video]);
};
