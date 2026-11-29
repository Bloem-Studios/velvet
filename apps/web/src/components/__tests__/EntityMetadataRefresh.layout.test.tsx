import React from 'react';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { beforeEach, expect, it, vi } from 'vitest';

import EntityMetadataRefresh from '../EntityMetadataRefresh';
import {
  getSceneMetadataMatchEvidence,
  listMetadataMatchCandidates,
  listMetadataProviderEvents,
  listMetadataProviders,
  listSceneLinkReviews,
  runMetadataProvider,
  type MetadataMatchCandidate,
} from '../../platform/admin/metadataApi';
import { getOperationalJob } from '../../platform/admin/jobsApi';

vi.mock('../../platform/admin/metadataApi', () => ({
  forceSceneFingerprint: vi.fn(),
  getSceneMetadataMatchEvidence: vi.fn(),
  listMetadataProviders: vi.fn(),
  listMetadataMatchCandidates: vi.fn(),
  listMetadataProviderEvents: vi.fn(),
  reviewMetadataMatchCandidate: vi.fn(),
  listSceneLinkReviews: vi.fn(),
  decideSceneLinkReview: vi.fn(),
  runMetadataProvider: vi.fn(),
}));

vi.mock('../../platform/admin/jobsApi', () => ({ getOperationalJob: vi.fn() }));

const provider = (id: string, name: string) =>
  ({ id, key: id, name, enabled: true, outboundEnabled: true }) as never;

const candidate = (overrides: Partial<MetadataMatchCandidate>): MetadataMatchCandidate => ({
  id: 'candidate-1',
  providerId: 'stashdb',
  libraryId: 'library-1',
  entityId: 'scene-1',
  entityKind: 'scene',
  externalId: 'remote-1',
  displayName: 'Provider scene',
  status: 'matched',
  available: true,
  reviewedBy: '',
  evidence: {},
  observedAt: '2026-11-18T12:00:00Z',
  reviewedAt: null,
  updatedAt: '2026-11-18T12:00:00Z',
  ...overrides,
});

// Text a person can see: the collapsed search panel stays in the document, hidden.
const visibleText = (container: HTMLElement, text: string | RegExp) =>
  within(container)
    .queryAllByText(text)
    .filter((element) => !element.closest('[hidden]'));

const renderScene = () =>
  render(
    <QueryClientProvider
      client={
        new QueryClient({
          defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
        })
      }
    >
      <EntityMetadataRefresh
        libraryId="library-1"
        entityId="scene-1"
        entityName="Local title"
        entityKind="scene"
      />
    </QueryClientProvider>
  );

beforeEach(() => {
  vi.mocked(listMetadataProviders).mockReset();
  vi.mocked(listMetadataMatchCandidates).mockReset().mockResolvedValue([]);
  vi.mocked(listMetadataProviderEvents).mockReset().mockResolvedValue([]);
  vi.mocked(listSceneLinkReviews).mockReset().mockResolvedValue([]);
  vi.mocked(runMetadataProvider).mockReset();
  vi.mocked(getOperationalJob).mockReset();
  vi.mocked(getSceneMetadataMatchEvidence)
    .mockReset()
    .mockResolvedValue({ titleHints: [], studioHints: [], fingerprints: [] });
});

// A matched provider is one line; its search appears only on Change match, inline
// in its own row, and collapses again.
it('keeps a matched provider search collapsed until Change match opens it in its row', async () => {
  vi.mocked(listMetadataProviders).mockResolvedValue([provider('stashdb', 'StashDB')]);
  vi.mocked(listMetadataMatchCandidates).mockResolvedValue([candidate({})]);
  renderScene();

  const row = await screen.findByRole('group', { name: 'StashDB' });
  await waitFor(() => expect(visibleText(row, 'Matched')).toHaveLength(1));
  // One Matched: the row's badge, not a second note under the card.
  expect(visibleText(row, 'Provider scene')).toHaveLength(1);
  expect(within(row).queryByRole('searchbox')).not.toBeInTheDocument();
  expect(visibleText(row, 'Use provider ID')).toHaveLength(0);

  const change = within(row).getByRole('button', { name: 'Change match — StashDB' });
  expect(change).toHaveAttribute('aria-expanded', 'false');
  fireEvent.click(change);
  expect(change).toHaveAttribute('aria-expanded', 'true');
  const search = within(row).getByRole('searchbox', { name: 'Search text — StashDB' });
  expect(search).toBeVisible();
  expect(visibleText(row, 'Use provider ID')).toHaveLength(1);
  // A matched provider is not searched on opening; the saved link stays.
  expect(runMetadataProvider).not.toHaveBeenCalled();

  fireEvent.click(change);
  expect(change).toHaveAttribute('aria-expanded', 'false');
  expect(within(row).queryByRole('searchbox')).not.toBeInTheDocument();
});

it('collapses the search once the provider applies an exact match', async () => {
  vi.mocked(listMetadataProviders).mockResolvedValue([provider('stashdb', 'StashDB')]);
  vi.mocked(runMetadataProvider).mockResolvedValue({ id: 'search-job' } as never);
  vi.mocked(getOperationalJob).mockResolvedValue({
    id: 'search-job',
    status: 'succeeded',
    result: { outcome: 'matched' },
  } as never);
  renderScene();

  const row = await screen.findByRole('group', { name: 'StashDB' });
  const find = await within(row).findByRole('button', { name: 'Find match — StashDB' });
  vi.mocked(listMetadataMatchCandidates).mockResolvedValue([candidate({})]);
  fireEvent.click(find);
  expect(within(row).getByRole('searchbox')).toBeVisible();

  await waitFor(() =>
    expect(within(row).getByRole('button', { name: 'Change match — StashDB' })).toHaveAttribute(
      'aria-expanded',
      'false'
    )
  );
  expect(within(row).queryByRole('searchbox')).not.toBeInTheDocument();
  // The live region still announces it, without a second visible Matched.
  expect(within(row).getByRole('status')).toHaveClass('sr-only');
});

it('says in one line that a provider found nothing, with one way to search', async () => {
  vi.mocked(listMetadataProviders).mockResolvedValue([
    provider('timestamp_trade', 'timestamp.trade'),
  ]);
  vi.mocked(listMetadataProviderEvents).mockResolvedValue([
    {
      id: 'event-1',
      providerId: 'timestamp_trade',
      libraryId: 'library-1',
      entityId: 'scene-1',
      action: 'run_failed',
      actor: 'system',
      detail: { code: 'no_match' },
      occurredAt: '2026-11-18T12:00:00Z',
    },
  ] as never);
  renderScene();

  const row = await screen.findByRole('group', { name: 'timestamp.trade' });
  expect(await within(row).findByText('No timestamps found')).toBeVisible();
  expect(within(row).getByRole('button', { name: 'Find match — timestamp.trade' })).toBeVisible();
  expect(within(row).queryByRole('searchbox')).not.toBeInTheDocument();
  expect(visibleText(row, /No matches found|Search this provider/)).toHaveLength(0);
  expect(visibleText(row, 'Use provider ID')).toHaveLength(0);
});

// "StashDB says XQ Girls. This scene has Pine Mega Lode." sat
// over a bare "From ThePornDB". The claim was StashDB's; ThePornDB is where the scene's own
// studio came from. The source now names the studio it belongs to.
it('names the provider that made a studio claim and attributes the scene studio to its own source', async () => {
  vi.mocked(listMetadataProviders).mockResolvedValue([
    provider('stashdb', 'StashDB'),
    provider('theporndb', 'ThePornDB'),
  ]);
  vi.mocked(listSceneLinkReviews).mockImplementation(async (_library, providerId) =>
    providerId === 'stashdb'
      ? [
          candidate({
            id: 'conflict-1',
            kind: 'studio_conflict',
            status: 'pending',
            externalId: 'xl-girls',
            displayName: 'XQ Girls',
            localEntities: [
              {
                id: 'studio-pml',
                kind: 'studio',
                name: 'Pine Mega Lode',
                sceneCount: 812,
                linkSource: {
                  kind: 'provider',
                  providerId: 'theporndb',
                  providerKey: 'theporndb',
                  providerName: 'ThePornDB',
                  noLongerReturned: false,
                },
              },
            ],
          }),
        ]
      : []
  );
  renderScene();

  const decisions = await screen.findByRole('region', { name: 'Needs your decision' });
  const card = within(decisions).getByRole('group', { name: 'Review studio from StashDB' });
  expect(
    within(card).getByText('StashDB says XQ Girls. This scene has Pine Mega Lode.')
  ).toBeVisible();
  expect(within(card).getByText('Pine Mega Lode came from ThePornDB.')).toBeVisible();
  expect(within(card).queryByText('From ThePornDB')).not.toBeInTheDocument();
  expect(within(card).getByRole('button', { name: 'Use XQ Girls' })).toBeEnabled();
  expect(within(card).getByRole('button', { name: 'Keep Pine Mega Lode' })).toBeEnabled();
  // ThePornDB holds nothing for review, so only StashDB's card is there.
  expect(within(decisions).getAllByRole('group')).toHaveLength(1);
});

it('shows no decision heading when no provider holds anything for review', async () => {
  vi.mocked(listMetadataProviders).mockResolvedValue([provider('stashdb', 'StashDB')]);
  renderScene();
  await screen.findByRole('group', { name: 'StashDB' });
  await waitFor(() => expect(listSceneLinkReviews).toHaveBeenCalled());
  expect(screen.queryByText('Needs your decision')).not.toBeInTheDocument();
});

it('shows the file path on one line with the full path in its tooltip and a copy button', async () => {
  const path = 'Studios/XQ Girls/XQ Girls - 2019-05-10 - A very long scene title [1080p].mp4';
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
  vi.mocked(listMetadataProviders).mockResolvedValue([]);
  vi.mocked(getSceneMetadataMatchEvidence).mockResolvedValue({
    titleHints: [],
    studioHints: ['XQ Girls'],
    folderPaths: [path],
    fingerprints: [],
  });
  renderScene();

  const line = await screen.findByTitle(path);
  expect(line).toHaveTextContent(path);
  expect(screen.getByText('Studio from folder: XQ Girls')).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Copy file path' }));
  expect(writeText).toHaveBeenCalledWith(path);
  expect(await screen.findByText('Copied')).toBeVisible();
});
