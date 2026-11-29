// Linking or unlinking a tag can change a presentation's VR layout, which the server decides
// again a few seconds after the edit commits. A scene is read again for a short
// while after a tag edit so the new layout shows up without a reload. The deadline is kept
// per scene outside the page, so it survives the remount that follows saving an edit, and
// another scene shown in the same page never inherits it. Expired windows are dropped on
// every read and when their scene's page goes away.

const vrLayoutRecheckMs = 15_000;
export const vrLayoutRecheckIntervalMs = 3_000;

const recheckUntil = new Map<string, number>();

function pruneExpired(now: number): void {
  for (const [sceneId, until] of recheckUntil) {
    if (now >= until) recheckUntil.delete(sceneId);
  }
}

/** Starts the short re-read window for a scene whose tags changed. */
export function markVRLayoutRecheck(sceneId: string, now: number = Date.now()): void {
  pruneExpired(now);
  if (sceneId) recheckUntil.set(sceneId, now + vrLayoutRecheckMs);
}

/** How often to read the scene again now, or false once its window has passed. */
export function vrLayoutRecheckInterval(sceneId: string, now: number = Date.now()): number | false {
  pruneExpired(now);
  return recheckUntil.has(sceneId) ? vrLayoutRecheckIntervalMs : false;
}

/** Drops a scene's window once it has passed; its page calls this when it goes away. */
export function forgetVRLayoutRecheck(sceneId: string, now: number = Date.now()): void {
  const until = recheckUntil.get(sceneId);
  if (until !== undefined && now >= until) recheckUntil.delete(sceneId);
}

/** How many windows are kept; for tests. */
export function vrLayoutRecheckCount(): number {
  return recheckUntil.size;
}

/** Forgets every window; for tests. */
export function resetVRLayoutRechecks(): void {
  recheckUntil.clear();
}
