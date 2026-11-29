/**
 * Whether a key press belongs to the page's own controls rather than the queue's shortcuts: typing
 * in a text field, choosing in a select, a checkbox, a radio or an editable region, anything in a
 * disclosure or a group of choices (the reason menu: its summary and its checkboxes), or a key with
 * a modifier (the browser's and the system's own shortcuts). Focus on the queue's own buttons, its
 * item heading or the page itself keeps the shortcuts (once, pressing j on a focused
 * reason checkbox merged the person on screen).
 */
export const isShortcutSuppressed = (event: KeyboardEvent): boolean => {
  if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey) return true;
  const target = event.target;
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  if (target.closest('details, fieldset')) return true;
  if (target instanceof HTMLSelectElement || target instanceof HTMLTextAreaElement) return true;
  if (target instanceof HTMLInputElement) {
    return !['button', 'submit', 'reset'].includes(target.type);
  }
  return false;
};

/** Whether the viewer asked for reduced motion; false where the query is unavailable. */
export const prefersReducedMotion = (): boolean => {
  try {
    return window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;
  } catch {
    return false;
  }
};
