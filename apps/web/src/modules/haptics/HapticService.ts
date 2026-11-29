/**
 * Haptic Service
 *
 * Coordinates Handy and Lovense haptic devices for synchronized funscript
 * playback alongside an HTML video element. Handles auto-reconnection from
 * saved credentials, funscript loading, and video event synchronization.
 */

import { HandyDevice, type HandyConnectionState, type HandyDeviceInfo } from './HandyDevice';
import {
  LovenseDevice,
  type LovenseConnectionState,
  type LovenseConfig,
  type LovenseToy,
} from './LovenseDevice';

export interface HapticState {
  handy: { connected: boolean; state: HandyConnectionState; deviceInfo: HandyDeviceInfo | null };
  lovense: { connected: boolean; state: LovenseConnectionState; toys: LovenseToy[] };
  funscriptLoaded: boolean;
  syncing: boolean;
}

type StateChangeCallback = (state: HapticState) => void;

export class HapticService {
  handyDevice: HandyDevice;
  lovenseDevice: LovenseDevice;

  private funscriptActions: Array<{ at: number; pos: number }> = [];
  private funscriptLoaded = false;
  private scriptGeneration = 0;
  private scriptAbort: AbortController | null = null;
  private syncing = false;
  private syncVideoElement: HTMLVideoElement | null = null;
  private syncAbort: AbortController | null = null;
  private syncInterval: number | null = null;
  private listeners: StateChangeCallback[] = [];

  private boundHandlers: {
    play: () => void;
    pause: () => void;
    seeked: () => void;
    ended: () => void;
  };

  constructor() {
    this.handyDevice = new HandyDevice();
    this.lovenseDevice = new LovenseDevice();

    this.boundHandlers = {
      play: this.handlePlay.bind(this),
      pause: this.handlePause.bind(this),
      seeked: this.handleSeeked.bind(this),
      ended: this.handleEnded.bind(this),
    };

    // Attempt auto-reconnect from saved credentials.
    const savedHandyKey = this.handyDevice.getConnectionKey();
    if (savedHandyKey) {
      this.handyDevice
        .connect(savedHandyKey)
        .then(() => {
          this.notifyStateChange();
        })
        .catch(() => {});
    }

    const savedLovenseConfig = this.lovenseDevice.getConfig();
    if (savedLovenseConfig) {
      this.lovenseDevice
        .connect(savedLovenseConfig)
        .then(() => {
          this.notifyStateChange();
        })
        .catch(() => {});
    }
  }

  /** Connect a Handy device by connection key. */
  async connectHandy(key: string): Promise<boolean> {
    const result = await this.handyDevice.connect(key);
    this.notifyStateChange();
    return result;
  }

  /** Connect a Lovense device by local API config. */
  async connectLovense(config: LovenseConfig): Promise<boolean> {
    const result = await this.lovenseDevice.connect(config);
    this.notifyStateChange();
    return result;
  }

  /** Disconnect both devices and stop sync. */
  disconnectAll(): void {
    this.clearFunscript();
    this.handyDevice.disconnect();
    this.lovenseDevice.disconnect();
    this.notifyStateChange();
  }

  /**
   * Load a funscript for the given scene from the server.
   * Sets up the funscript on any connected devices.
   */
  async loadFunscript(sceneId: string): Promise<boolean> {
    this.clearFunscript();
    const generation = ++this.scriptGeneration;
    const controller = new AbortController();
    this.scriptAbort = controller;
    try {
      const response = await fetch(`/deovr/funscript/${sceneId}`, { signal: controller.signal });
      if (!response.ok) {
        return false;
      }

      const data = await response.json();
      if (generation !== this.scriptGeneration) return false;
      const actions: Array<{ at: number; pos: number }> = data.actions ?? data;
      this.funscriptActions = actions;

      // Do not announce readiness while the old device script can still be
      // active. Device queues keep setup and stop in transport order.
      const setups: Promise<boolean>[] = [];
      if (this.handyDevice.isConnected()) {
        setups.push(this.handyDevice.setupFunscript(actions, controller.signal));
      }
      if (this.lovenseDevice.isConnected()) {
        setups.push(this.lovenseDevice.setupPattern(actions, controller.signal));
      }
      const ready = await Promise.all(setups);
      if (generation !== this.scriptGeneration || ready.some((success) => !success)) return false;

      this.funscriptLoaded = true;
      this.notifyStateChange();
      return true;
    } catch {
      return false;
    }
  }

  /** Clear the loaded funscript data. */
  clearFunscript(): void {
    this.scriptGeneration += 1;
    this.scriptAbort?.abort();
    this.scriptAbort = null;
    this.funscriptActions = [];
    this.funscriptLoaded = false;
    this.stopSync();
    this.notifyStateChange();
  }

  /**
   * Start synchronizing haptic devices with a video element.
   * Attaches event listeners for play, pause, seeked, and ended events.
   */
  startSync(videoElement: HTMLVideoElement): void {
    if (this.syncVideoElement === videoElement) return;
    if (this.syncVideoElement) this.stopSync();
    this.syncVideoElement = videoElement;
    this.syncAbort = new AbortController();
    this.syncing = true;

    videoElement.addEventListener('play', this.boundHandlers.play);
    videoElement.addEventListener('pause', this.boundHandlers.pause);
    videoElement.addEventListener('seeked', this.boundHandlers.seeked);
    videoElement.addEventListener('ended', this.boundHandlers.ended);

    // Periodic drift correction every 5 seconds.
    this.syncInterval = window.setInterval(() => {
      if (this.funscriptLoaded && this.syncVideoElement && !this.syncVideoElement.paused) {
        const currentTimeMs = this.syncVideoElement.currentTime * 1000;
        if (this.handyDevice.isConnected()) {
          this.handyDevice.syncPlayback(currentTimeMs, this.syncAbort?.signal).catch(() => {});
        }
      }
    }, 5000);

    if (!videoElement.paused) this.handlePlay();
    this.notifyStateChange();
  }

  /** Stop synchronizing with the video element. */
  stopSync(): void {
    this.syncAbort?.abort();
    this.syncAbort = null;
    if (this.syncVideoElement) {
      this.syncVideoElement.removeEventListener('play', this.boundHandlers.play);
      this.syncVideoElement.removeEventListener('pause', this.boundHandlers.pause);
      this.syncVideoElement.removeEventListener('seeked', this.boundHandlers.seeked);
      this.syncVideoElement.removeEventListener('ended', this.boundHandlers.ended);
      this.syncVideoElement = null;
    }

    if (this.syncInterval !== null) {
      clearInterval(this.syncInterval);
      this.syncInterval = null;
    }

    // Stop devices.
    if (this.handyDevice.isConnected()) {
      this.handyDevice.stopPlayback().catch(() => {});
    }
    if (this.lovenseDevice.isConnected()) {
      this.lovenseDevice.stopPattern().catch(() => {});
    }

    this.syncing = false;
    this.notifyStateChange();
  }

  /** Build and return the current haptic state. */
  getState(): HapticState {
    return {
      handy: {
        connected: this.handyDevice.isConnected(),
        state: this.handyDevice.state,
        deviceInfo: this.handyDevice.deviceInfo,
      },
      lovense: {
        connected: this.lovenseDevice.isConnected(),
        state: this.lovenseDevice.getState(),
        toys: this.lovenseDevice.getToys(),
      },
      funscriptLoaded: this.funscriptLoaded,
      syncing: this.syncing,
    };
  }

  /** Subscribe to state changes. Returns an unsubscribe function. */
  onStateChange(cb: StateChangeCallback): () => void {
    this.listeners.push(cb);
    return () => {
      this.listeners = this.listeners.filter((l) => l !== cb);
    };
  }

  /** Full cleanup — disconnect devices, stop sync, remove listeners. */
  dispose(): void {
    this.clearFunscript();
    this.handyDevice.dispose();
    this.lovenseDevice.dispose();
    this.funscriptActions = [];
    this.funscriptLoaded = false;
    this.listeners = [];
  }

  // ---------------------------------------------------------------------------
  // Private event handlers
  // ---------------------------------------------------------------------------

  private handlePlay(): void {
    if (!this.funscriptLoaded) return;
    const timeMs = (this.syncVideoElement?.currentTime ?? 0) * 1000;
    if (this.handyDevice.isConnected()) {
      this.handyDevice.startPlayback(timeMs, this.syncAbort?.signal).catch(() => {});
    }
    if (this.lovenseDevice.isConnected()) {
      this.lovenseDevice.startPattern(timeMs, this.syncAbort?.signal).catch(() => {});
    }
  }

  private handlePause(): void {
    this.syncAbort?.abort();
    this.syncAbort = new AbortController();
    if (this.handyDevice.isConnected()) {
      this.handyDevice.pausePlayback(this.syncAbort.signal).catch(() => {});
    }
    if (this.lovenseDevice.isConnected()) {
      this.lovenseDevice.stopPattern().catch(() => {});
    }
  }

  private handleSeeked(): void {
    if (!this.funscriptLoaded || !this.syncVideoElement) return;
    const currentTimeMs = this.syncVideoElement.currentTime * 1000;
    if (this.handyDevice.isConnected()) {
      this.handyDevice.syncPlayback(currentTimeMs, this.syncAbort?.signal).catch(() => {});
    }
  }

  private handleEnded(): void {
    this.syncAbort?.abort();
    this.syncAbort = new AbortController();
    if (this.handyDevice.isConnected()) {
      this.handyDevice.stopPlayback().catch(() => {});
    }
    if (this.lovenseDevice.isConnected()) {
      this.lovenseDevice.stopPattern().catch(() => {});
    }
  }

  private notifyStateChange(): void {
    const state = this.getState();
    for (const listener of this.listeners) {
      listener(state);
    }
  }
}
