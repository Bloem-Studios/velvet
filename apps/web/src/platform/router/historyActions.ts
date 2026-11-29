import type { RouterHistory } from '@tanstack/react-router';

type HistoryAction = Parameters<Parameters<RouterHistory['subscribe']>[0]>[0]['action']['type'];

const lastActions = new WeakMap<RouterHistory, HistoryAction>();
const trackedHistories = new WeakSet<RouterHistory>();

/**
 * Records the kind of each history change, so a page can tell Back/Forward (where the router
 * restores the scroll position) from a new navigation. Safe to call more than once.
 */
export const trackHistoryActions = (history: RouterHistory): void => {
  if (trackedHistories.has(history)) return;
  trackedHistories.add(history);
  history.subscribe(({ action }) => {
    lastActions.set(history, action.type);
  });
};

/** True when the latest change was Back, Forward or a jump through history. */
export const isHistoryTraversal = (history: RouterHistory): boolean => {
  const action = lastActions.get(history);
  return action === 'BACK' || action === 'FORWARD' || action === 'GO';
};
