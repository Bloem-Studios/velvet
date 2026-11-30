import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';

import { TanStackRouterTestProvider } from '../../../test/TanStackRouterTestProvider';
import Admin from '../../../app/pages/Admin';

vi.mock('../../../app/context/SessionAuthProvider', () => ({
  useSessionAuth: () => ({ user: { roles: ['admin'] }, isLoading: false }),
}));

// Upstream sections are stand-ins here; only the navigation and the Bloem sections are real.
vi.mock('../../../app/pages/admin/LibrarySourcesAdmin', () => ({
  default: () => <section>Library setup</section>,
}));
vi.mock('../../../app/pages/admin/MediaDevicesAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/AdminHeaderActions', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/MetadataProvidersAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/CatalogTransferAdmin', () => ({
  default: () => null,
  StashImportPanel: () => null,
}));
vi.mock('../../../app/pages/admin/JobOperationsAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/GpuQuarantineAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/PerformanceAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/PluginsAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/LibraryProcessingAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/BackgroundProcessorAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/PreviewSamplingAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/PreviewGenerationAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/LibraryFingerprintsAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/ReviewInboxAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/FeaturedCategoriesAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/DedupeReviewAdmin', () => ({ default: () => null }));
vi.mock('../../../app/pages/admin/AssistedCurationAdmin', () => ({ default: () => null }));

describe('Admin with the Bloem activity sections', () => {
  beforeAll(() => {
    Element.prototype.scrollIntoView = vi.fn();
  });

  beforeEach(() => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(JSON.stringify({ items: [], nextCursor: null })))
    );
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    window.history.replaceState(null, '', '/');
  });

  it('test_admin_sections_include_now_playing_and_play_history', async () => {
    render(
      <QueryClientProvider client={new QueryClient()}>
        <TanStackRouterTestProvider initialEntries={['/admin']}>
          <Admin />
        </TanStackRouterTestProvider>
      </QueryClientProvider>
    );
    const navigation = await screen.findByRole('navigation', { name: 'Administration' });
    const nowPlaying = within(navigation).getByRole('link', { name: 'Now Playing' });
    const history = within(navigation).getByRole('link', { name: 'Play History' });
    expect(nowPlaying).toHaveAttribute('href', '#now-playing');
    expect(history).toHaveAttribute('href', '#play-history');
    // Insights follows Play History.
    const links = within(navigation).getAllByRole('link');
    const insights = within(navigation).getByRole('link', { name: 'Insights' });
    expect(insights).toHaveAttribute('href', '#insights');
    expect(links.indexOf(insights)).toBe(links.indexOf(history) + 1);
    // Upstream's own "Activity" section stays as it was.
    expect(within(navigation).getByRole('link', { name: 'Activity' })).toHaveAttribute(
      'href',
      '#operational-jobs'
    );

    await userEvent.click(nowPlaying);
    expect(await screen.findByText('Nobody is watching right now.')).toBeInTheDocument();
    await userEvent.click(history);
    expect(await screen.findByRole('heading', { name: 'Play History' })).toBeInTheDocument();
  });
});
