/**
 * Funscript Parser and Player
 *
 * Handles parsing funscript files and syncing haptic feedback to video playback.
 * Funscript format: https://github.com/FunscriptRepository/funscript-spec
 */

export interface FunscriptAction {
  at: number; // Timestamp in milliseconds
  pos: number; // Position 0-100
}

export interface Funscript {
  version?: string;
  inverted?: boolean;
  range?: number;
  actions: FunscriptAction[];
  metadata?: {
    duration?: number;
    average_speed?: number;
    creator?: string;
    description?: string;
    license?: string;
    notes?: string;
    performers?: string[];
    script_url?: string;
    tags?: string[];
    title?: string;
    type?: string;
    video_url?: string;
  };
}

/**
 * Parse a funscript JSON file
 */
export function parseFunscript(data: string | object): Funscript | null {
  try {
    const script = typeof data === 'string' ? JSON.parse(data) : data;

    if (!script.actions || !Array.isArray(script.actions)) {
      console.error('Invalid funscript: missing actions array');
      return null;
    }

    // Sort actions by timestamp
    script.actions.sort((a: FunscriptAction, b: FunscriptAction) => a.at - b.at);

    return script as Funscript;
  } catch (error) {
    console.error('Failed to parse funscript:', error);
    return null;
  }
}

/**
 * Get the position at a specific time using linear interpolation
 */
export function getPositionAtTime(script: Funscript, timeMs: number): number {
  const actions = script.actions;

  if (actions.length === 0) return 50;
  if (timeMs <= actions[0].at) return actions[0].pos;
  if (timeMs >= actions[actions.length - 1].at) return actions[actions.length - 1].pos;

  // Binary search for the right interval
  let low = 0;
  let high = actions.length - 1;

  while (low < high - 1) {
    const mid = Math.floor((low + high) / 2);
    if (actions[mid].at <= timeMs) {
      low = mid;
    } else {
      high = mid;
    }
  }

  // Linear interpolation between low and high
  const prev = actions[low];
  const next = actions[high];
  const progress = (timeMs - prev.at) / (next.at - prev.at);

  return Math.round(prev.pos + (next.pos - prev.pos) * progress);
}

/**
 * Get the next action after a specific time
 */
export function getNextAction(script: Funscript, timeMs: number): FunscriptAction | null {
  for (const action of script.actions) {
    if (action.at > timeMs) {
      return action;
    }
  }
  return null;
}

/**
 * FunscriptPlayer class - manages playback synchronization
 */
export class FunscriptPlayer {
  private script: Funscript | null = null;
  private videoElement: HTMLVideoElement | null = null;
  private isPlaying = false;
  private animationFrameId: number | null = null;
  private lastPosition = 50;
  private onPositionChange: ((position: number, speed: number) => void) | null = null;
  private lastUpdateTime = 0;
  private updateInterval = 20; // Update every 20ms for smooth playback

  constructor() {}

  /**
   * Load a funscript
   */
  loadScript(script: Funscript) {
    this.script = script;
  }

  /**
   * Attach to a video element
   */
  attachVideo(video: HTMLVideoElement) {
    this.videoElement = video;

    // Listen for play/pause events
    video.addEventListener('play', () => this.start());
    video.addEventListener('pause', () => this.stop());
    video.addEventListener('ended', () => this.stop());
    video.addEventListener('seeked', () => this.sync());

    // Start if video is already playing
    if (!video.paused) {
      this.start();
    }
  }

  /**
   * Set callback for position changes
   */
  setPositionCallback(callback: (position: number, speed: number) => void) {
    this.onPositionChange = callback;
  }

  /**
   * Start playback synchronization
   */
  start() {
    if (this.isPlaying || !this.script || !this.videoElement) return;

    this.isPlaying = true;
    this.lastUpdateTime = performance.now();
    this.tick();
  }

  /**
   * Stop playback
   */
  stop() {
    this.isPlaying = false;
    if (this.animationFrameId !== null) {
      cancelAnimationFrame(this.animationFrameId);
      this.animationFrameId = null;
    }
  }

  /**
   * Sync position immediately (e.g., after seek)
   */
  sync() {
    if (!this.script || !this.videoElement) return;

    const timeMs = this.videoElement.currentTime * 1000;
    const position = getPositionAtTime(this.script, timeMs);

    if (this.onPositionChange) {
      // Calculate speed based on next action
      const nextAction = getNextAction(this.script, timeMs);
      const speed = nextAction ? this.calculateSpeed(position, nextAction, timeMs) : 50;
      this.onPositionChange(position, speed);
    }

    this.lastPosition = position;
  }

  /**
   * Main update loop
   */
  private tick = () => {
    if (!this.isPlaying || !this.script || !this.videoElement) return;

    const now = performance.now();
    if (now - this.lastUpdateTime >= this.updateInterval) {
      this.lastUpdateTime = now;

      const timeMs = this.videoElement.currentTime * 1000;
      const position = getPositionAtTime(this.script, timeMs);

      if (position !== this.lastPosition && this.onPositionChange) {
        const nextAction = getNextAction(this.script, timeMs);
        const speed = nextAction ? this.calculateSpeed(position, nextAction, timeMs) : 50;
        this.onPositionChange(position, speed);
      }

      this.lastPosition = position;
    }

    this.animationFrameId = requestAnimationFrame(this.tick);
  };

  /**
   * Calculate speed based on next action
   */
  private calculateSpeed(
    currentPos: number,
    nextAction: FunscriptAction,
    currentTime: number
  ): number {
    const timeDiff = nextAction.at - currentTime;
    if (timeDiff <= 0) return 100;

    const posDiff = Math.abs(nextAction.pos - currentPos);
    // Speed is position change per 100ms, normalized to 0-100
    const speed = Math.min(100, (posDiff / timeDiff) * 100);
    return Math.round(speed);
  }

  /**
   * Cleanup
   */
  dispose() {
    this.stop();
    this.videoElement = null;
    this.script = null;
    this.onPositionChange = null;
  }
}

/**
 * Try to find funscript URL for a video
 */
export function getFunscriptUrl(videoPath: string): string {
  // Replace video extension with .funscript
  const basePath = videoPath.replace(/\.[^.]+$/, '');
  return `${basePath}.funscript`;
}

/**
 * Fetch funscript for a video if available
 */
export async function fetchFunscript(videoPath: string): Promise<Funscript | null> {
  const funscriptUrl = getFunscriptUrl(videoPath);

  try {
    const funscriptResponse = await fetch(funscriptUrl);
    if (!funscriptResponse.ok) return null;

    const funscriptData = await funscriptResponse.json();
    return parseFunscript(funscriptData);
  } catch {
    return null;
  }
}
