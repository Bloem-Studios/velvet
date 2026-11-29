import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

import {
  resolveCurrentAccountBucket,
  type AccountBucket,
} from '../../modules/user-data/accountBuckets';
import {
  AccountChangedError,
  observeOfflineAccount,
  retireOfflineAccount,
} from '../../modules/user-data/accountSync';

import {
  dispatchPlaybackProgressClearedEvent,
  getPlaybackProgressClearedEventName,
  clearAllPlaybackProgress,
} from '../playbackUtils';

// -------------------------------------------------------------------
// getPlaybackProgressClearedEventName
// -------------------------------------------------------------------
describe('getPlaybackProgressClearedEventName', () => {
  it('returns the internal event name constant', () => {
    expect(getPlaybackProgressClearedEventName()).toBe('playback-progress-cleared');
  });

  it('returns a non-empty string', () => {
    expect(getPlaybackProgressClearedEventName()).toBeTruthy();
  });

  it('returns the same value on repeated calls (referential stability)', () => {
    expect(getPlaybackProgressClearedEventName()).toBe(getPlaybackProgressClearedEventName());
  });
});

// -------------------------------------------------------------------
// dispatchPlaybackProgressClearedEvent
// -------------------------------------------------------------------
describe('dispatchPlaybackProgressClearedEvent', () => {
  it('dispatches an event with the correct name on window', () => {
    const dispatchSpy = vi.spyOn(window, 'dispatchEvent');

    dispatchPlaybackProgressClearedEvent();

    expect(dispatchSpy).toHaveBeenCalledOnce();
    const dispatched = dispatchSpy.mock.calls[0][0] as Event;
    expect(dispatched.type).toBe('playback-progress-cleared');

    dispatchSpy.mockRestore();
  });

  it('dispatched event is a plain Event (not CustomEvent)', () => {
    const dispatchSpy = vi.spyOn(window, 'dispatchEvent');

    dispatchPlaybackProgressClearedEvent();

    const dispatched = dispatchSpy.mock.calls[0][0];
    expect(dispatched).toBeInstanceOf(Event);

    dispatchSpy.mockRestore();
  });

  it('listeners attached to window receive the event', () => {
    const handler = vi.fn();
    const eventName = getPlaybackProgressClearedEventName();
    window.addEventListener(eventName, handler);

    dispatchPlaybackProgressClearedEvent();

    expect(handler).toHaveBeenCalledOnce();
    window.removeEventListener(eventName, handler);
  });
});

// -------------------------------------------------------------------
// clearAllPlaybackProgress
// -------------------------------------------------------------------
describe('clearAllPlaybackProgress', () => {
  let fetchMock: ReturnType<typeof vi.fn>;
  let consoleSpy: ReturnType<typeof vi.spyOn>;
  let consoleErrorSpy: ReturnType<typeof vi.spyOn>;
  let bucket: AccountBucket;

  beforeEach(async () => {
    // Signed-out use. Core's resume points are erased with its user data, never from here.
    fetchMock = vi.fn(async () => {
      throw new Error('No request is expected');
    });
    vi.stubGlobal('fetch', fetchMock);
    retireOfflineAccount();
    observeOfflineAccount(null);
    bucket = await resolveCurrentAccountBucket();
    consoleSpy = vi.spyOn(console, 'log').mockImplementation(() => {});
    consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
  });

  afterEach(() => {
    retireOfflineAccount();
    vi.unstubAllGlobals();
    consoleSpy.mockRestore();
    consoleErrorSpy.mockRestore();
  });

  it('sends no request: the legacy gateway playback clear is not used', async () => {
    await clearAllPlaybackProgress(bucket);

    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('dispatches the playback-progress-cleared event after clearing', async () => {
    const dispatchSpy = vi.spyOn(window, 'dispatchEvent');

    await clearAllPlaybackProgress(bucket);

    expect(dispatchSpy).toHaveBeenCalledOnce();
    const dispatched = dispatchSpy.mock.calls[0][0] as Event;
    expect(dispatched.type).toBe('playback-progress-cleared');

    dispatchSpy.mockRestore();
  });

  it('logs a success message after clearing', async () => {
    await clearAllPlaybackProgress(bucket);
    expect(consoleSpy).toHaveBeenCalledWith('Cleared all playback progress');
  });

  it('throws, logs and announces nothing once the account changed', async () => {
    observeOfflineAccount('oidc\0https://issuer.example\0someone-else');
    const dispatchSpy = vi.spyOn(window, 'dispatchEvent');

    await expect(clearAllPlaybackProgress(bucket)).rejects.toBeInstanceOf(AccountChangedError);
    expect(consoleErrorSpy).toHaveBeenCalledWith(
      'Failed to clear playback progress:',
      expect.any(AccountChangedError)
    );
    expect(dispatchSpy).not.toHaveBeenCalledWith(
      expect.objectContaining({ type: 'playback-progress-cleared' })
    );

    dispatchSpy.mockRestore();
  });

  it('resolves to undefined on success', async () => {
    const result = await clearAllPlaybackProgress(bucket);
    expect(result).toBeUndefined();
  });
});
