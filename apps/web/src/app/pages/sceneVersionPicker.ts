// The spec grid's Resolution row opens the player's version picker: it finds the
// picker's button inside the player frame (SceneVersionMenu marks it), brings it into view,
// focuses it and opens the menu, so keyboard and screen reader users land on the version list.

export const SCENE_VERSION_TRIGGER = 'data-scene-version-trigger';

/** Opens the version picker inside root; false when the player shows none. */
export const openSceneVersionPicker = (root: HTMLElement | null): boolean => {
  const trigger = root?.querySelector<HTMLButtonElement>(`[${SCENE_VERSION_TRIGGER}]`);
  if (!trigger) return false;
  if (typeof trigger.scrollIntoView === 'function') trigger.scrollIntoView({ block: 'center' });
  trigger.focus();
  if (trigger.getAttribute('aria-expanded') !== 'true') trigger.click();
  return true;
};
