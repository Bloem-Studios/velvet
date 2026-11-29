import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// The guard is installed at startup; the playback sessions it clears on expiry load only then, so
// an expiry can arrive before that chunk has. The account must still be retired at once, and the
// sign-out run once, in the order the sign-out button runs it.
const state = vi.hoisted(() => ({
  calls: [] as string[],
  begins: 0,
  chunk: { release: null as (() => void) | null, fail: false },
}));

vi.mock('../../../modules/user-data/accountState', () => ({
  beginOfflineLogout: () => {
    state.calls.push('retire');
    state.begins += 1;
    return state.begins === 1;
  },
  finishOfflineAccountRetirement: async () => {
    state.calls.push('finish retirement');
  },
}));
vi.mock('../../../modules/user-data/accountBuckets', () => ({
  publishAccountChange: () => state.calls.push('publish account change'),
}));
vi.mock('../logout', () => ({ submitLogout: () => state.calls.push('submit sign-out') }));
// The playback chunk arrives when the test releases it (registered per test: vi.resetModules
// keeps a factory's first result).
const playbackChunk = () =>
  vi.doMock('../../velvet/playbackSessions', async () => {
    await new Promise<void>((resolve) => {
      state.chunk.release = resolve;
    });
    if (state.chunk.fail) throw new Error('chunk failed to load');
    return { clearPlaybackSessions: () => state.calls.push('clear playback sessions') };
  });

const expired = () =>
  new Response(null, { status: 401, headers: { 'X-Velvet-Session-Expired': 'true' } });

describe('an expired session before the playback chunk has loaded', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    vi.resetModules();
    state.calls = [];
    state.begins = 0;
    state.chunk.fail = false;
    state.chunk.release = null;
    playbackChunk();
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  const install = async () => {
    globalThis.fetch = vi.fn().mockImplementation(async () => expired());
    const { installSessionExpiryFetchGuard } = await import('../sessionExpiry');
    installSessionExpiryFetchGuard();
  };

  it('retires the account at once and signs out once the chunk loads, in order', async () => {
    await install();
    await globalThis.fetch('/api/v1/libraries');
    // Retired before anything awaited; nothing else until the chunk is there.
    expect(state.calls).toEqual(['retire']);
    // A second expired response meanwhile starts nothing more.
    await globalThis.fetch('/api/v1/scenes');
    // The chunk is being fetched (its factory runs), and has not arrived.
    await vi.waitFor(() => expect(state.chunk.release).not.toBeNull());
    expect(state.calls).toEqual(['retire']);

    state.chunk.release!();
    await vi.waitFor(() => expect(state.calls).toContain('submit sign-out'));
    expect(state.calls).toEqual([
      'retire',
      'clear playback sessions',
      'publish account change',
      'finish retirement',
      'submit sign-out',
    ]);
  });

  it('still signs out when the chunk cannot load', async () => {
    state.chunk.fail = true;
    await install();
    await globalThis.fetch('/api/v1/libraries');
    await vi.waitFor(() => expect(state.chunk.release).not.toBeNull());
    expect(state.calls).toEqual(['retire']);
    state.chunk.release!();
    await vi.waitFor(() => expect(state.calls).toContain('submit sign-out'));
    expect(state.calls).toEqual([
      'retire',
      'publish account change',
      'finish retirement',
      'submit sign-out',
    ]);
  });

  it('submits nothing when a sign-out of the page already began', async () => {
    state.begins = 1; // the sign-out button went first
    const { expireSession } = await import('../sessionExpiry');
    await expireSession();
    expect(state.calls).toEqual(['retire']);
  });
});
