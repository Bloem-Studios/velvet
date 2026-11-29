import { readSceneResume } from './scenePlayback';
import { captureAccount } from '../user-data/accountState';
import { getSessionMode, SESSION_MODES } from '../user-data/sessionMode';

export interface CoreResumeProtection {
  sceneId: string;
  libraryId?: string;
  accountEpoch?: number;
  /** Undefined until Core answers. Zero means Core has no resume or the viewer chose a position. */
  earliestPosition?: number;
  pendingSeek?: { position: number; restartSource?: string };
}

export function coreResumeProtectionFor(
  sceneId: string,
  libraryId?: string,
  accountEpoch?: number,
  handoff?: CoreResumeProtection
): CoreResumeProtection {
  return handoff &&
    handoff.sceneId === sceneId &&
    handoff.libraryId === libraryId &&
    handoff.accountEpoch === accountEpoch
    ? handoff
    : { sceneId, libraryId, accountEpoch };
}

const RETRY_DELAYS_MS = [2_000, 5_000, 10_000, 20_000, 40_000];

export function retryCoreResumeRead(protection: CoreResumeProtection): (() => void) | undefined {
  const account = captureAccount();
  const { libraryId } = protection;
  if (
    !libraryId ||
    protection.earliestPosition !== undefined ||
    !account.settled ||
    !account.subject ||
    (protection.accountEpoch !== undefined && protection.accountEpoch !== account.epoch) ||
    getSessionMode() === SESSION_MODES.GHOST
  )
    return;

  const controller = new AbortController();
  const { signal } = controller;
  let timer: ReturnType<typeof setTimeout>;
  let cancelAttempt: (() => void) | undefined;
  const stop = () => {
    controller.abort();
    clearTimeout(timer);
    cancelAttempt?.();
    account.signal.removeEventListener('abort', stop);
  };
  account.signal.addEventListener('abort', stop, { once: true });

  const schedule = (attempt: number) => {
    const delay = RETRY_DELAYS_MS[attempt];
    if (signal.aborted) return;
    if (delay === undefined || protection.earliestPosition !== undefined) {
      stop();
      return;
    }
    timer = setTimeout(async () => {
      const attemptController = new AbortController();
      cancelAttempt = () => attemptController.abort();
      const deadline = setTimeout(cancelAttempt, 10_000);
      try {
        const resume = await readSceneResume({
          libraryId,
          sceneId: protection.sceneId,
          account,
          signal: attemptController.signal,
          coreOnly: true,
        });
        if (signal.aborted) return;
        if (resume.kind !== 'unknown' && resume.store === 'core') {
          protection.earliestPosition ??= resume.kind === 'saved' ? resume.seconds : 0;
          stop();
          return;
        }
        schedule(attempt + 1);
      } catch {
        if (!signal.aborted && attemptController.signal.aborted) schedule(attempt + 1);
        else stop();
      } finally {
        cancelAttempt = undefined;
        clearTimeout(deadline);
      }
    }, delay);
  };
  schedule(0);
  return stop;
}
