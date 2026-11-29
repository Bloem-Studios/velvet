import React from 'react';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import SceneLinkReviews from '../SceneLinkReviews';
import {
  decideSceneLinkReview,
  listSceneLinkReviews,
  type MetadataMatchCandidate,
} from '../../platform/admin/metadataApi';
import { VelvetSdkError } from '../../platform/velvet/sdkTransport';

vi.mock('../../platform/admin/metadataApi', () => ({
  decideSceneLinkReview: vi.fn(),
  listSceneLinkReviews: vi.fn(),
}));

const provider = { id: 'provider-1', key: 'stashdb', name: 'StashDB' } as never;

const item = (overrides: Partial<MetadataMatchCandidate>): MetadataMatchCandidate => ({
  id: 'item-1',
  providerId: 'provider-1',
  libraryId: 'library-1',
  entityId: 'scene-1',
  entityKind: 'scene',
  kind: 'studio_conflict',
  externalId: 'remote-studio',
  displayName: 'Provider Studio',
  status: 'pending',
  available: true,
  reviewedBy: '',
  evidence: {},
  observedAt: '2026-11-09T12:00:00Z',
  reviewedAt: null,
  updatedAt: '2026-11-09T12:00:00Z',
  localEntities: [{ id: 'studio-1', kind: 'studio', name: 'Operator Studio', sceneCount: 4 }],
  ...overrides,
});

const renderReviews = () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const invalidate = vi.spyOn(client, 'invalidateQueries');
  const view = render(
    <QueryClientProvider client={client}>
      <SceneLinkReviews libraryId="library-1" sceneId="scene-1" provider={provider} />
    </QueryClientProvider>
  );
  return { client, invalidate, ...view };
};

describe('SceneLinkReviews', () => {
  beforeEach(() => {
    vi.mocked(listSceneLinkReviews).mockReset();
    vi.mocked(decideSceneLinkReview).mockReset();
  });

  it('renders nothing once the provider holds nothing for review', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([]);
    const { container } = renderReviews();
    expect(screen.getByRole('status')).toHaveTextContent('Loading reviews from StashDB…');
    await waitFor(() => expect(container).toBeEmptyDOMElement());
  });

  // A cross-provider performer identity item is about two performers, not this scene's links,
  // so the scene's linking review does not show it.
  it('leaves out performer identity items', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([
      item({ kind: 'performer_identity', entityKind: 'performer' }),
    ]);
    const { container } = renderReviews();
    await waitFor(() => expect(container).toBeEmptyDOMElement());
  });

  it('reports a failed load and retries it', async () => {
    vi.mocked(listSceneLinkReviews)
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue([]);
    const { container } = renderReviews();
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('Reviews from StashDB could not be loaded.');
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }));
    await waitFor(() => expect(container).toBeEmptyDOMElement());
    expect(listSceneLinkReviews).toHaveBeenCalledTimes(2);
  });

  it('shows a studio conflict and replaces the studio', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([item({})]);
    vi.mocked(decideSceneLinkReview).mockResolvedValue(item({ status: 'matched' }));
    const { invalidate } = renderReviews();

    const conflict = await screen.findByRole('group', { name: /studio from StashDB/i });
    expect(conflict).toHaveTextContent(
      'StashDB says Provider Studio. This scene has Operator Studio.'
    );
    fireEvent.click(within(conflict).getByRole('button', { name: 'Use Provider Studio' }));

    await waitFor(() =>
      expect(decideSceneLinkReview).toHaveBeenCalledWith(
        'library-1',
        'provider-1',
        'item-1',
        'replace',
        undefined
      )
    );
    for (const queryKey of [
      ['velvet', 'scene-link-reviews', 'library-1'],
      ['velvet', 'scene', 'scene-1'],
      ['velvet', 'scenes'],
      ['velvet', 'review-inbox', 'library-1'],
    ]) {
      await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey }));
    }
  });

  it('keeps the scene studio', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([item({})]);
    vi.mocked(decideSceneLinkReview).mockResolvedValue(item({ status: 'keep_separate' }));
    renderReviews();

    fireEvent.click(await screen.findByRole('button', { name: 'Keep Operator Studio' }));
    await waitFor(() =>
      expect(decideSceneLinkReview).toHaveBeenCalledWith(
        'library-1',
        'provider-1',
        'item-1',
        'keep',
        undefined
      )
    );
  });

  it('tells same-name choices of a performer tie apart', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([
      item({
        id: 'tie-1',
        kind: 'performer_tie',
        externalId: 'remote-sam',
        displayName: 'Sam',
        localEntities: [
          {
            id: '0193aaaa-0000-7000-8000-00000000aaaa',
            kind: 'performer',
            name: 'Sam',
            sceneCount: 12,
          },
          {
            id: '0193aaaa-0000-7000-8000-00000000bbbb',
            kind: 'performer',
            name: 'Sam',
            sceneCount: 1,
          },
        ],
      }),
    ]);
    vi.mocked(decideSceneLinkReview).mockResolvedValue(item({ status: 'matched' }));
    renderReviews();

    const tie = await screen.findByRole('group', { name: /performer from StashDB/i });
    expect(tie).toHaveTextContent('StashDB names Sam. Several performers here match that name.');
    const busy = within(tie).getByRole('button', { name: 'Link Sam, 12 scenes, ID 0000aaaa' });
    const quiet = within(tie).getByRole('button', { name: 'Link Sam, 1 scene, ID 0000bbbb' });
    expect(busy).not.toBe(quiet);
    expect(within(tie).getByRole('link', { name: 'View Sam, ID 0000bbbb' })).toHaveAttribute(
      'href',
      '/performer/0193aaaa-0000-7000-8000-00000000bbbb'
    );
    expect(within(tie).getByRole('button', { name: 'Create new performer' })).toBeEnabled();
    expect(within(tie).getByRole('button', { name: "Don't link" })).toBeEnabled();
    fireEvent.click(quiet);
    await waitFor(() =>
      expect(decideSceneLinkReview).toHaveBeenCalledWith(
        'library-1',
        'provider-1',
        'tie-1',
        'matched',
        '0193aaaa-0000-7000-8000-00000000bbbb'
      )
    );
  });

  it('offers a new studio for a studio tie and shows a refusal', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([
      item({
        id: 'tie-2',
        kind: 'studio_tie',
        localEntities: [
          { id: 'studio-1', kind: 'studio', name: 'Duplicate', sceneCount: 0 },
          { id: 'studio-2', kind: 'studio', name: 'duplicate', sceneCount: 3 },
        ],
      }),
    ]);
    vi.mocked(decideSceneLinkReview).mockRejectedValue(
      new VelvetSdkError('This provider result is already matched to another entity.', 'x')
    );
    renderReviews();

    fireEvent.click(await screen.findByRole('button', { name: 'Create new studio' }));
    await waitFor(() =>
      expect(decideSceneLinkReview).toHaveBeenCalledWith(
        'library-1',
        'provider-1',
        'tie-2',
        'keep_separate',
        undefined
      )
    );
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'This provider result is already matched to another entity.'
    );
  });

  it('reloads a conflict the server reports as out of date', async () => {
    vi.mocked(listSceneLinkReviews)
      .mockResolvedValueOnce([item({})])
      .mockResolvedValue([
        item({
          localEntities: [{ id: 'studio-9', kind: 'studio', name: 'New Studio', sceneCount: 1 }],
        }),
      ]);
    vi.mocked(decideSceneLinkReview).mockRejectedValue(
      new VelvetSdkError(
        "This scene's studio changed since the review was recorded. Check the scene's studio, then decide again.",
        'metadata_match_stale'
      )
    );
    renderReviews();

    fireEvent.click(await screen.findByRole('button', { name: 'Use Provider Studio' }));
    expect(await screen.findByRole('button', { name: 'Keep New Studio' })).toBeEnabled();
    expect(screen.getByRole('alert')).toHaveTextContent("This scene's studio changed");
  });

  // The claim is this provider's; a source line names the scene's own studio, so
  // it is never read as the claim's source. Ties name the provider and carry no source line.
  it('attributes the scene studio, not the claim, to where it came from', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([
      item({
        localEntities: [
          {
            id: 'studio-1',
            kind: 'studio',
            name: 'Operator Studio',
            sceneCount: 4,
            linkSource: {
              kind: 'provider',
              providerId: 'provider-2',
              providerKey: 'theporndb',
              providerName: 'ThePornDB',
              noLongerReturned: true,
            },
          },
        ],
      }),
    ]);
    renderReviews();
    const card = await screen.findByRole('group', { name: 'Review studio from StashDB' });
    expect(
      within(card).getByText('StashDB says Provider Studio. This scene has Operator Studio.')
    ).toBeVisible();
    expect(
      within(card).getByText('Operator Studio came from ThePornDB, which no longer returns it.')
    ).toBeVisible();
    expect(within(card).queryByText(/^From |^No longer returned by /)).not.toBeInTheDocument();
  });

  it.each([
    [
      'performer_tie',
      'Review performer from StashDB',
      'StashDB names Provider Studio. Several performers here match that name.',
    ],
    [
      'studio_tie',
      'Review studio from StashDB',
      'StashDB names Provider Studio. Several studios here match that name.',
    ],
  ])('names the provider of a %s and adds no source line', async (kind, label, sentence) => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([
      item({
        kind: kind as MetadataMatchCandidate['kind'],
        localEntities: [
          {
            id: 'entity-1',
            kind: kind === 'performer_tie' ? 'performer' : 'studio',
            name: 'Same Name',
            sceneCount: 2,
            linkSource: { kind: 'manual', noLongerReturned: false },
          },
        ],
      }),
    ]);
    renderReviews();
    const card = await screen.findByRole('group', { name: label });
    expect(within(card).getByText(sentence)).toBeVisible();
    expect(within(card).queryByText(/came from|added by hand/)).not.toBeInTheDocument();
  });
});
