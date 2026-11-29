import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

import LinkSourceNote from '../LinkSourceNote';
import { linkSourceLabel, linkSourceSentence, type SceneLinkSource } from '../linkSource';
import SceneEditDialog from '../SceneEditDialog';
import * as catalogApi from '../../platform/admin/catalogEntitiesApi';

describe('link provenance', () => {
  it('names the source of a link and marks one its provider no longer returns', () => {
    expect(linkSourceLabel(undefined)).toBeNull();
    expect(linkSourceLabel({ kind: 'manual', noLongerReturned: false })).toBe('Added by hand');
    expect(
      linkSourceLabel({
        kind: 'provider',
        providerId: 'p',
        providerKey: 'stashdb',
        providerName: 'StashDB',
        noLongerReturned: false,
      })
    ).toBe('From StashDB');
    expect(
      linkSourceLabel({ kind: 'provider', providerKey: 'stashdb', noLongerReturned: true })
    ).toBe('No longer returned by stashdb');
  });

  it('labels imported links and summarizes the ranked providers', () => {
    const imported = { kind: 'imported', noLongerReturned: false } satisfies SceneLinkSource;
    expect(linkSourceLabel(imported)).toBe('Imported');
    expect(linkSourceSentence('Gia', imported)).toBe('Gia was imported.');

    const twoProviders = {
      kind: 'provider',
      providerName: 'StashDB',
      noLongerReturned: false,
      providers: [
        { providerId: 's', providerKey: 'stashdb', providerName: 'StashDB' },
        { providerId: 't', providerKey: 'theporndb', providerName: 'ThePornDB' },
      ],
    } satisfies SceneLinkSource;
    expect(linkSourceLabel(twoProviders)).toBe('From StashDB and ThePornDB');
    expect(linkSourceSentence('Gia', twoProviders)).toBe('Gia came from StashDB and ThePornDB.');
    const threeProviders = {
      ...twoProviders,
      providers: [
        { providerId: 's', providerKey: 'stashdb', providerName: 'StashDB' },
        { providerId: 't', providerKey: 'theporndb', providerName: 'ThePornDB' },
        { providerId: 'b', providerKey: 'babepedia', providerName: 'Babepedia' },
      ],
    };
    expect(linkSourceLabel(threeProviders)).toBe('From StashDB +2');
    expect(linkSourceSentence('Gia', threeProviders)).toBe('Gia came from StashDB +2.');
  });

  it('renders nothing for a viewer, whose entities carry no source', () => {
    const { container } = render(<LinkSourceNote />);
    expect(container).toBeEmptyDOMElement();
  });

  it('shows link sources in the scene editor and explains that a removal is remembered', async () => {
    const user = userEvent.setup();
    vi.spyOn(catalogApi, 'listCatalogEntities').mockResolvedValue({
      items: [],
      total: 0,
      nextCursor: null,
    });
    const tag = (
      id: string,
      name: string,
      linkSource: catalogApi.CatalogEntity['linkSource']
    ): catalogApi.CatalogEntity => ({
      id,
      name,
      kind: 'tag',
      libraryId: 'main',
      description: '',
      parentId: null,
      sceneCount: 0,
      artworkState: 'missing',
      artworkUrl: '',
      createdAt: '',
      updatedAt: '',
      linkSource,
    });
    render(
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <SceneEditDialog
          isOpen
          sceneTitle="Scene"
          libraryId="main"
          relationships={{
            performer: [],
            studio: [],
            tag: [
              tag('provider-tag', 'Provider tag', {
                kind: 'provider',
                providerName: 'StashDB',
                noLongerReturned: true,
              }),
              tag('manual-tag', 'Manual tag', { kind: 'manual', noLongerReturned: false }),
              tag('current-tag', 'Current tag', {
                kind: 'provider',
                providerName: 'StashDB',
                noLongerReturned: false,
              }),
            ],
            group: [],
          }}
          visibleKinds={['tag']}
          unavailableKinds={[]}
          isSaving={false}
          onClose={vi.fn()}
          onSave={vi.fn()}
        />
      </QueryClientProvider>
    );
    expect(screen.getByText('No longer returned by StashDB')).toBeVisible();
    expect(screen.getByText('Added by hand')).toBeVisible();
    // The scene page lists links without these notes; the edit dialog keeps them.
    expect(screen.getByText('From StashDB')).toBeVisible();
    expect(screen.queryByRole('note')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Remove Provider tag' }));
    expect(screen.getByRole('note')).toHaveTextContent(
      'Removing Provider tag: metadata providers will not add it back to this scene. Adding it back here undoes this.'
    );
  });
});
