import { describe, expect, it } from 'vitest';

import { showsDirectorField } from '../sceneCredits';

describe('showsDirectorField', () => {
  it('hides the plain Director field when a director credit names one', () => {
    expect(showsDirectorField('Jane Doe', [])).toBe(true);
    expect(showsDirectorField('Jane Doe', [{ role: 'cast', name: 'Lead' }])).toBe(true);
    expect(showsDirectorField('Jane Doe', [{ role: 'director', name: 'Jane Doe' }])).toBe(false);
    expect(showsDirectorField(null, undefined)).toBe(false);
  });
});
