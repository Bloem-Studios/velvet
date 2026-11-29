/**
 * Collects the scenes whose scrubber is not ready as their cards come into view, and asks Core to
 * generate them first, in few, small requests:
 *
 * - each scene is asked for at most once per page session, whatever the answer;
 * - a batch waits `debounceMs` for its neighbours to scroll in, then names at most `batchSize`
 *   scenes of one library;
 * - one request is in flight at a time, and the next starts `intervalMs` after the last;
 * - a 429 puts its scenes back and waits for Retry-After; a 403 saying images are not allowed
 *   (`images_disabled_by_policy`) stops asking for that library only, because the image rule is
 *   resolved per library; any other failure, including a 403 when the policy could not be read,
 *   drops the batch and keeps the queue running.
 */

export const SCRUBBER_PRIORITY_BATCH = 48;
export const SCRUBBER_PRIORITY_DEBOUNCE_MS = 750;
export const SCRUBBER_PRIORITY_INTERVAL_MS = 4_000;
/** How many asked scenes are remembered; past it the oldest may be asked again. */
export const SCRUBBER_PRIORITY_REMEMBERED = 5_000;
const RATE_LIMITED_FALLBACK_MS = 30_000;

export interface ScrubberPriorityQueueOptions {
  send: (libraryId: string, sceneIds: string[]) => Promise<unknown>;
  now?: () => number;
  schedule?: (callback: () => void, delayMs: number) => unknown;
  cancel?: (handle: unknown) => void;
  batchSize?: number;
  debounceMs?: number;
  intervalMs?: number;
  remembered?: number;
}

export interface ScrubberPriorityQueue {
  /**
   * Asks for one scene's scrubber, unless it was asked for already. A `tentative` ask (a guess that
   * work may be waiting, such as an opened VR scene whose stereo preview state is unknown) is sent
   * once but does not count as the scene's ask, so a card that later sees the work waiting still
   * asks for it.
   */
  request: (libraryId: string, sceneId: string, options?: { tentative?: boolean }) => void;
  /** Forgets pending scenes, asked scenes and denied libraries (a new account, tests). */
  reset: () => void;
}

/** Core's code for a library whose image rule denies this client. */
export const IMAGES_DISABLED_BY_POLICY = 'images_disabled_by_policy';

interface HttpFailure {
  status?: number;
  code?: string;
  retryAfterMs?: number;
}

export function createScrubberPriorityQueue(
  options: ScrubberPriorityQueueOptions
): ScrubberPriorityQueue {
  const now = options.now ?? (() => Date.now());
  const schedule =
    options.schedule ?? ((callback: () => void, delayMs: number) => setTimeout(callback, delayMs));
  const cancel =
    options.cancel ?? ((handle: unknown) => clearTimeout(handle as ReturnType<typeof setTimeout>));
  const batchSize = options.batchSize ?? SCRUBBER_PRIORITY_BATCH;
  const debounceMs = options.debounceMs ?? SCRUBBER_PRIORITY_DEBOUNCE_MS;
  const intervalMs = options.intervalMs ?? SCRUBBER_PRIORITY_INTERVAL_MS;
  const remembered = options.remembered ?? SCRUBBER_PRIORITY_REMEMBERED;

  let asked = new Set<string>();
  let tentativelyAsked = new Set<string>();
  let pending = new Map<string, string[]>();
  let timer: unknown = null;
  let inFlight = false;
  let nextAllowedAt = 0;
  let denied = new Set<string>();
  let generation = 0;

  const remember = (key: string) => {
    asked.add(key);
    while (asked.size > remembered) {
      const oldest = asked.values().next().value;
      if (oldest === undefined) break;
      asked.delete(oldest);
    }
  };

  const arm = (delayMs: number) => {
    if (timer !== null || inFlight || pending.size === 0) return;
    timer = schedule(flush, Math.max(delayMs, nextAllowedAt - now(), 0));
  };

  const takeBatch = (): [string, string[]] | null => {
    for (const [libraryId, sceneIds] of pending) {
      const batch = sceneIds.splice(0, batchSize);
      if (sceneIds.length === 0) pending.delete(libraryId);
      if (batch.length > 0) return [libraryId, batch];
    }
    return null;
  };

  function flush() {
    timer = null;
    if (inFlight) return;
    const batch = takeBatch();
    if (!batch) return;
    const [libraryId, sceneIds] = batch;
    const sentIn = generation;
    inFlight = true;
    let retryAfterMs = 0;
    void options
      .send(libraryId, sceneIds)
      .catch((error: HttpFailure) => {
        if (sentIn !== generation) return;
        if (error?.status === 429) {
          // Core did nothing with them: ask again once it allows.
          pending.set(libraryId, [...sceneIds, ...(pending.get(libraryId) ?? [])]);
          retryAfterMs = error.retryAfterMs ?? RATE_LIMITED_FALLBACK_MS;
        } else if (error?.status === 403 && error.code === IMAGES_DISABLED_BY_POLICY) {
          // This library's image rule denies the client: other libraries may still allow it.
          denied.add(libraryId);
          pending.delete(libraryId);
        }
      })
      .finally(() => {
        if (sentIn !== generation) return;
        inFlight = false;
        nextAllowedAt = now() + Math.max(intervalMs, retryAfterMs);
        arm(0);
      });
  }

  return {
    request(libraryId, sceneId, requestOptions) {
      if (!libraryId || !sceneId || denied.has(libraryId)) return;
      const key = `${libraryId}\u0000${sceneId}`;
      if (asked.has(key)) return;
      if (requestOptions?.tentative) {
        if (tentativelyAsked.has(key)) return;
        tentativelyAsked.add(key);
        if (tentativelyAsked.size > remembered) tentativelyAsked = new Set([key]);
      } else {
        remember(key);
      }
      const sceneIds = pending.get(libraryId);
      if (sceneIds) sceneIds.push(sceneId);
      else pending.set(libraryId, [sceneId]);
      arm(debounceMs);
    },
    reset() {
      generation += 1;
      if (timer !== null) cancel(timer);
      timer = null;
      asked = new Set();
      tentativelyAsked = new Set();
      pending = new Map();
      inFlight = false;
      nextAllowedAt = 0;
      denied = new Set();
    },
  };
}
