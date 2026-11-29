import React from 'react';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, expect, it, vi } from 'vitest';
import EntityMetadataRefresh from '../EntityMetadataRefresh';
import type { ProviderAliasDetail } from '../../platform/velvet/generated';

// Provider ID details: each saved provider ID says what it is.

afterEach(() => vi.restoreAllMocks());

const LIVE = '30eb4621-0000-4000-8000-000000000001';
const MERGED = '0c8b6c27-0000-4000-8000-000000000002';
const OLDER = '249b78d1-0000-4000-8000-000000000003';
const OTHER = '7a1c0f00-0000-4000-8000-000000000004';

const provider = {
  id: 'provider-1',
  libraryId: 'main',
  key: 'stashdb',
  name: 'StashDB',
  version: '1',
  adapter: 'stash_box',
  contentProfile: 'adult',
  endpoint: 'https://stashdb.org/graphql',
  allowedFields: ['name'],
  imageHosts: [],
  enabled: true,
  outboundEnabled: true,
  includeDrafts: false,
  includeFingerprints: true,
  secretConfigured: true,
  timeoutMs: 5000,
  maxRetries: 0,
  maxResultBytes: 65536,
  requestBudget: 25,
  autoGalleryPull: false,
  refreshIntervalHours: 24,
  retentionPolicy: 'permanent',
  termsAcceptedAt: null,
  attribution: '',
  createdAt: '2026-09-19T00:00:00Z',
  updatedAt: '2026-09-19T00:00:00Z',
};

const plain = (details: ProviderAliasDetail[]) =>
  details.map(({ namespace, externalId }) => ({ namespace, externalId }));

const mockServer = (sceneEvidence?: Record<string, unknown>) =>
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const path = new URL(input instanceof Request ? input.url : String(input), 'http://localhost')
      .pathname;
    if (path.endsWith('/events')) return Response.json({ items: [] });
    if (path.endsWith('/metadata/providers')) return Response.json({ items: [provider] });
    if (path.endsWith('/matches')) return Response.json({ items: [] });
    if (path.endsWith('/match-evidence'))
      return Response.json({ titleHints: [], studioHints: [], fingerprints: [], ...sceneEvidence });
    return Response.json({ items: [] });
  });

const client = () => new QueryClient({ defaultOptions: { queries: { retry: false } } });

// The performer edit page passes the graph's unchanged aliases and the
// administrator-only details beside them.
const renderAliases = (details: ProviderAliasDetail[] | undefined, incomplete = false) => {
  mockServer();
  render(
    <QueryClientProvider client={client()}>
      <EntityMetadataRefresh
        libraryId="main"
        entityId="performer-1"
        entityKind="performer"
        entityName="Clara Chapel"
        externalAliases={plain(details ?? [])}
        externalAliasDetails={details}
        externalAliasDetailsIncomplete={incomplete}
        showPortraitPicker={false}
        compactProviders
      />
    </QueryClientProvider>
  );
};

const current = (externalId: string, name: string, disambiguation?: string) => ({
  namespace: 'stashdb',
  externalId,
  status: 'current' as const,
  name,
  ...(disambiguation ? { disambiguation } : {}),
  lastSeenAt: '2026-11-12T09:30:00Z',
  url: `https://stashdb.org/performers/${externalId}`,
});

const providerBox = () => screen.findByRole('group', { name: 'StashDB' });

// A redirected or deleted ID is one compact line.
const short = (id: string) => (id.length > 12 ? `${id.slice(0, 8)}…` : id);

// StashDB's redirected IDs are retired into the current record: one StashDB entry, with the
// retired IDs on one quiet line under it that opens to list them.
it('lists the current record, then its retired IDs on one quiet line', async () => {
  renderAliases([
    {
      namespace: 'stashdb',
      externalId: OLDER,
      status: 'unknown',
      mergedIntoExternalId: LIVE,
      url: `https://stashdb.org/performers/${OLDER}`,
    },
    {
      namespace: 'stashdb',
      externalId: MERGED,
      status: 'merged',
      mergedIntoExternalId: LIVE,
      name: 'Clara Corvine',
      disambiguation: 'X-Arc',
      lastSeenAt: '2026-10-01T08:00:00Z',
    },
    current(LIVE, 'Clara Chapel'),
  ]);
  const box = await providerBox();
  expect(await within(box).findByText('Matched')).toBeVisible();
  const ids = within(box).getByRole('list', { name: 'StashDB IDs' });
  const [record] = within(ids).getAllByRole('listitem');
  expect(within(ids).getAllByRole('listitem')).toHaveLength(1);
  expect(record).toHaveTextContent('Clara Chapel');
  expect(record).toHaveTextContent('Current record');
  fireEvent.click(within(box).getByText('Also: 2 retired StashDB IDs, merged on StashDB'));
  const items = [
    record,
    ...within(within(box).getByRole('list', { name: 'Retired StashDB IDs' })).getAllByRole(
      'listitem'
    ),
  ];
  expect(items).toHaveLength(3);
  expect(items[1]).toHaveTextContent(`${short(MERGED)} → ${short(LIVE)} (redirected)`);
  expect(items[2]).toHaveTextContent(`${short(OLDER)} → ${short(LIVE)} (redirected)`);
  for (const [item, id] of [
    [items[1], MERGED],
    [items[2], OLDER],
  ] as const) {
    expect(within(item).getByRole('button', { name: `Copy ID, StashDB ${id}` })).toBeVisible();
  }
  expect(within(box).queryByText(/different identities/i)).not.toBeInTheDocument();
  // Bare provider IDs are no longer the only description.
  expect(
    within(box).queryByText(
      (_, element) =>
        element?.tagName === 'P' && Boolean(element.textContent?.startsWith('Provider ID:'))
    )
  ).not.toBeInTheDocument();
});

it('labels a record the provider deleted', async () => {
  renderAliases([
    current(LIVE, 'Clara Chapel'),
    { namespace: 'stashdb', externalId: MERGED, status: 'deleted', name: 'Gone Performer' },
    { namespace: 'stashdb', externalId: OTHER, status: 'deleted' },
  ]);
  const items = within(
    within(await providerBox()).getByRole('list', { name: 'StashDB IDs' })
  ).getAllByRole('listitem');
  expect(items[1]).toHaveTextContent(`${short(MERGED)} deleted on StashDB`);
  expect(items[2]).toHaveTextContent(`${short(OTHER)} deleted on StashDB`);
});

it('links the current record to the provider in a new tab, named from its visible text', async () => {
  renderAliases([current(LIVE, 'Clara Chapel')]);
  const box = await providerBox();
  const link = await within(box).findByRole('link', {
    name: 'Clara Chapel, View on StashDB, opens in a new tab',
  });
  expect(link).toHaveAttribute('href', `https://stashdb.org/performers/${LIVE}`);
  expect(link).toHaveAttribute('target', '_blank');
  expect(link).toHaveAttribute('rel', 'noopener noreferrer');
  expect(link).not.toHaveAttribute('aria-label');
});

it('does not link to a provider page that is not http or https', async () => {
  renderAliases([{ ...current(LIVE, 'Clara Chapel'), url: 'javascript:alert(1)' }]);
  const box = await providerBox();
  await within(box).findByText('Clara Chapel');
  expect(within(box).queryByRole('link')).not.toBeInTheDocument();
});

// A compact row's current record is one line; the copy icon carries the full ID.
it('offers a copy-ID icon with the full ID in its tooltip and a name from hidden text', async () => {
  const writeText = vi.fn().mockResolvedValue(undefined);
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
  renderAliases([current(LIVE, 'Clara Chapel')]);
  const box = await providerBox();
  const copy = await within(box).findByRole('button', { name: `Copy ID, StashDB ${LIVE}` });
  expect(copy).toHaveAttribute('title', LIVE);
  expect(copy).not.toHaveAttribute('aria-label');
  fireEvent.click(copy);
  expect(writeText).toHaveBeenCalledWith(LIVE);
  expect(await within(box).findByText('Copied')).toBeVisible();
});

it('says when the ID could not be copied and shows it in full', async () => {
  const writeText = vi.fn().mockRejectedValue(new Error('denied'));
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
  renderAliases([current(LIVE, 'Clara Chapel')]);
  const box = await providerBox();
  fireEvent.click(await within(box).findByRole('button', { name: `Copy ID, StashDB ${LIVE}` }));
  expect(await within(box).findByText(`Could not copy. The full ID is ${LIVE}`)).toBeVisible();
});

it('warns only when one provider has more than one current record', async () => {
  renderAliases([current(LIVE, 'Clara Chapel'), current(OTHER, 'Someone Else', 'Studio B')]);
  const box = await providerBox();
  expect(
    await within(box).findByText(
      'These are 2 different identities on StashDB. Check which one is right.'
    )
  ).toBeVisible();
  const items = within(within(box).getByRole('list', { name: 'StashDB IDs' })).getAllByRole(
    'listitem'
  );
  expect(items[0]).toHaveTextContent('Clara Chapel');
  expect(items[1]).toHaveTextContent('Someone Else (Studio B)');
  expect(within(box).queryByRole('searchbox')).not.toBeInTheDocument();
  fireEvent.click(within(box).getByRole('button', { name: 'Review match, StashDB' }));
  expect(within(box).getByRole('searchbox')).toBeVisible();
});

it('says when Core could not describe every ID', async () => {
  renderAliases([current(LIVE, 'Clara Chapel')], true);
  const box = await providerBox();
  expect(await within(box).findByText('Some older IDs could not be described.')).toBeVisible();
});

// Core marks a retired ID on the plain alias too; without details it is still one quiet line, not
// a second ID.
it('counts a retired ID on one quiet line when Core sends no details', async () => {
  mockServer();
  render(
    <QueryClientProvider client={client()}>
      <EntityMetadataRefresh
        libraryId="main"
        entityId="performer-1"
        entityKind="performer"
        entityName="Cleo Mercer"
        externalAliases={[
          { namespace: 'stashdb', externalId: LIVE },
          { namespace: 'stashdb', externalId: MERGED, retiredInto: LIVE },
        ]}
        showPortraitPicker={false}
        compactProviders
      />
    </QueryClientProvider>
  );
  const box = await providerBox();
  expect(await within(box).findByText(LIVE)).toBeInTheDocument();
  expect(within(box).queryByText(MERGED)).not.toBeInTheDocument();
  expect(within(box).getByText('Also: 1 retired StashDB ID, merged on StashDB')).toBeVisible();
});

it('keeps the plain provider ID line when Core sends no details', async () => {
  mockServer();
  render(
    <QueryClientProvider client={client()}>
      <EntityMetadataRefresh
        libraryId="main"
        entityId="performer-1"
        entityKind="performer"
        entityName="Clara Chapel"
        externalAliases={[{ namespace: 'stashdb', externalId: LIVE }]}
        showPortraitPicker={false}
        compactProviders
      />
    </QueryClientProvider>
  );
  const box = await providerBox();
  expect(await within(box).findByText(LIVE)).toBeInTheDocument();
  expect(within(box).queryByRole('list', { name: 'StashDB IDs' })).not.toBeInTheDocument();
  expect(within(box).queryByText(/different identities/i)).not.toBeInTheDocument();
});

// The scene edit page has no details on the shared scene payload; the
// administrator-only match evidence carries them.
it('describes a scene provider ID from the scene match evidence', async () => {
  mockServer({
    externalAliasDetails: [
      {
        namespace: 'stashdb',
        externalId: LIVE,
        status: 'current',
        name: 'Live Scene Title',
        url: `https://stashdb.org/scenes/${LIVE}`,
      },
    ],
    externalAliasDetailsIncomplete: false,
  });
  render(
    <QueryClientProvider client={client()}>
      <EntityMetadataRefresh
        libraryId="main"
        entityId="scene-1"
        entityKind="scene"
        entityName="Local title"
        externalAliases={[{ namespace: 'stashdb', externalId: LIVE }]}
      />
    </QueryClientProvider>
  );
  const box = await providerBox();
  const items = within(await within(box).findByRole('list', { name: 'StashDB IDs' })).getAllByRole(
    'listitem'
  );
  expect(items[0]).toHaveTextContent('Live Scene Title');
  expect(items[0]).toHaveTextContent('Current record');
  expect(
    within(box).getByRole('link', { name: 'Live Scene Title, View on StashDB, opens in a new tab' })
  ).toHaveAttribute('href', `https://stashdb.org/scenes/${LIVE}`);
});
