import React from 'react';
import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { createCanonicalLibraryFake } from '../../../../test/canonicalLibraryFake';
import SFWAllMail from '../SFWAllMail';

const library = vi.hoisted(() => ({
  fake: null as null | ReturnType<
    typeof import('../../../../test/canonicalLibraryFake').createCanonicalLibraryFake
  >,
}));

vi.mock('../../../../platform/velvet/canonicalScenesSdk', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../../../platform/velvet/canonicalScenesSdk')>()),
  listVelvetLibraries: () => library.fake!.listVelvetLibraries(),
  listCanonicalScenes: (
    ...args: Parameters<NonNullable<typeof library.fake>['listCanonicalScenes']>
  ) => library.fake!.listCanonicalScenes(...args),
}));

vi.mock('../../../../components/sfw/SFWContext', () => ({
  useSFWSearch: () => ({ searchQuery: '' }),
}));

vi.mock('../../../../hooks/useSessionHistory', () => ({
  useSessionHistory: () => ({ history: [] }),
}));

vi.mock('../../../../hooks/useFavorites', () => ({
  useFavorites: () => ({
    favorites: { scenes: [] },
    addSceneFavorite: vi.fn(),
    removeSceneFavorite: vi.fn(),
  }),
}));

vi.mock('../../../../components/sfw/EmailRow', () => ({
  default: ({ scene }: { scene: { title: string } }) => <div>{scene.title}</div>,
}));

// The real list virtualizes long pages, which hides rows in jsdom; this keeps its paging contract.
vi.mock('../../../../components/sfw/EmailList', () => ({
  default: ({
    children,
    totalCount,
    currentPage,
    pageSize,
    onNextPage,
    onPrevPage,
  }: {
    children: React.ReactNode;
    totalCount: number;
    currentPage: number;
    pageSize: number;
    onNextPage?: () => void;
    onPrevPage?: () => void;
  }) => {
    const end = Math.min(currentPage * pageSize, totalCount);
    return (
      <div>
        <span>{`${(currentPage - 1) * pageSize + 1}-${end} of ${totalCount}`}</span>
        <button onClick={onPrevPage} disabled={currentPage <= 1}>
          Previous
        </button>
        <button onClick={onNextPage} disabled={end >= totalCount}>
          Next
        </button>
        {children}
      </div>
    );
  },
}));

const renderWithQueryClient = (ui: React.ReactElement) => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={queryClient}>{ui}</QueryClientProvider>);
};

describe('SFW All Mail paging', () => {
  beforeEach(() => {
    library.fake = createCanonicalLibraryFake(150);
  });

  it('pages through every scene of a library larger than 100 with the server cursor', async () => {
    renderWithQueryClient(<SFWAllMail />);

    expect(await screen.findByText('Scene 000')).toBeTruthy();
    expect(screen.getByText('1-50 of 150')).toBeTruthy();
    expect(screen.queryByText('Scene 050')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    expect(await screen.findByText('Scene 050')).toBeTruthy();
    expect(screen.getByText('51-100 of 150')).toBeTruthy();
    expect(screen.queryByText('Scene 000')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    expect(await screen.findByText('Scene 130')).toBeTruthy();
    expect(screen.getByText('Scene 149')).toBeTruthy();
    expect(screen.getByText('101-150 of 150')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Next' })).toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: 'Previous' }));
    expect(await screen.findByText('Scene 050')).toBeTruthy();
    expect(screen.queryByText('Scene 130')).toBeNull();
  });
});
