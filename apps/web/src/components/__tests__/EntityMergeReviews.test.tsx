import React from 'react';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import EntityMergeReviews from '../EntityMergeReviews';
import SceneLinkReviews from '../SceneLinkReviews';
import {
  decideSceneLinkReview,
  listSceneLinkReviews,
  type MetadataMatchCandidate,
} from '../../platform/admin/metadataApi';

vi.mock('../../platform/admin/metadataApi', () => ({
  decideSceneLinkReview: vi.fn(),
  listSceneLinkReviews: vi.fn(),
}));

const provider = { id: 'provider-1', key: 'stashdb', name: 'StashDB' } as never;

const mergeItem = (overrides: Partial<MetadataMatchCandidate> = {}): MetadataMatchCandidate => ({
  id: 'merge-1',
  providerId: 'provider-1',
  libraryId: 'library-1',
  entityId: 'performer-old',
  entityKind: 'performer',
  kind: 'entity_merge',
  externalId: 'p-new',
  matchedEntityId: 'performer-new',
  displayName: 'New Name',
  status: 'pending',
  available: true,
  reviewedBy: '',
  evidence: { confirmed: true },
  observedAt: '2026-11-09T12:00:00Z',
  reviewedAt: null,
  updatedAt: '2026-11-09T12:00:00Z',
  localEntities: [
    { id: 'performer-old', kind: 'performer', name: 'Old Name' },
    { id: 'performer-new', kind: 'performer', name: 'Survivor' },
  ],
  ...overrides,
});

const renderWith = (element: React.ReactElement) =>
  render(
    <QueryClientProvider
      client={
        new QueryClient({
          defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
        })
      }
    >
      {element}
    </QueryClientProvider>
  );

describe('EntityMergeReviews', () => {
  beforeEach(() => {
    vi.mocked(listSceneLinkReviews).mockReset();
    vi.mocked(decideSceneLinkReview).mockReset();
  });

  it('proposes merging an entity the provider merged upstream and merges on request', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([mergeItem()]);
    vi.mocked(decideSceneLinkReview).mockResolvedValue(mergeItem({ status: 'matched' }));
    renderWith(
      <EntityMergeReviews
        libraryId="library-1"
        entityId="performer-old"
        entityName="Old Name"
        provider={provider}
      />
    );
    const review = await screen.findByRole('group', { name: 'Review merge from StashDB' });
    expect(review).toHaveTextContent('StashDB merged Old Name into Survivor.');
    fireEvent.click(within(review).getByRole('button', { name: 'Merge into Survivor' }));
    await waitFor(() =>
      expect(decideSceneLinkReview).toHaveBeenCalledWith(
        'library-1',
        'provider-1',
        'merge-1',
        'merge'
      )
    );
    expect(await screen.findByRole('status')).toHaveTextContent('Merged Old Name into Survivor.');
  });

  it('says no links moved when the provider did not state the merge', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([mergeItem({ evidence: {} })]);
    renderWith(
      <EntityMergeReviews
        libraryId="library-1"
        entityId="performer-old"
        entityName="Old Name"
        provider={provider}
      />
    );
    const review = await screen.findByRole('group', { name: 'Review merge from StashDB' });
    expect(review).toHaveTextContent(
      'StashDB gives Old Name the ID Survivor already has. Velvet keeps both and moved no links.'
    );
  });

  it('keeps both entities separate and shows a failure', async () => {
    vi.mocked(listSceneLinkReviews).mockResolvedValue([mergeItem()]);
    vi.mocked(decideSceneLinkReview).mockRejectedValue(new Error('Merge failed'));
    renderWith(
      <EntityMergeReviews
        libraryId="library-1"
        entityId="performer-old"
        entityName="Old Name"
        provider={provider}
      />
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Keep separate' }));
    await waitFor(() =>
      expect(decideSceneLinkReview).toHaveBeenCalledWith(
        'library-1',
        'provider-1',
        'merge-1',
        'keep_separate'
      )
    );
    expect(await screen.findByRole('alert')).toHaveTextContent('Merge failed');
  });

  it('ignores scene linking items, and the scene panel ignores merges', async () => {
    const conflict = mergeItem({
      id: 'conflict-1',
      kind: 'studio_conflict',
      entityKind: 'scene',
      entityId: 'scene-1',
      displayName: 'Provider Studio',
      localEntities: [
        {
          id: 'studio-1',
          kind: 'studio',
          name: 'Operator Studio',
          linkSource: { kind: 'manual', noLongerReturned: false },
        },
      ],
    });
    vi.mocked(listSceneLinkReviews).mockResolvedValue([conflict, mergeItem()]);
    const { container } = renderWith(
      <EntityMergeReviews
        libraryId="library-1"
        entityId="performer-old"
        entityName="Old Name"
        provider={provider}
      />
    );
    await screen.findByRole('group', { name: 'Review merge from StashDB' });
    expect(container.querySelectorAll('[role="group"]')).toHaveLength(1);

    renderWith(<SceneLinkReviews libraryId="library-1" sceneId="scene-1" provider={provider} />);
    const studio = await screen.findByRole('group', { name: /studio from StashDB/i });
    // An administrator sees where the scene's current studio came from, named, so it is not
    // read as the source of the provider's claim.
    expect(within(studio).getByText(/was added by hand\.$/)).toBeVisible();
    expect(screen.getAllByRole('group')).toHaveLength(2);
  });
});
