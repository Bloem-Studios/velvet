import { describe, expect, it } from 'vitest';

import { getDockedPlayerPositionClasses } from '../miniPlayerWindow';

// Both docks (browse-away and scroll) share this placement, so the app chrome stays usable.
describe('docked mini player placement', () => {
  const corners = ['bottom-right', 'bottom-left', 'top-right', 'top-left'] as const;

  it('sits above page content but below the header, tab bar, menus and dialogs (z-50)', () => {
    for (const corner of corners) {
      const classes = getDockedPlayerPositionClasses(corner);
      expect(classes).toContain('z-[45]');
      expect(classes).not.toMatch(/\bz-\[(?:[5-9]\d|\d{3,})\]/);
    }
  });

  it('keeps bottom docks above the mobile tab bar and its safe area until the bar goes at lg', () => {
    for (const corner of ['bottom-right', 'bottom-left'] as const) {
      const classes = getDockedPlayerPositionClasses(corner);
      expect(classes).toContain('bottom-[calc(env(safe-area-inset-bottom,0px)+5rem)]');
      expect(classes).toContain('lg:bottom-4');
    }
  });

  it('keeps top docks below the header', () => {
    for (const corner of ['top-right', 'top-left'] as const) {
      const classes = getDockedPlayerPositionClasses(corner);
      expect(classes).toContain('top-[4.5rem]');
      expect(classes).toContain('lg:top-[5.5rem]');
    }
  });
});
