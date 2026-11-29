import React from 'react';
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import CanonicalPerformerEdit from '../CanonicalPerformerEdit';
import CanonicalStudioEdit from '../CanonicalStudioEdit';
import SceneEditDialog from '../../../components/SceneEditDialog';
import { listCatalogEntityDirectorySummary } from '../../../platform/admin/catalogEntitiesApi';

// Full-page editors keep Done (and Cancel and Save while there are changes) in the page header,
// beside the title; nothing sticks over the page. The scene editor dialog keeps
// its footer, after the scrolling area, never over it.

const navigate = vi.hoisted(() => vi.fn());
const route = vi.hoisted(() => ({ id: 'performer-1' }));
vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ id: route.id }),
  useSearch: () => ({ library: 'library-1' }),
  useNavigate: () => navigate,
  useBlocker: () => ({ status: 'idle' }),
}));
vi.mock('../../context/ClientPolicyProvider', () => ({
  useScopedClientPolicy: () => ({ imagesAllowed: true, galleriesAllowed: false }),
}));
vi.mock('../../../platform/velvet/librarySelection', () => ({
  librariesQueryOptions: () => ({
    queryKey: ['velvet', 'libraries'],
    queryFn: () => Promise.resolve([{ id: 'library-1' }]),
  }),
  resolveLibraryId: (_libraries: unknown, preferred: string) => preferred,
}));
vi.mock('../../../components/CatalogEntityMerge', () => ({ default: () => null }));
vi.mock('../../../components/EntityMetadataRefresh', () => ({
  default: () => null,
  PerformerPhotoPicker: () => null,
}));
vi.mock('../../../components/ArtworkFramingEditor', () => ({ default: () => null }));
vi.mock('../../../platform/velvet/generatedAssetsSdk', () => ({
  getCatalogArtwork: vi.fn(() => Promise.resolve({ candidates: [] })),
  selectCatalogArtwork: vi.fn(),
}));
vi.mock('../../../platform/admin/catalogEntitiesApi', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  getCatalogEntity: vi.fn((_library: string, id: string) =>
    Promise.resolve({
      entity: {
        id,
        kind: id.startsWith('studio') ? 'studio' : 'performer',
        name: id.startsWith('studio') ? 'Velvet Studio' : 'Ada',
        description: '',
        parentId: '',
      },
      externalAliases: [],
      metadataClaims: [],
    })
  ),
  listCatalogEntityDirectorySummary: vi.fn(() => Promise.resolve({ items: [] })),
  updateCatalogEntity: vi.fn(),
}));

const renderWithClient = (child: React.ReactNode) =>
  render(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      {child}
    </QueryClientProvider>
  );

/** The page header of an editor: the header inside its article (not a landmark there). */
const editorHeader = (name: string) => {
  const header = screen.getByRole('article', { name }).querySelector('header');
  expect(header).not.toBeNull();
  return header as HTMLElement;
};

const noStickyOverlay = (article: HTMLElement) => {
  expect(article.querySelector('footer')).toBeNull();
  expect(article.querySelector('.sticky, .fixed')).toBeNull();
};

describe('full-page editors', () => {
  beforeEach(() => navigate.mockReset());

  it('puts Done beside the performer title and leaves the same way, with no footer', async () => {
    route.id = 'performer-1';
    renderWithClient(<CanonicalPerformerEdit />);
    await screen.findByRole('heading', { name: 'Edit performer' });
    const header = editorHeader('Edit performer');
    const done = within(header).getByRole('button', { name: 'Done' });
    expect(within(header).getByRole('heading', { name: 'Edit performer' })).toBeTruthy();
    noStickyOverlay(screen.getByRole('article', { name: 'Edit performer' }));
    // Back link, then the title's actions, then the sections: a logical keyboard order.
    const article = screen.getByRole('article', { name: 'Edit performer' });
    const order = [
      within(article).getByRole('button', { name: 'Back to performer' }),
      done,
      within(article).getByRole('tab', { name: 'Details' }),
    ];
    for (let index = 1; index < order.length; index += 1) {
      expect(
        order[index - 1].compareDocumentPosition(order[index]) & Node.DOCUMENT_POSITION_FOLLOWING
      ).toBeTruthy();
    }
    fireEvent.click(done);
    expect(navigate).toHaveBeenCalledWith({
      to: '/performer/$id',
      params: { id: 'performer-1' },
      search: {},
    });
  });

  it('offers Cancel and Save in the performer header while there are changes, still with no footer', async () => {
    route.id = 'performer-1';
    renderWithClient(<CanonicalPerformerEdit />);
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: 'Ada Lovelace' } });
    const header = editorHeader('Edit performer');
    expect(within(header).getByText('Unsaved changes')).toBeTruthy();
    expect(within(header).getByRole('button', { name: 'Cancel' })).toBeTruthy();
    const save = within(header).getByRole('button', { name: 'Save changes' });
    expect(save).toHaveAttribute('type', 'submit');
    expect(save).toHaveAttribute('form', 'performer-edit-details');
    expect(screen.getAllByRole('button', { name: 'Save changes' })).toHaveLength(1);
    noStickyOverlay(screen.getByRole('article', { name: 'Edit performer' }));
  });

  it('puts Done beside the studio title and leaves the same way, with no footer', async () => {
    route.id = 'studio-1';
    renderWithClient(<CanonicalStudioEdit />);
    await screen.findByRole('heading', { name: 'Edit Studio' });
    const header = editorHeader('Edit Studio');
    expect(within(header).getByRole('heading', { name: 'Edit Studio' })).toBeTruthy();
    noStickyOverlay(screen.getByRole('article', { name: 'Edit Studio' }));
    fireEvent.click(within(header).getByRole('button', { name: 'Done' }));
    expect(navigate).toHaveBeenCalledWith({
      to: '/studio/$id',
      params: { id: 'studio-1' },
      search: {},
    });
  });

  it('puts Done beside the scene title on the edit page, with no footer', () => {
    const close = vi.fn();
    renderWithClient(
      <SceneEditDialog
        isOpen
        presentation="page"
        sceneTitle="Scene"
        libraryId="main"
        relationships={{ performer: [], studio: [], tag: [], group: [] }}
        visibleKinds={[]}
        unavailableKinds={[]}
        onClose={close}
        onSave={vi.fn()}
      />
    );
    const article = screen.getByRole('article', { name: 'Edit scene' });
    const header = editorHeader('Edit scene');
    noStickyOverlay(article);
    fireEvent.change(within(article).getByLabelText('Title'), { target: { value: 'Scene draft' } });
    expect(within(header).getByRole('button', { name: 'Save changes' })).toHaveAttribute(
      'form',
      'scene-edit-details'
    );
    expect(screen.getAllByRole('button', { name: 'Save changes' })).toHaveLength(1);
    fireEvent.click(within(header).getByRole('button', { name: 'Cancel' }));
    expect(close).toHaveBeenCalledTimes(1);
  });
});

describe('full-page editors with the header scrolled away', () => {
  const callbacks: IntersectionObserverCallback[] = [];
  class DrivenIntersectionObserver {
    private target: Element | null = null;
    constructor(callback: IntersectionObserverCallback) {
      callbacks.push((entries, observer) => this.target && callback(entries, observer));
    }
    observe(target: Element) {
      this.target = target;
    }
    unobserve() {}
    disconnect() {
      this.target = null;
    }
    takeRecords() {
      return [];
    }
  }
  const scrollHeaderAway = () =>
    act(() => {
      for (const callback of callbacks) {
        callback(
          [{ isIntersecting: false, intersectionRatio: 0 } as IntersectionObserverEntry],
          {} as IntersectionObserver
        );
      }
    });
  /** The unsaved-changes bar must be the editor's last element and submit the editor's form. */
  const expectBar = (articleName: string, formId: string) => {
    const article = screen.getByRole('article', { name: articleName });
    const bar = article.lastElementChild as HTMLElement;
    expect(bar).toHaveAttribute('data-unsaved-changes-bar');
    expect(within(bar).getByRole('button', { name: 'Save changes' })).toHaveAttribute(
      'form',
      formId
    );
  };

  beforeEach(() => {
    navigate.mockReset();
    callbacks.length = 0;
    vi.stubGlobal('IntersectionObserver', DrivenIntersectionObserver);
  });
  afterEach(() => vi.unstubAllGlobals());

  /**
   * Catches an editor that does not wire the shared unsaved-changes bar. Each case
   * renders the performer editor with mocked reads, ~50 ms.
   */
  it('shows the unsaved-changes bar on the performer editor', async () => {
    route.id = 'performer-1';
    renderWithClient(<CanonicalPerformerEdit />);
    fireEvent.change(await screen.findByLabelText('Name'), { target: { value: 'Ada Lovelace' } });
    scrollHeaderAway();
    expectBar('Edit performer', 'performer-edit-details');
  });

  /** The same for the studio editor, whose only saved change is its parent studio. ~60 ms. */
  it('shows the unsaved-changes bar on the studio editor', async () => {
    route.id = 'studio-1';
    vi.mocked(listCatalogEntityDirectorySummary).mockResolvedValue({
      items: [{ id: 'studio-2', kind: 'studio', name: 'Parent Studio' }],
    } as unknown as Awaited<ReturnType<typeof listCatalogEntityDirectorySummary>>);
    renderWithClient(<CanonicalStudioEdit />);
    const search = await screen.findByLabelText('Search Parent studio');
    fireEvent.change(search, { target: { value: 'Par' } });
    await screen.findByRole('option', { name: /Parent Studio/ });
    fireEvent.keyDown(search, { key: 'ArrowDown' });
    fireEvent.keyDown(search, { key: 'Enter' });
    scrollHeaderAway();
    expectBar('Edit Studio', 'studio-edit-details');
  });

  /** The same for the scene edit page. ~50 ms. */
  it('shows the unsaved-changes bar on the scene edit page', () => {
    renderWithClient(
      <SceneEditDialog
        isOpen
        presentation="page"
        sceneTitle="Scene"
        libraryId="main"
        relationships={{ performer: [], studio: [], tag: [], group: [] }}
        visibleKinds={[]}
        unavailableKinds={[]}
        onClose={vi.fn()}
        onSave={vi.fn()}
      />
    );
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Scene draft' } });
    scrollHeaderAway();
    expectBar('Edit scene', 'scene-edit-details');
  });
});

describe('scene editor dialog', () => {
  it('keeps its footer after the scrolling area, never inside or over it', () => {
    renderWithClient(
      <SceneEditDialog
        isOpen
        sceneTitle="Scene"
        libraryId="main"
        relationships={{ performer: [], studio: [], tag: [], group: [] }}
        visibleKinds={[]}
        unavailableKinds={[]}
        onClose={vi.fn()}
        onSave={vi.fn()}
      />
    );
    const dialog = screen.getByRole('dialog', { name: 'Edit scene' });
    const footer = dialog.querySelector('footer') as HTMLElement;
    const done = within(footer).getByRole('button', { name: 'Done' });
    expect(done).toBeTruthy();
    const scroller = within(dialog)
      .getByLabelText('Title')
      .closest('.overflow-y-auto') as HTMLElement;
    expect(scroller).not.toBeNull();
    // The footer is the scroller's following sibling: it takes its own room and never scrolls
    // with, or sits over, the content.
    expect(scroller.contains(footer)).toBe(false);
    expect(scroller.nextElementSibling).toBe(footer);
    expect(footer.className).toMatch(/\bshrink-0\b/);
    expect(footer.className).not.toMatch(/\b(sticky|fixed|absolute)\b/);
  });
});
