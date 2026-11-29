import React from 'react';
import { render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import AdminPerformerReview from '../AdminPerformerReview';

vi.mock('../../../platform/velvet/librarySelection', () => ({
  librariesQueryOptions: () => ({
    queryKey: ['velvet', 'libraries'],
    queryFn: async () => [
      { id: 'other', name: 'Other' },
      { id: '00000000-0000-4000-8000-000000000001', name: 'Main' },
    ],
  }),
}));
vi.mock('../admin/PerformerReviewQueue', () => ({
  default: ({ libraryId }: { libraryId: string }) => <p>Queue for {libraryId}</p>,
}));

const renderAt = (entry: string) =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <TanStackRouterTestProvider initialEntries={[entry]}>
        <AdminPerformerReview />
      </TanStackRouterTestProvider>
    </QueryClientProvider>
  );

// Administration → Performers → Review.
describe('AdminPerformerReview', () => {
  it('opens the queue for Administration’s library, with a way back', async () => {
    renderAt('/admin/performers/review');
    expect(await screen.findByText('Queue for 00000000-0000-4000-8000-000000000001')).toBeVisible();
    expect(
      screen.getByRole('heading', { level: 1, name: 'Possible same performers' })
    ).toBeVisible();
    expect(screen.getByRole('link', { name: /Administration/ })).toHaveAttribute('href', '/admin');
    expect(screen.getByRole('combobox', { name: 'Library' })).toHaveValue(
      '00000000-0000-4000-8000-000000000001'
    );
  });

  it('opens the library the address names, and ignores one that does not exist', async () => {
    const view = renderAt('/admin/performers/review?library=other');
    expect(await screen.findByText('Queue for other')).toBeVisible();
    view.unmount();
    renderAt('/admin/performers/review?library=missing');
    expect(await screen.findByText('Queue for 00000000-0000-4000-8000-000000000001')).toBeVisible();
  });
});
