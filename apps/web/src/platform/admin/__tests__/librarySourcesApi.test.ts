import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  createLibrary,
  createLibrarySource,
  deleteLibrary,
  deleteLibrarySource,
  LibraryNotEmptyError,
  listLibrarySources,
  updateLibrarySource,
} from '../librarySourcesApi';

const source = {
  id: 'source-1',
  libraryId: 'library-1',
  name: 'Main library',
  kind: 'filesystem' as const,
  locator: '/media/main',
  enabled: true,
  createdAt: '2026-08-09T12:00:00Z',
  updatedAt: '2026-08-09T12:00:00Z',
};

const jsonResponse = (value: unknown, init?: ResponseInit): Response =>
  new Response(JSON.stringify(value), {
    ...init,
    headers: { 'Content-Type': 'application/json', ...init?.headers },
  });

describe('librarySourcesApi', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('uses the versioned same-origin API for the complete source lifecycle', async () => {
    const library = {
      id: 'library-1',
      name: 'Main Collection',
      createdAt: '2026-08-09T12:00:00Z',
      updatedAt: '2026-08-09T12:00:00Z',
    };
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse(library, { status: 201 }))
      .mockResolvedValueOnce(jsonResponse({ items: [source], nextCursor: null }))
      .mockResolvedValueOnce(jsonResponse(source, { status: 201 }))
      .mockResolvedValueOnce(jsonResponse({ ...source, enabled: false }, { status: 200 }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }));
    vi.stubGlobal('fetch', fetchMock);

    await createLibrary({ name: 'Main Collection' });
    await expect(listLibrarySources(library.id)).resolves.toEqual([source]);
    await createLibrarySource(library.id, {
      name: source.name,
      kind: source.kind,
      locator: source.locator,
      enabled: true,
    });
    await updateLibrarySource(library.id, source.id, { enabled: false });
    await deleteLibrarySource(library.id, source.id);

    const requests = fetchMock.mock.calls.map(([request]) => request as Request);
    expect(requests.map((request) => new URL(request.url).pathname)).toEqual([
      '/api/v1/libraries',
      '/api/v1/libraries/library-1/sources',
      '/api/v1/libraries/library-1/sources',
      '/api/v1/libraries/library-1/sources/source-1',
      '/api/v1/libraries/library-1/sources/source-1',
    ]);
    expect(requests.map((request) => request.method)).toEqual([
      'POST',
      'GET',
      'POST',
      'PATCH',
      'DELETE',
    ]);
    await expect(requests[3].json()).resolves.toEqual({ enabled: false });
  });

  it('surfaces the server error message without exposing response internals', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        jsonResponse(
          {
            error: { code: 'library_source_conflict', message: 'That source already exists.' },
          },
          { status: 409 }
        )
      )
    );

    await expect(listLibrarySources('library-1')).rejects.toThrow('That source already exists.');
  });

  it('translates network failures into a stable error', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('internal network detail')));
    await expect(listLibrarySources('library-1')).rejects.toThrow(
      'Velvet Server could not be reached.'
    );
  });

  it('maps a library_not_empty refusal to LibraryNotEmptyError with its contents', async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      jsonResponse(
        {
          error: {
            code: 'library_not_empty',
            message: 'Library still has content.',
            details: { sourceCount: 2, sceneCount: 7 },
          },
        },
        { status: 409 }
      )
    );
    vi.stubGlobal('fetch', fetchMock);

    const error = await deleteLibrary('library-1').catch((caught: unknown) => caught);
    expect(error).toBeInstanceOf(LibraryNotEmptyError);
    expect((error as LibraryNotEmptyError).contents).toEqual({ sourceCount: 2, sceneCount: 7 });

    await deleteLibrary('library-1', { confirm: true }).catch(() => undefined);
    const request = fetchMock.mock.calls[1][0] as Request;
    expect(request.method).toBe('DELETE');
    expect(new URL(request.url).searchParams.get('confirm')).toBe('library-1');
  });
});
