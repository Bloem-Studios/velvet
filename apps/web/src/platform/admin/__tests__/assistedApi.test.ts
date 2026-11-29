import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  applyAssistedPreview,
  createAutoTagPreview,
  createFilenamePreview,
  getAssistedPreview,
} from '../assistedApi';

const preview = {
  id: 'preview-1',
  libraryId: 'library-1',
  type: 'filename',
  parser: 'velvet-delimited',
  parserVersion: '1.0.0',
  scope: { sceneIds: ['scene-1'] },
  evidenceDigest: 'a'.repeat(64),
  counts: { scenes: 1, proposals: 2, conflicts: 1, fields: 1, relations: 1 },
  proposals: [
    {
      id: 'proposal-1',
      sceneId: 'scene-1',
      kind: 'field',
      field: 'title',
      targetEntityId: '',
      targetKind: '',
      targetName: '',
      value: 'Moonlight',
      confidence: 0.95,
      conflict: false,
      conflictReason: '',
      evidence: {
        origin: 'filename',
        version: '1.0.0',
        inputDigest: 'b'.repeat(64),
        filename: 'Studio - 2026-08-10 - Moonlight.mp4',
        matchedValue: 'Moonlight',
      },
    },
    {
      id: 'proposal-2',
      sceneId: 'scene-1',
      kind: 'relationship',
      field: '',
      targetEntityId: '',
      targetKind: 'performer',
      targetName: 'Unknown performer',
      value: null,
      confidence: 0.8,
      conflict: true,
      conflictReason: 'No existing performer matched this filename value.',
      evidence: {
        origin: 'filename',
        version: '1.0.0',
        inputDigest: 'c'.repeat(64),
        filename: 'Studio - 2026-08-10 - Moonlight.mp4',
        matchedValue: 'Unknown performer',
      },
    },
  ],
  consequences: { metadataChanges: 1, physicalChanges: 0, outboundSubmissions: 0 },
  createdAt: '2026-08-11T12:00:00Z',
};

const job = {
  id: 'job-1',
  libraryId: 'library-1',
  type: 'assisted_apply',
  idempotencyKey: 'apply-preview-1',
  parentJobId: '',
  status: 'queued',
  progress: { current: 0, total: 1, unit: 'proposals' },
  attempt: 0,
  maxAttempts: 3,
  cancellationRequestedAt: null,
  result: null,
  error: { code: '', message: '' },
  startedAt: null,
  completedAt: null,
  createdAt: preview.createdAt,
  updatedAt: preview.createdAt,
  subtasks: [],
};

describe('assistedApi', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('uses bounded preview, retrieval, and apply routes', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify(preview)))
      .mockResolvedValueOnce(new Response(JSON.stringify({ ...preview, type: 'auto_tag' })))
      .mockResolvedValueOnce(new Response(JSON.stringify(preview)))
      .mockResolvedValueOnce(new Response(JSON.stringify(job)));
    vi.stubGlobal('fetch', fetchMock);

    await createFilenamePreview('library-1', ['scene-1']);
    await createAutoTagPreview('library-1', {
      sceneIds: ['scene-1'],
      sourceIds: ['source-1'],
      targetKinds: ['performer', 'tag'],
      excludedEntityIds: ['tag-excluded'],
      includeAncestors: true,
    });
    await getAssistedPreview('library-1', 'preview-1');
    await applyAssistedPreview('library-1', 'preview-1', 'apply-preview-1');

    const requests = fetchMock.mock.calls.map(([request]) => request as Request);
    expect(new URL(requests[1].url).pathname).toBe(
      '/api/v1/libraries/library-1/assisted/auto-tag-previews'
    );
    expect(requests[1].method).toBe('POST');
    await expect(requests[1].json()).resolves.toEqual({
      sceneIds: ['scene-1'],
      sourceIds: ['source-1'],
      targetKinds: ['performer', 'tag'],
      excludedEntityIds: ['tag-excluded'],
      includeAncestors: true,
      dryRun: true,
    });
    expect(new URL(requests[3].url).pathname).toBe(
      '/api/v1/libraries/library-1/assisted/previews/preview-1/apply'
    );
    expect(requests[3].method).toBe('POST');
    await expect(requests[3].json()).resolves.toEqual({ idempotencyKey: 'apply-preview-1' });
  });
});
