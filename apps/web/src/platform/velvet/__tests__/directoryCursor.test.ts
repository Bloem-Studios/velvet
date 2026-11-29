import { describe, expect, it } from 'vitest';

import { isDirectoryCursorExpired } from '../directoryCursor';
import { VelvetSdkError } from '../sdkTransport';

const expired = new VelvetSdkError('The directory changed', 'directory_cursor_expired', {
  status: 409,
  method: 'GET',
});

// Core answers a later directory page 409 directory_cursor_expired once the order its cursor
// walks is gone; the client then reads the directory again from the first page.
describe('directory cursor restart', () => {
  it('recognises only the expired-cursor answer', () => {
    expect(isDirectoryCursorExpired(expired)).toBe(true);
    expect(
      isDirectoryCursorExpired(
        new VelvetSdkError('conflict', 'other_conflict', { status: 409, method: 'GET' })
      )
    ).toBe(false);
    expect(isDirectoryCursorExpired(new Error('directory_cursor_expired'))).toBe(false);
  });
});
