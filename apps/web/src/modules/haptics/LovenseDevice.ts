/**
 * Lovense Device
 *
 * Integrates with the Lovense Standard API via HTTPS POST to the Lovense
 * Remote app running on the local network. Supports vibration commands for
 * standard toys (Lush, Hush, etc.) and position commands for stroker devices
 * (Solace Pro). PatternV2 enables pre-loaded funscript playback with
 * server-side timing.
 *
 * All public methods swallow errors so a Lovense failure never crashes the
 * session — failures are logged as warnings and the caller can check
 * `isConnected()` to decide whether to surface UI feedback.
 */

const STORAGE_KEY = 'xr-lovense-config';

export type LovenseConnectionState = 'disconnected' | 'connecting' | 'connected' | 'error';

export interface LovenseConfig {
  domain: string; // e.g., "192-168-1-44.lovense.club"
  httpsPort: string; // e.g., "34568"
  platform: string; // app name, e.g., "velvet"
}

export interface LovenseToy {
  id: string;
  name: string;
  type: string; // "lush", "max", "solace", etc.
  connected: boolean;
}

// ---------------------------------------------------------------------------
// Internal response shapes
// ---------------------------------------------------------------------------

interface LovenseResponse {
  code?: number;
  type?: string;
  data?: Record<string, unknown>;
}

// ---------------------------------------------------------------------------

export class LovenseDevice {
  private state: LovenseConnectionState = 'disconnected';
  private config: LovenseConfig | null = null;
  private toys: LovenseToy[] = [];
  private connectionGeneration = 0;
  private commands: Promise<void> = Promise.resolve();

  // ---------------------------------------------------------------------------
  // Public API
  // ---------------------------------------------------------------------------

  constructor() {
    // Restore config from localStorage if previously saved.
    try {
      const raw = localStorage.getItem(STORAGE_KEY);
      if (raw) {
        this.config = JSON.parse(raw) as LovenseConfig;
      }
    } catch {
      // Corrupted storage — ignore.
    }
  }

  /**
   * Save config, discover toys, and establish the connection.
   * Returns true when at least one toy is found and reachable.
   */
  async connect(config: LovenseConfig): Promise<boolean> {
    const generation = ++this.connectionGeneration;
    this.config = config;
    this.state = 'connecting';

    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(config));
    } catch {
      // Storage full or unavailable — continue without persistence.
    }

    try {
      const res = await this.request({ command: 'GetToys' });
      if (generation !== this.connectionGeneration) return false;
      if (!res || res.code !== 200) {
        this.state = 'error';
        return false;
      }

      // Parse the toys map from the response data.
      this.toys = [];
      const data = res.data ?? {};
      for (const [id, value] of Object.entries(data)) {
        if (typeof value === 'object' && value !== null) {
          const toy = value as Record<string, unknown>;
          this.toys.push({
            id,
            name: String(toy.name ?? id),
            type: String(toy.type ?? 'unknown'),
            connected: toy.status === 1 || toy.connected === true,
          });
        }
      }

      if (this.toys.length === 0) {
        // No toys discovered — treat as error so the UI can prompt.
        this.state = 'error';
        return false;
      }

      this.state = 'connected';
      return true;
    } catch (err) {
      if (generation !== this.connectionGeneration) return false;
      console.warn('[LovenseDevice] connect failed:', err);
      this.state = 'error';
      return false;
    }
  }

  /** Return the saved config, or null if none exists. */
  getConfig(): LovenseConfig | null {
    return this.config;
  }

  /** Return the current connection state. */
  getState(): LovenseConnectionState {
    return this.state;
  }

  /** Return the list of discovered toys. */
  getToys(): LovenseToy[] {
    return this.toys;
  }

  /** True when connected and at least one toy is available. */
  isConnected(): boolean {
    return this.state === 'connected';
  }

  /**
   * Send a vibrate command at the given intensity.
   * @param intensity 0-20 (Lovense scale)
   * @param durationSec Optional duration in seconds; 0 = indefinite.
   */
  async sendVibrate(intensity: number, durationSec?: number): Promise<void> {
    if (!this.isConnected()) return;
    try {
      await this.enqueue((config) =>
        this.request(
          {
            command: 'Function',
            action: `Vibrate:${Math.round(Math.max(0, Math.min(20, intensity)))}`,
            timeSec: durationSec ?? 0,
            apiVer: 1,
          },
          config
        )
      );
    } catch (err) {
      console.warn('[LovenseDevice] sendVibrate failed:', err);
    }
  }

  /**
   * Send a position command for stroker devices (Solace Pro).
   * @param position 0-100
   */
  async sendPosition(position: number): Promise<void> {
    if (!this.isConnected()) return;
    try {
      await this.enqueue((config) =>
        this.request(
          {
            command: 'Position',
            action: `${Math.round(Math.max(0, Math.min(100, position)))}`,
            apiVer: 1,
          },
          config
        )
      );
    } catch (err) {
      console.warn('[LovenseDevice] sendPosition failed:', err);
    }
  }

  /**
   * Convert funscript actions to a Lovense PatternV2 and upload it.
   * The pattern can then be started/stopped/synced independently.
   */
  async setupPattern(
    actions: Array<{ at: number; pos: number }>,
    signal?: AbortSignal
  ): Promise<boolean> {
    if (!this.isConnected() || actions.length < 2) return false;
    const generation = this.connectionGeneration;
    let ready = false;

    try {
      // Build parallel arrays of positions and inter-action time deltas.
      const sorted = [...actions].sort((a, b) => a.at - b.at);
      const strength: string[] = [];
      const timeMsArr: number[] = [];

      for (let i = 0; i < sorted.length; i++) {
        // Lovense PatternV2 strength is 0-20 scale; funscript pos is 0-100.
        strength.push(String(Math.round((sorted[i].pos / 100) * 20)));
        if (i > 0) {
          timeMsArr.push(sorted[i].at - sorted[i - 1].at);
        }
      }

      await this.enqueue(async (config) => {
        if (signal?.aborted) return;
        const response = await this.request(
          {
            command: 'PatternV2',
            action: 'Setup',
            strength: strength.join(';'),
            timeMsArr: timeMsArr.join(';'),
            apiVer: 2,
          },
          config
        );
        ready =
          response?.code === 200 && generation === this.connectionGeneration && !signal?.aborted;
      });
      return ready;
    } catch (err) {
      console.warn('[LovenseDevice] setupPattern failed:', err);
      return false;
    }
  }

  /** Start the previously-uploaded PatternV2, optionally seeking to a time. */
  async startPattern(startTimeMs?: number, signal?: AbortSignal): Promise<void> {
    if (!this.isConnected()) return;
    try {
      await this.enqueue(async (config) => {
        if (signal?.aborted) return;
        await this.request(
          {
            command: 'PatternV2',
            action: 'Play',
            startTime: startTimeMs ?? 0,
            apiVer: 2,
          },
          config
        );
      });
    } catch (err) {
      console.warn('[LovenseDevice] startPattern failed:', err);
    }
  }

  /** Stop the currently-playing PatternV2. */
  async stopPattern(): Promise<void> {
    if (!this.isConnected()) return;
    try {
      await this.enqueue(
        (config) =>
          this.request(
            {
              command: 'PatternV2',
              action: 'Stop',
              apiVer: 2,
            },
            config
          ),
        true
      );
    } catch (err) {
      console.warn('[LovenseDevice] stopPattern failed:', err);
    }
  }

  /**
   * Synchronize the device clock with the Lovense app.
   * Returns the offset in milliseconds, or 0 on failure.
   */
  async syncTime(): Promise<number> {
    if (!this.isConnected()) return 0;
    try {
      const res = await this.request({
        command: 'PatternV2',
        action: 'SyncTime',
        apiVer: 2,
      });
      if (res && typeof res.data?.offset === 'number') {
        return res.data.offset as number;
      }
      return 0;
    } catch (err) {
      console.warn('[LovenseDevice] syncTime failed:', err);
      return 0;
    }
  }

  /** Stop all vibration / movement. */
  async stop(): Promise<void> {
    if (!this.isConnected()) return;
    await this.enqueue(async (config) => {
      await this.request({ command: 'PatternV2', action: 'Stop', apiVer: 2 }, config);
      await this.request(
        { command: 'Function', action: 'Vibrate:0', timeSec: 0, apiVer: 1 },
        config
      );
    }, true);
  }

  /** Stop the device and clear connection state. */
  disconnect(): void {
    void this.stop();
    this.connectionGeneration += 1;
    this.state = 'disconnected';
    this.toys = [];
  }

  /** Full cleanup. */
  dispose(): void {
    this.disconnect();
    this.config = null;
  }

  // ---------------------------------------------------------------------------
  // Private helpers
  // ---------------------------------------------------------------------------

  private enqueue(
    operation: (config: LovenseConfig) => Promise<unknown>,
    cleanup = false
  ): Promise<void> {
    if (!this.config) return Promise.resolve();
    const config = { ...this.config };
    const generation = this.connectionGeneration;
    const command = this.commands.then(async () => {
      if (cleanup || generation === this.connectionGeneration) await operation(config);
    });
    this.commands = command.catch(() => {});
    return command;
  }

  /**
   * POST to the Lovense local API command endpoint.
   * Returns the parsed response, or null on network/parse failure.
   */
  private async request(
    body: Record<string, unknown>,
    config = this.config
  ): Promise<LovenseResponse | null> {
    if (!config) return null;

    const url = `https://${config.domain}:${config.httpsPort}/command`;
    try {
      const controller = new AbortController();
      const timeout = setTimeout(() => controller.abort(), 10_000);

      try {
        const res = await fetch(url, {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            'X-platform': config.platform || 'velvet',
          },
          body: JSON.stringify(body),
          signal: controller.signal,
        });

        const json = (await res.json()) as LovenseResponse;

        if (json.code !== undefined && json.code !== 200) {
          console.warn(
            `[LovenseDevice] API returned code ${json.code} for command "${String(body.command)}"`
          );
        }

        return json;
      } finally {
        clearTimeout(timeout);
      }
    } catch (err) {
      console.warn('[LovenseDevice] request failed:', err);
      return null;
    }
  }
}
