import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import AssistedCurationAdmin from '../AssistedCurationAdmin';

describe('AssistedCurationAdmin', () => {
  afterEach(() => vi.unstubAllGlobals());

  it('requires a reviewed preview before applying metadata-only changes', async () => {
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
            filename: 'Acme - 2026-08-10 - Moonlight.mp4',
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
            filename: 'Acme - 2026-08-10 - Moonlight.mp4',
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
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const request = input instanceof Request ? input : new Request(String(input), init);
      const url = new URL(request.url).pathname + new URL(request.url).search;
      if (url.startsWith('/api/v1/libraries?')) {
        return new Response(
          JSON.stringify({
            items: [{ id: 'library-1', name: 'Main', createdAt: 'now', updatedAt: 'now' }],
            nextCursor: null,
          })
        );
      }
      if (url.endsWith('/filename-previews')) return new Response(JSON.stringify(preview));
      if (url.endsWith('/apply')) return new Response(JSON.stringify(job));
      throw new Error(`Unexpected request ${url} ${request.method}`);
    });
    vi.stubGlobal('fetch', fetchMock);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <AssistedCurationAdmin />
      </QueryClientProvider>
    );

    fireEvent.change(await screen.findByLabelText(/^Scene IDs/), { target: { value: 'scene-1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Preview filename claims' }));

    expect(await screen.findAllByText('Acme - 2026-08-10 - Moonlight.mp4')).toHaveLength(2);
    expect(screen.getByText('No existing performer matched this filename value.')).toBeTruthy();
    expect(screen.getByText('1 metadata change')).toBeTruthy();
    expect(screen.getByText('0 files changed or deleted')).toBeTruthy();
    expect(screen.getByText('0 outbound submissions')).toBeTruthy();
    expect(screen.getByText('velvet-delimited · version 1.0.0')).toBeTruthy();

    const apply = screen.getByRole('button', { name: 'Apply reviewed changes' });
    expect(apply).toBeDisabled();
    expect(
      fetchMock.mock.calls.some(([url]) =>
        (url instanceof Request ? url.url : String(url)).endsWith('/apply')
      )
    ).toBe(false);

    fireEvent.click(screen.getByLabelText(/I reviewed the evidence and conflicts/i));
    fireEvent.click(apply);
    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(([url]) =>
          (url instanceof Request ? url.url : String(url)).endsWith('/apply')
        )
      ).toBe(true)
    );
    expect(await screen.findByText(/Queued operation job-1/i)).toBeTruthy();
  });

  it('allows Auto Tag previews scoped only by source', async () => {
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url =
        input instanceof Request
          ? new URL(input.url).pathname + new URL(input.url).search
          : String(input);
      if (url.startsWith('/api/v1/libraries?')) {
        return new Response(
          JSON.stringify({
            items: [{ id: 'library-1', name: 'Main', createdAt: 'now', updatedAt: 'now' }],
            nextCursor: null,
          })
        );
      }
      if (url.endsWith('/auto-tag-previews')) {
        return new Response(
          JSON.stringify({
            id: 'preview-source',
            libraryId: 'library-1',
            type: 'auto_tag',
            parser: 'velvet-path-match',
            parserVersion: '1.0.0',
            scope: { sceneIds: [], sourceIds: ['source-1'] },
            evidenceDigest: 'a'.repeat(64),
            counts: { scenes: 0, proposals: 0, conflicts: 0, fields: 0, relations: 0 },
            proposals: [],
            consequences: { metadataChanges: 0, physicalChanges: 0, outboundSubmissions: 0 },
            createdAt: '2026-08-11T12:00:00Z',
          })
        );
      }
      throw new Error(`Unexpected request ${url}`);
    });
    vi.stubGlobal('fetch', fetchMock);
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <AssistedCurationAdmin />
      </QueryClientProvider>
    );

    fireEvent.change(await screen.findByLabelText('Workflow'), { target: { value: 'auto_tag' } });
    fireEvent.change(screen.getByLabelText(/Source IDs/), { target: { value: 'source-1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Preview Auto Tag matches' }));

    await waitFor(() =>
      expect(
        fetchMock.mock.calls.some(([input]) => {
          const request = input instanceof Request ? input : null;
          return request?.url.endsWith('/auto-tag-previews') && request.method === 'POST';
        })
      ).toBe(true)
    );
  });
});
