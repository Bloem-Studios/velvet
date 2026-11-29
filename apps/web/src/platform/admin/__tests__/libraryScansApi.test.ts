import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  cancelLibraryScan,
  getLibraryScan,
  listLibraryScans,
  startLibraryScan,
} from '../libraryScansApi';

const scan = {
  id: 'scan-1',
  libraryId: 'library-1',
  status: 'running' as const,
  phase: 'verifying' as const,
  observedFiles: 14,
  hashedFiles: 8,
  unchangedFiles: 5,
  missingFiles: 0,
  failedFiles: 1,
  bytesHashed: 4096,
  sourceErrors: [
    { sourceId: 'source-offline', code: 'source_unavailable', message: 'Source is unavailable.' },
  ],
  startedAt: '2026-08-10T12:00:00Z',
  completedAt: null,
  createdAt: '2026-08-10T12:00:00Z',
  updatedAt: '2026-08-10T12:00:02Z',
};

describe('libraryScansApi', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('uses the versioned same-origin scan lifecycle', async () => {
    const cancelled = { ...scan, status: 'cancelling' as const };
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ items: [scan], nextCursor: null })))
      .mockResolvedValueOnce(new Response(JSON.stringify(scan), { status: 202 }))
      .mockResolvedValueOnce(new Response(JSON.stringify(scan)))
      .mockResolvedValueOnce(new Response(JSON.stringify(cancelled), { status: 202 }));
    vi.stubGlobal('fetch', fetchMock);

    await expect(listLibraryScans('library-1')).resolves.toEqual([scan]);
    await expect(startLibraryScan('library-1')).resolves.toEqual(scan);
    await expect(getLibraryScan('library-1', 'scan-1')).resolves.toEqual(scan);
    await expect(cancelLibraryScan('library-1', 'scan-1')).resolves.toEqual(cancelled);

    const requests = fetchMock.mock.calls.map(([request]) => request as Request);
    expect(requests.map((request) => new URL(request.url).pathname)).toEqual([
      '/api/v1/libraries/library-1/scans',
      '/api/v1/libraries/library-1/scans',
      '/api/v1/libraries/library-1/scans/scan-1',
      '/api/v1/libraries/library-1/scans/scan-1',
    ]);
    expect(requests.map((request) => request.method)).toEqual(['GET', 'POST', 'GET', 'DELETE']);
  });

  it('sends a selected location and retains its scope in the returned job', async () => {
    const scoped = { ...scan, sourceId: 'source-1' };
    const fetchMock = vi.fn(async (request: Request) => {
      expect(await request.json()).toEqual({ sourceId: 'source-1' });
      return new Response(JSON.stringify(scoped), { status: 202 });
    });
    vi.stubGlobal('fetch', fetchMock);
    await expect(startLibraryScan('library-1', 'source-1')).resolves.toEqual(scoped);
    expect(fetchMock).toHaveBeenCalledOnce();
  });
});
