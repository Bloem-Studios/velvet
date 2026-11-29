import React from 'react';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import CatalogEntityEditDialog from '../CatalogEntityEditDialog';
import { queryKeys } from '../../platform/query/keys';

// The editor loads the studio parent picker and performer body fields through
// TanStack Query; keep those requests pending so the tests stay offline.
vi.mock('../../platform/admin/catalogEntitiesApi', () => ({
  getCatalogEntity: vi.fn(() => new Promise(() => {})),
  listCatalogEntityDirectorySummary: vi.fn(() => new Promise(() => {})),
  updateCatalogEntity: vi.fn(),
}));

const renderWithQueryClient = (ui: React.ReactElement) => {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(ui, {
    wrapper: ({ children }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  });
};

vi.mock('../EntityMetadataRefresh', () => ({
  default: () => (
    <section aria-label="Metadata providers">
      <button type="button">First provider match</button>
      <div style={{ height: 1000 }}>Provider results</div>
      <button type="button">Last provider match</button>
    </section>
  ),
}));

describe('CatalogEntityEditDialog', () => {
  it('closes the studio editor when the backdrop is clicked', () => {
    const Editor = () => {
      const [isOpen, setIsOpen] = React.useState(true);
      return (
        <CatalogEntityEditDialog
          isOpen={isOpen}
          entityId="studio-1"
          entityName="Example studio"
          entityKind="studio"
          libraryId="library-1"
          onClose={() => setIsOpen(false)}
        />
      );
    };
    renderWithQueryClient(<Editor />);

    const backdrop = screen.getByRole('dialog').parentElement!;
    fireEvent.pointerDown(backdrop);
    fireEvent.pointerUp(backdrop);
    fireEvent.click(backdrop);

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it.each(['performer', 'studio'] as const)(
    'contains long %s provider results in a scrollable body with fixed actions',
    (entityKind) => {
      renderWithQueryClient(
        <CatalogEntityEditDialog
          isOpen
          entityId="entity-1"
          entityName="Example entity"
          entityKind={entityKind}
          libraryId="library-1"
          onClose={vi.fn()}
        />
      );

      const dialog = screen.getByRole('dialog');
      const body = within(dialog).getByRole('region', { name: 'Metadata providers' }).parentElement;
      const footer = within(dialog).getByRole('button', { name: 'Done' }).closest('footer');

      expect(body).toHaveClass('min-h-0', 'flex-1', 'overflow-y-auto', 'overscroll-contain');
      expect(dialog.querySelector('header')).toHaveClass('shrink-0');
      expect(footer).toHaveClass('shrink-0');
      expect(body).not.toContainElement(footer);
      expect(body).toContainElement(
        within(dialog).getByRole('button', { name: 'Last provider match' })
      );
    }
  );

  it('keeps inside clicks and drags that start inside from dismissing the editor', () => {
    const onClose = vi.fn();
    renderWithQueryClient(
      <CatalogEntityEditDialog
        isOpen
        entityId="studio-1"
        entityName="Example studio"
        entityKind="studio"
        libraryId="library-1"
        onClose={onClose}
      />
    );
    const dialog = screen.getByRole('dialog');
    const backdrop = dialog.parentElement!;
    const matchButton = within(dialog).getByRole('button', { name: 'First provider match' });

    fireEvent.pointerDown(matchButton);
    fireEvent.pointerUp(matchButton);
    fireEvent.click(matchButton);
    expect(onClose).not.toHaveBeenCalled();

    fireEvent.pointerDown(matchButton);
    fireEvent.pointerUp(backdrop);
    fireEvent.click(backdrop);
    expect(onClose).not.toHaveBeenCalled();
  });

  it('keeps Done, close-button and Escape dismissal working', () => {
    const onClose = vi.fn();
    renderWithQueryClient(
      <CatalogEntityEditDialog
        isOpen
        entityId="entity-1"
        entityName="Example entity"
        entityKind="performer"
        libraryId="library-1"
        onClose={onClose}
      />
    );

    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    fireEvent.click(screen.getByRole('button', { name: 'Close', exact: true }));
    fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(3);
  });

  it('reads the performer from the same cache entry as the performer page', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(queryKeys.catalogEntity('library-1', 'performer-1'), {
      entity: { id: 'performer-1', kind: 'performer', name: 'Cached Name', description: '' },
      externalAliases: [],
      metadataClaims: [],
    });
    render(
      <QueryClientProvider client={client}>
        <CatalogEntityEditDialog
          isOpen
          entityId="performer-1"
          entityName="Cached Name"
          entityKind="performer"
          libraryId="library-1"
          onClose={vi.fn()}
        />
      </QueryClientProvider>
    );

    expect(await screen.findByDisplayValue('Cached Name')).toBeInTheDocument();
  });
});
