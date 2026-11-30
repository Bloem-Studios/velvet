import { useCallback, useEffect, useRef, useState } from 'react';

import type { PlaybackTimedActionResource, TimedActionAxis } from '../../platform/velvet/generated';
import {
  createTimedActionDeviceLink,
  getPlaybackSessionManifest,
} from '../../platform/velvet/timedActionsSdk';
import { readDeviceTuning, readDriverSettings, withDeviceTuning } from './deviceSettings';
import { loadTimedActionChoices, saveTimedActionChoice } from './variantChoices';
import {
  acknowledged,
  loadTimedActionTracks,
  selectTimedActionResources,
  selectedTimedActionPlugin,
  SETUP_TIMEOUT_MS,
  TimedActionPlaybackController,
  timedActionVariantKey,
  type TimedActionDriver,
  type TimedActionPluginDescriptor,
} from './timedActionPlugin';
import './drivers';

export type TimedActionStatus = 'idle' | 'connecting' | 'active' | 'held' | 'error';

export interface TimedActionVariantChoice {
  axis: TimedActionAxis;
  selected: string;
  options: { key: string; label: string }[];
}

export interface TimedActionPlaybackState {
  // A driver is chosen and the server allows interactive devices.
  available: boolean;
  // This player is on a playback session that can carry scripts.
  canConnect: boolean;
  status: TimedActionStatus;
  plugin?: TimedActionPluginDescriptor;
  variants: TimedActionVariantChoice[];
  connect(): void;
  stop(): void;
  chooseVariant(axis: TimedActionAxis, key: string): void;
}

const STREAM_TICK_MS = 50;
// Output stops on each of these; each held reason clears only on its own event.
const PAUSE_EVENTS = ['pause', 'ended'];
const HOLD_REASONS = {
  seeking: 'seeking',
  waiting: 'buffering',
  error: 'error',
  emptied: 'error',
} as const;
type HoldReason = (typeof HOLD_REASONS)[keyof typeof HOLD_REASONS];

const playbackSessionId = (source: string): string | null => {
  const match = source.match(/\/api\/v1\/playback-sessions\/([A-Za-z0-9-]+)\/master\.m3u8(?:\?|$)/);
  return match?.[1] ?? null;
};

const resourceId = (resource: PlaybackTimedActionResource): string =>
  resource.url.split('/').pop() ?? '';

const variantChoices = (
  resources: PlaybackTimedActionResource[],
  selected: PlaybackTimedActionResource[]
): TimedActionVariantChoice[] => {
  const choices: TimedActionVariantChoice[] = [];
  for (const active of selected) {
    const options = resources
      .filter((resource) => resource.axis === active.axis)
      .map((resource) => ({
        key: timedActionVariantKey(resource),
        label: resource.label || timedActionVariantKey(resource),
      }));
    if (options.length > 1) {
      choices.push({ axis: active.axis, selected: timedActionVariantKey(active), options });
    }
  }
  return choices;
};

export const useTimedActionPlugin = (
  video: HTMLVideoElement | null,
  source: string,
  enabled = true,
  // The canonical scene, so the viewer's variant choice is remembered.
  sceneId?: string
): TimedActionPlaybackState => {
  const [status, setStatus] = useState<TimedActionStatus>('idle');
  const [variants, setVariants] = useState<TimedActionVariantChoice[]>([]);
  const actions = useRef<{
    connect: () => void;
    choose: (axis: TimedActionAxis, key: string) => void;
  }>({ connect: () => undefined, choose: () => undefined });
  const plugin = enabled ? selectedTimedActionPlugin() : undefined;
  const sessionId = playbackSessionId(source);
  const available = Boolean(plugin);
  const canConnect = Boolean(plugin && sessionId && video);

  useEffect(() => {
    setStatus('idle');
    setVariants([]);
    if (!enabled) return;
    const activePlugin = selectedTimedActionPlugin();
    if (!video || !sessionId || !activePlugin) return;

    const abort = new AbortController();
    let controller: TimedActionPlaybackController | null = null;
    let driver: TimedActionDriver | null = null;
    let loading: Promise<void> | null = null;
    let connectionAbort: AbortController | null = null;
    let connectionGeneration = 0;
    let resources: PlaybackTimedActionResource[] = [];
    const chosen: Partial<Record<TimedActionAxis, string>> = {};
    let tick: ReturnType<typeof setInterval> | null = null;
    const held = new Set<HoldReason>();
    // The device may move only while playback is visibly running.
    const canMove = () =>
      !document.hidden && !video.paused && !video.ended && !video.seeking && held.size === 0;

    const report = (next: TimedActionStatus) => {
      if (!abort.signal.aborted) setStatus(next);
    };
    const stopTick = () => {
      if (tick) clearInterval(tick);
      tick = null;
    };
    const statusForController = (active: TimedActionPlaybackController) =>
      report(active.heldForRate ? 'held' : 'active');

    // Any failed or unacknowledged command ends output and drops the device.
    const emergencyStop = (failed: boolean) => {
      connectionGeneration += 1;
      connectionAbort?.abort();
      connectionAbort = null;
      loading = null;
      stopTick();
      const activeController = controller;
      const activeDriver = driver;
      controller = null;
      driver = null;
      void (activeController?.stop() ?? activeDriver?.stop() ?? Promise.resolve())
        .catch(() => undefined)
        .finally(() => activeDriver?.disconnect().catch(() => undefined));
      report(failed ? 'error' : 'idle');
    };
    const guard = (operation: Promise<void> | undefined) => {
      void operation?.catch((error: unknown) => {
        if (error instanceof DOMException && error.name === 'AbortError') return;
        if (!abort.signal.aborted) console.warn('Interactive output stopped', error);
        emergencyStop(true);
      });
    };

    const startTick = () => {
      stopTick();
      tick = setInterval(() => {
        if (controller && canMove()) guard(controller.sync(video.currentTime));
      }, STREAM_TICK_MS);
    };

    const startController = async (
      connectedDriver: TimedActionDriver,
      signal: AbortSignal,
      generation: number
    ) => {
      const selected = selectTimedActionResources(resources, chosen);
      const tracks = await loadTimedActionTracks(selected, signal);
      if (signal.aborted || generation !== connectionGeneration) return;
      const tuning = readDeviceTuning(activePlugin.id);
      const next = new TimedActionPlaybackController(connectedDriver, tracks, tuning.latencyMs);
      await next.prepare(signal);
      if (signal.aborted || generation !== connectionGeneration) {
        await next.stop().catch(() => undefined);
        return;
      }
      await next.setRate(video.playbackRate, video.currentTime);
      controller = next;
      if (!abort.signal.aborted) setVariants(variantChoices(resources, selected));
      if (canMove()) {
        await next.seek(video.currentTime);
        if (controller === next && canMove()) startTick();
      }
      statusForController(next);
    };

    const ensureLoaded = async () => {
      if (controller) return;
      if (loading) return loading;
      const generation = ++connectionGeneration;
      connectionAbort = new AbortController();
      const signal = connectionAbort.signal;
      report('connecting');
      loading = (async () => {
        let connectingDriver: TimedActionDriver | null = null;
        try {
          const manifest = await getPlaybackSessionManifest(sessionId, signal);
          if (manifest.status !== 'ready' || manifest.timedActions.length === 0) {
            report('idle');
            return;
          }
          resources = manifest.timedActions;
          if (sceneId && resources.some((resource) => (resource.variant ?? '') !== '')) {
            const saved = await loadTimedActionChoices(sceneId, signal);
            for (const [axis, key] of Object.entries(saved)) {
              chosen[axis as TimedActionAxis] ??= key;
            }
          }
          if (signal.aborted || generation !== connectionGeneration) return;
          const raw = activePlugin.createDriver({
            settings: readDriverSettings(activePlugin),
            mintDeviceLink: (resource, linkSignal) =>
              createTimedActionDeviceLink(sessionId, resourceId(resource), linkSignal),
          });
          connectingDriver = withDeviceTuning(raw, readDeviceTuning(activePlugin.id));
          driver = connectingDriver;
          const connecting = connectingDriver;
          await acknowledged((child) => connecting.connect(child), signal, SETUP_TIMEOUT_MS);
          if (signal.aborted || generation !== connectionGeneration) return;
          await startController(connectingDriver, signal, generation);
        } catch (error) {
          if (generation === connectionGeneration) emergencyStop(!signal.aborted);
          else await connectingDriver?.disconnect().catch(() => undefined);
          throw error;
        } finally {
          if (
            generation !== connectionGeneration &&
            connectingDriver &&
            connectingDriver !== driver
          ) {
            await connectingDriver.stop().catch(() => undefined);
            await connectingDriver.disconnect().catch(() => undefined);
          }
          if (generation === connectionGeneration) {
            loading = null;
            connectionAbort = null;
          }
        }
      })();
      return loading;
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
    const resume = () => {
      if (!controller || !canMove()) return;
      guard(controller.seek(video.currentTime));
      startTick();
      statusForController(controller);
    };
    const hold = () => {
      stopTick();
      guard(controller?.pause());
    };
    const holdFor = (event: Event) => {
      held.add(HOLD_REASONS[event.type as keyof typeof HOLD_REASONS]);
      hold();
    };
    const onSeeked = () => {
      held.delete('seeking');
      resume();
    };
    const onPlaying = () => {
      held.delete('buffering');
      held.delete('error');
      resume();
    };
    const onTimeUpdate = () => {
      if (controller && canMove()) guard(controller.sync(video.currentTime));
    };
    const onRateChange = () => {
      const active = controller;
      if (!active) return;
      guard(
        active.setRate(video.playbackRate, video.currentTime).then(() => {
          if (!active.heldForRate) resume();
          statusForController(active);
        })
      );
    };
    const onVisibility = () => {
      if (document.hidden) hold();
      else resume();
    };
    const onEmergencyStop = () => emergencyStop(false);

    actions.current = {
      connect: onConnect,
      choose: (axis, key) => {
        chosen[axis] = key;
        if (sceneId) void saveTimedActionChoice(sceneId, axis, key);
        const activeDriver = driver;
        const previous = controller;
        if (!activeDriver || !previous) return;
        controller = null;
        stopTick();
        const generation = ++connectionGeneration;
        connectionAbort = new AbortController();
        const signal = connectionAbort.signal;
        report('connecting');
        guard(
          previous.stop().then(() => {
            driver = activeDriver;
            return startController(activeDriver, signal, generation);
          })
        );
      },
    };

    video.addEventListener('play', resume);
    video.addEventListener('playing', onPlaying);
    video.addEventListener('seeked', onSeeked);
    video.addEventListener('timeupdate', onTimeUpdate);
    video.addEventListener('ratechange', onRateChange);
    for (const event of PAUSE_EVENTS) video.addEventListener(event, hold);
    for (const event of Object.keys(HOLD_REASONS)) video.addEventListener(event, holdFor);
    document.addEventListener('visibilitychange', onVisibility);
    window.addEventListener('pagehide', onEmergencyStop);
    window.addEventListener('velvet:interactive-connect', onConnect);
    window.addEventListener('velvet:interactive-emergency-stop', onEmergencyStop);
    return () => {
      abort.abort();
      video.removeEventListener('play', resume);
      video.removeEventListener('playing', onPlaying);
      video.removeEventListener('seeked', onSeeked);
      video.removeEventListener('timeupdate', onTimeUpdate);
      video.removeEventListener('ratechange', onRateChange);
      for (const event of PAUSE_EVENTS) video.removeEventListener(event, hold);
      for (const event of Object.keys(HOLD_REASONS)) video.removeEventListener(event, holdFor);
      document.removeEventListener('visibilitychange', onVisibility);
      window.removeEventListener('pagehide', onEmergencyStop);
      window.removeEventListener('velvet:interactive-connect', onConnect);
      window.removeEventListener('velvet:interactive-emergency-stop', onEmergencyStop);
      actions.current = { connect: () => undefined, choose: () => undefined };
      emergencyStop(false);
    };
  }, [enabled, sessionId, video, sceneId]);

  const connect = useCallback(() => actions.current.connect(), []);
  // The stop reaches every player and listener, like a remote's stop button.
  const stop = useCallback(
    () => window.dispatchEvent(new CustomEvent('velvet:interactive-emergency-stop')),
    []
  );
  const chooseVariant = useCallback(
    (axis: TimedActionAxis, key: string) => actions.current.choose(axis, key),
    []
  );
  return { available, canConnect, status, plugin, variants, connect, stop, chooseVariant };
};
