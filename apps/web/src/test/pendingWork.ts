// Tracks the work a test's page still has queued, so a test can wait until the page has
// finished instead of for a stretch of wall-clock time that a loaded machine may not give it.
//
// Counted: tasks queued with setImmediate (fake IndexedDB's request steps, React's scheduler),
// timers of up to 100 ms (TanStack Query's notification batches, the journal's contention
// backoff), SHA-256 digests running on the thread pool, and whatever a test adds with
// `addPendingWork` (a fake server's requests in flight). Longer timers, such as periodic
// flushes or cache collection, are not work the page is waiting on.
//
// `settled()` resolves once nothing is counted for two event-loop turns in a row; the second
// turn lets a message already posted between ports (BroadcastChannel) arrive. `eventually()`
// checks a condition as `vi.waitFor` does, but gives up only when the page has settled with
// the condition still false, never because time passed.
//
// `installPendingWork()` must run before React's scheduler is loaded, which keeps the
// setImmediate it finds at load: call it from `vi.hoisted`.

const SHORT_TIMER_MS = 100;

type Probe = () => boolean;

interface Tracker {
  immediates: number;
  timers: Set<unknown>;
  digests: number;
  probes: Set<Probe>;
  turn: () => Promise<void>;
}

const key = Symbol.for('velvet.test.pendingWork');
const scope = globalThis as typeof globalThis & { [key]?: Tracker };

export function installPendingWork(): void {
  if (scope[key]) return;
  const realSetImmediate = globalThis.setImmediate;
  const realClearImmediate = globalThis.clearImmediate;
  const realSetTimeout = globalThis.setTimeout;
  const realClearTimeout = globalThis.clearTimeout;
  const tracker: Tracker = {
    immediates: 0,
    timers: new Set(),
    digests: 0,
    probes: new Set(),
    turn: () => new Promise<void>((resolve) => realSetImmediate(resolve)),
  };
  scope[key] = tracker;

  const queued = new Set<unknown>();
  const trackedSetImmediate = (callback: (...args: unknown[]) => void, ...args: unknown[]) => {
    tracker.immediates++;
    const handle = realSetImmediate(() => {
      if (queued.delete(handle)) tracker.immediates--;
      callback(...args);
    });
    queued.add(handle);
    return handle;
  };
  globalThis.setImmediate = Object.assign(trackedSetImmediate, {
    __promisify__: realSetImmediate.__promisify__,
  }) as typeof setImmediate;
  globalThis.clearImmediate = ((handle: NodeJS.Immediate | undefined) => {
    if (queued.delete(handle)) tracker.immediates--;
    realClearImmediate(handle);
  }) as typeof clearImmediate;

  globalThis.setTimeout = Object.assign(
    (callback: (...args: unknown[]) => void, delay?: number, ...args: unknown[]) => {
      if (typeof callback !== 'function' || (delay ?? 0) > SHORT_TIMER_MS)
        return realSetTimeout(callback, delay, ...args);
      const handle = realSetTimeout(() => {
        tracker.timers.delete(handle);
        callback(...args);
      }, delay);
      tracker.timers.add(handle);
      return handle;
    },
    { __promisify__: realSetTimeout.__promisify__ }
  ) as typeof setTimeout;
  globalThis.clearTimeout = ((handle: Parameters<typeof clearTimeout>[0]) => {
    tracker.timers.delete(handle);
    realClearTimeout(handle);
  }) as typeof clearTimeout;

  const subtle = globalThis.crypto?.subtle;
  if (subtle) {
    const digest = subtle.digest.bind(subtle);
    subtle.digest = (async (...args: Parameters<SubtleCrypto['digest']>) => {
      tracker.digests++;
      try {
        return await digest(...args);
      } finally {
        tracker.digests--;
      }
    }) as SubtleCrypto['digest'];
  }
}

const tracker = (): Tracker => {
  const installed = scope[key];
  if (!installed) throw new Error('installPendingWork() was not called before the test loaded');
  return installed;
};

/** Counts the page as busy while `busy()` is true; returns a function that stops counting it. */
export function addPendingWork(busy: Probe): () => void {
  const { probes } = tracker();
  probes.add(busy);
  return () => probes.delete(busy);
}

const isBusy = (): boolean => {
  const { immediates, timers, digests, probes } = tracker();
  if (immediates > 0 || timers.size > 0 || digests > 0) return true;
  for (const probe of probes) if (probe()) return true;
  return false;
};

/** Resolves once the page has no counted work left. */
export async function settled(): Promise<void> {
  const { turn } = tracker();
  for (let quiet = 0; quiet < 2;) {
    await turn();
    quiet = isBusy() ? 0 : quiet + 1;
  }
}

/**
 * Resolves with `check()`'s result once it no longer throws. Each failed check waits until
 * the page has settled, then checks again; a check that still fails then fails the wait.
 */
export async function eventually<T>(check: () => T | Promise<T>): Promise<T> {
  try {
    return await check();
  } catch {
    await settled();
    return await check();
  }
}
