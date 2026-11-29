import React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import PerformerSplits from '../PerformerSplits';
import {
  listCatalogEntitySplits,
  unsplitCatalogEntity,
  type CatalogEntitySplitEvent,
} from '../../platform/admin/catalogEntitiesApi';
import { refreshCatalogEntity } from '../../platform/admin/catalogEntitiesQueries';
import { VelvetSdkError } from '../../platform/velvet/velvetSdkError';

const splits: CatalogEntitySplitEvent[] = [
  {
    id: 'split-1',
    entityId: 'corinne',
    newEntityId: 'corinne-au',
    newEntityName: 'Corinne (AU)',
    reason: 'automatic',
    occurredAt: '2026-11-19T00:00:00Z',
  },
  {
    id: 'split-2',
    entityId: 'corinne',
    newEntityId: 'corinne-us',
    newEntityName: 'Corinne (US)',
    reason: 'automatic',
    occurredAt: '2026-11-19T00:00:01Z',
  },
  {
    id: 'split-0',
    entityId: 'corinne',
    newEntityId: 'corinne-uk',
    newEntityName: '',
    reason: 'automatic',
    occurredAt: '2026-11-18T00:00:00Z',
    reversedAt: '2026-11-19T01:00:00Z',
  },
];

vi.mock('../../platform/admin/catalogEntitiesApi', () => ({
  listCatalogEntitySplits: vi.fn(),
  unsplitCatalogEntity: vi.fn(),
}));
vi.mock('../../platform/admin/catalogEntitiesQueries', () => ({ refreshCatalogEntity: vi.fn() }));

const renderSplits = (entityId: string, onJoined?: (survivorId: string) => void) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <PerformerSplits libraryId="library-1" entityId={entityId} onJoined={onJoined} />
    </QueryClientProvider>
  );
};

describe('PerformerSplits', () => {
  beforeEach(() => {
    vi.mocked(listCatalogEntitySplits).mockReset().mockResolvedValue(splits);
    // The unsplit answers with the performer the page shows now: the split-off one is merged away.
    vi.mocked(unsplitCatalogEntity)
      .mockReset()
      .mockImplementation(async (_library, entityId) =>
        entityId === 'corinne-au' ? 'corinne' : entityId
      );
    vi.mocked(refreshCatalogEntity).mockReset();
  });

  it('lists the performer’s splits and joins one back', async () => {
    renderSplits('corinne');
    expect(await screen.findByText('Split Corinne (AU) out of this record.')).toBeTruthy();
    expect(screen.getByText('Joined back')).toBeTruthy();
    fireEvent.click(screen.getAllByRole('button', { name: 'Join again' })[0]);
    await waitFor(() =>
      expect(vi.mocked(unsplitCatalogEntity)).toHaveBeenCalledWith(
        'library-1',
        'corinne',
        'split-1'
      )
    );
    // The split-off performer's graph is gone; the record is refreshed.
    await waitFor(() =>
      expect(vi.mocked(refreshCatalogEntity)).toHaveBeenCalledWith(
        expect.anything(),
        'library-1',
        'performer',
        'corinne-au',
        'deleted'
      )
    );
  });

  // Joining back from the split-off performer's own page removes that performer: the editor is
  // taken to the record it joined (it stayed on the deleted page).
  it('takes the split-off performer’s editor to the record it joined', async () => {
    const onJoined = vi.fn();
    renderSplits('corinne-au', onJoined);
    expect(await screen.findAllByText('Split out of another record.')).toHaveLength(3);
    fireEvent.click(screen.getAllByRole('button', { name: 'Join again' })[0]);
    await waitFor(() => expect(onJoined).toHaveBeenCalledWith('corinne'));
  });

  it('marks only the split being joined as joining', async () => {
    vi.mocked(unsplitCatalogEntity).mockReturnValue(new Promise(() => undefined));
    renderSplits('corinne');
    await screen.findByText('Split Corinne (AU) out of this record.');
    fireEvent.click(screen.getAllByRole('button', { name: 'Join again' })[0]);
    expect(await screen.findByRole('button', { name: 'Joining…' })).toBeTruthy();
    expect(screen.getAllByRole('button', { name: 'Join again' })).toHaveLength(1);
  });

  it('says the splits could not be loaded', async () => {
    vi.mocked(listCatalogEntitySplits).mockRejectedValue(new Error('offline'));
    renderSplits('corinne');
    expect((await screen.findByRole('alert')).textContent).toContain(
      "This performer's splits could not be loaded."
    );
  });

  // A split person merged into another performer since: the editor names that performer and links
  // to it, where the merge can be undone.
  it('names the performer a split person was merged into', async () => {
    vi.mocked(unsplitCatalogEntity).mockRejectedValue(
      new VelvetSdkError(
        'merged',
        'performer_split_participant_merged',
        { status: 409, method: 'POST' },
        { mergedIntoId: 'corinne-elsewhere', mergedIntoName: 'Corinne Elsewhere' }
      )
    );
    renderSplits('corinne');
    await screen.findByText('Split Corinne (AU) out of this record.');
    fireEvent.click(screen.getAllByRole('button', { name: 'Join again' })[0]);
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toContain(
      'A performer of this split was merged into Corinne Elsewhere since. Unmerge it from Corinne Elsewhere first, then join again.'
    );
    expect(screen.getByRole('link', { name: 'Open that performer' }).getAttribute('href')).toBe(
      '/performer/corinne-elsewhere/edit?library=library-1'
    );
  });
});
