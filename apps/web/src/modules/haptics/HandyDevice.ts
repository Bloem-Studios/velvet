/**
 * Handy Device
 *
 * Integrates with the Handy REST API v3 for synced funscript playback over
 * HSSP (Handy Sync Stream Protocol). The user pairs their device once by
 * providing a connection key; subsequent sessions restore it from localStorage.
 *
 * All public methods swallow errors so a Handy failure never crashes the
 * session — failures are logged as warnings and the caller can check
 * `isConnected()` to decide whether to surface UI feedback.
 */

const HANDY_API_BASE = 'https://www.handyfeeling.com/api/handy-rest/v3';
const STORAGE_KEY = 'xr-handy-connection-key';

/** Lifecycle states for the Handy connection. */
export type HandyConnectionState = 'disconnected' | 'connecting' | 'connected' | 'error';

/** Basic device metadata returned by GET /info. */
export interface HandyDeviceInfo {
  firmwareVersion: string;
  hardwareModel: string;
  connected: boolean;
}

// ---------------------------------------------------------------------------
// Internal response shapes (only the fields we care about)
// ---------------------------------------------------------------------------

interface InfoResponse {
  fwVersion?: string;
  hwModel?: string;
  connected?: boolean;
  error?: string;
}

interface TimeResponse {
  server_time?: number;
  rtd?: number;
  clock_offset?: number;
  error?: string;
}

interface ApiResponse {
  result?: unknown;
  error?: string;
}

// ---------------------------------------------------------------------------

export class HandyDevice {
  state: HandyConnectionState = 'disconnected';
  deviceInfo: HandyDeviceInfo | null = null;

  private connectionKey: string = '';
  private clockOffset: number = 0; // ms offset between server and local clock
  private lastSyncTime: number = 0;
  private connectionGeneration = 0;
  private commands: Promise<void> = Promise.resolve();

  // ---------------------------------------------------------------------------
  // Public API
  // ---------------------------------------------------------------------------

  /** Return the saved connection key from localStorage, or an empty string. */
  getConnectionKey(): string {
    return localStorage.getItem(STORAGE_KEY) ?? '';
  }

  /**
   * Persist the key, probe GET /info to verify the device is reachable, then
   * calculate the server clock offset.  Returns true on success.
   */
  async connect(connectionKey: string): Promise<boolean> {
    const generation = ++this.connectionGeneration;
    this.connectionKey = connectionKey;
    localStorage.setItem(STORAGE_KEY, connectionKey);
    this.state = 'connecting';

    try {
      // Verify device is online
      const controller = new AbortController();
      const timeout = setTimeout(() => controller.abort(), 10_000);

      let infoRaw: InfoResponse;
      try {
        const res = await fetch(`${HANDY_API_BASE}/info`, {
          headers: { 'X-Connection-Key': this.connectionKey },
          signal: controller.signal,
        });
        infoRaw = (await res.json()) as InfoResponse;
      } finally {
        clearTimeout(timeout);
      }

      if (generation !== this.connectionGeneration) return false;
      if (infoRaw.error) throw new Error(infoRaw.error);

      this.deviceInfo = {
        firmwareVersion: infoRaw.fwVersion ?? 'unknown',
        hardwareModel: infoRaw.hwModel ?? 'unknown',
        connected: infoRaw.connected ?? true,
      };

      // Calculate clock offset for sync accuracy
      const timeRaw = await this.request<TimeResponse>(
        'GET',
        '/device/time',
        undefined,
        connectionKey
      );
      if (generation !== this.connectionGeneration) return false;
      this.clockOffset = timeRaw.clock_offset ?? 0;

      this.state = 'connected';
      return true;
    } catch (err) {
      if (generation !== this.connectionGeneration) return false;
      console.warn('[HandyDevice] connect failed:', err);
      this.state = 'error';
      return false;
    }
  }

  /** Tear down any active HSSP session and reset local state. */
  disconnect(): void {
    if (this.isConnected()) {
      void this.stopPlayback();
    }
    this.connectionGeneration += 1;
    this.state = 'disconnected';
    this.deviceInfo = null;
  }

  /** True when the device is fully connected and ready. */
  isConnected(): boolean {
    return this.state === 'connected';
  }

  /**
   * Switch the device to HSSP mode and upload the funscript action list
   * directly (no external URL required).
   */
  async setupFunscript(
    actions: Array<{ at: number; pos: number }>,
    signal?: AbortSignal
  ): Promise<boolean> {
    if (!this.isConnected()) return false;
    let ready = false;
    try {
      await this.enqueue(async (key, current) => {
        if (signal?.aborted) return;
        await this.request('PUT', '/mode2', { mode: 1 }, key);
        if (!current() || signal?.aborted) return;
        await this.request('PUT', '/hssp/setup', { actions }, key);
        ready = current() && !signal?.aborted;
      });
      return ready;
    } catch (err) {
      console.warn('[HandyDevice] setupFunscript failed:', err);
      return false;
    }
  }

  /** Begin HSSP playback, optionally seeking to a start position in the video. */
  async startPlayback(videoTimeMs: number = 0, signal?: AbortSignal): Promise<void> {
    if (!this.isConnected()) return;
    try {
      await this.enqueue(async (key) => {
        if (!signal?.aborted)
          await this.request('PUT', '/hssp/start', { sync_target_time: videoTimeMs }, key);
      });
    } catch (err) {
      console.warn('[HandyDevice] startPlayback failed:', err);
    }
  }

  /** Pause HSSP playback without resetting position. */
  async pausePlayback(signal?: AbortSignal): Promise<void> {
    if (!this.isConnected()) return;
    try {
      await this.enqueue(async (key) => {
        if (!signal?.aborted) await this.request('PUT', '/hssp/pause', undefined, key);
      });
    } catch (err) {
      console.warn('[HandyDevice] pausePlayback failed:', err);
    }
  }

  /** Resume a previously paused HSSP session. */
  async resumePlayback(): Promise<void> {
    if (!this.isConnected()) return;
    try {
      await this.enqueue((key) => this.request('PUT', '/hssp/resume', undefined, key));
    } catch (err) {
      console.warn('[HandyDevice] resumePlayback failed:', err);
    }
  }

  /** Fully stop HSSP playback, ordered after already-issued commands. */
  async stopPlayback(): Promise<void> {
    if (!this.isConnected()) return;
    try {
      await this.enqueue(async (key) => {
        await this.request('PUT', '/hssp/stop', undefined, key);
      }, true);
    } catch (err) {
      console.warn('[HandyDevice] stopPlayback failed:', err);
    }
  }

  /**
   * Drift-correct the device against the current video position.
   * Throttled to at most once per 2 seconds to avoid hammering the API.
   */
  async syncPlayback(videoTimeMs: number, signal?: AbortSignal): Promise<void> {
    if (!this.isConnected()) return;
    try {
      await this.enqueue(async (key, current) => {
        if (signal?.aborted) return;
        const now = Date.now();
        if (now - this.lastSyncTime < 2_000) return;
        await this.request(
          'PUT',
          '/hssp/sync',
          {
            sync_target_time: now + this.clockOffset,
            sync_play_time: videoTimeMs,
          },
          key
        );
        if (current()) this.lastSyncTime = now;
      });
    } catch (err) {
      console.warn('[HandyDevice] syncPlayback failed:', err);
    }
  }

  /** Stop HSSP if active and reset all state. */
  dispose(): void {
    this.disconnect();
    this.clockOffset = 0;
    this.lastSyncTime = 0;
  }

  // ---------------------------------------------------------------------------
  // Private helpers
  // ---------------------------------------------------------------------------

  private enqueue(
    operation: (key: string, current: () => boolean) => Promise<unknown>,
    cleanup = false
  ): Promise<void> {
    const generation = this.connectionGeneration;
    const key = this.connectionKey;
    const current = () => generation === this.connectionGeneration;
    const command = this.commands.then(async () => {
      if (cleanup || current()) await operation(key, current);
    });
    this.commands = command.catch(() => {});
    return command;
  }

  /**
   * Thin fetch wrapper that attaches the connection key header, parses JSON,
   * and throws on API-level errors.  Returns the `result` field of the
   * response envelope (or the whole body if there is no `result` key).
   */
  private async request<T = ApiResponse>(
    method: string,
    path: string,
    body?: Record<string, unknown>,
    connectionKey = this.connectionKey
  ): Promise<T> {
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 10_000);
    try {
      const res = await fetch(`${HANDY_API_BASE}${path}`, {
        method,
        headers: {
          'X-Connection-Key': connectionKey,
          'Content-Type': 'application/json',
        },
        body: body !== undefined ? JSON.stringify(body) : undefined,
        signal: controller.signal,
      });

      const json = (await res.json()) as ApiResponse & T;

      if (json.error) {
        throw new Error(`[HandyDevice] API error on ${method} ${path}: ${json.error}`);
      }

      return (json.result !== undefined ? json.result : json) as T;
    } finally {
      clearTimeout(timeout);
    }
  }
}
