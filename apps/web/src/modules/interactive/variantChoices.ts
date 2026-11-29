import type { TimedActionAxis } from '../../platform/velvet/generated';
import { captureAccount } from '../user-data/accountState';

// The viewer's script variant per scene and axis. It syncs through the user-data plugin when
// the server stores it (home-rails.v9); otherwise it stays in this browser.
export type TimedActionChoices = Partial<Record<TimedActionAxis, string>>;

const STORAGE_KEY = 'velvet.interactive.variants';
const MAXIMUM_LOCAL_SCENES = 200;
const SERVER_TIMEOUT_MS = 3_000;

type LocalChoices = Record<string, { at: number; choices: TimedActionChoices }>;

const readLocal = (): LocalChoices => {
  try {
    const parsed = JSON.parse(window.localStorage.getItem(STORAGE_KEY) ?? '{}') as unknown;
    return parsed && typeof parsed === 'object' ? (parsed as LocalChoices) : {};
  } catch {
    return {};
  }
};

const writeLocal = (sceneId: string, axis: TimedActionAxis, variant: string): void => {
  const stored = readLocal();
  stored[sceneId] = {
    at: Date.now(),
    choices: { ...(stored[sceneId]?.choices ?? {}), [axis]: variant },
  };
  const kept = Object.entries(stored)
    .sort(([, left], [, right]) => (right.at ?? 0) - (left.at ?? 0))
    .slice(0, MAXIMUM_LOCAL_SCENES);
  try {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(Object.fromEntries(kept)));
  } catch {
    // Storage full or blocked: the choice lasts this session only.
  }
};

const localChoices = (sceneId: string): TimedActionChoices => {
  const entry = readLocal()[sceneId]?.choices;
  if (!entry || typeof entry !== 'object') return {};
  const result: TimedActionChoices = {};
  for (const [axis, variant] of Object.entries(entry)) {
    if (typeof variant === 'string') result[axis as TimedActionAxis] = variant;
  }
  return result;
};

const server = () => import('../../platform/velvet/timedActionChoicesSdk');

const withTimeout = <T>(promise: Promise<T>, signal?: AbortSignal): Promise<T> =>
  new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('Timed out.')), SERVER_TIMEOUT_MS);
    signal?.addEventListener('abort', () => reject(new DOMException('Aborted.', 'AbortError')), {
      once: true,
    });
    promise.then(resolve, reject).finally(() => clearTimeout(timer));
  });

/** The saved choices for a scene. Never rejects; a failed read is no choice. */
export const loadTimedActionChoices = async (
  sceneId: string,
  signal?: AbortSignal
): Promise<TimedActionChoices> => {
  const token = captureAccount();
  try {
    const sdk = await server();
    if (!(await withTimeout(sdk.timedActionChoicesAvailable(), signal)))
      return localChoices(sceneId);
    const items = await withTimeout(sdk.getTimedActionChoices(token, sceneId), signal);
    return Object.fromEntries(items.map((item) => [item.axis, item.variant])) as TimedActionChoices;
  } catch {
    return {};
  }
};

/** Saves a choice where the server keeps it, else in this browser. Never rejects. */
export const saveTimedActionChoice = async (
  sceneId: string,
  axis: TimedActionAxis,
  variant: string
): Promise<void> => {
  const token = captureAccount();
  try {
    const sdk = await server();
    if (await sdk.timedActionChoicesAvailable()) {
      await sdk.putTimedActionChoice(token, sceneId, axis, variant);
      return;
    }
    writeLocal(sceneId, axis, variant);
  } catch (error) {
    console.warn('The interactive variant choice was not saved', error);
  }
};
