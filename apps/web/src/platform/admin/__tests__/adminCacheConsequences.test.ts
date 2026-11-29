import { QueryClient, type InfiniteData, type QueryKey } from '@tanstack/react-query';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { queryKeys } from '../../query/keys';
import { runAdminMutation } from '../adminMutation';

vi.mock('../librarySourcesApi', async (actual) => ({
  ...(await actual<typeof import('../librarySourcesApi')>()),
  createLibrary: vi.fn(),
  deleteLibrary: vi.fn(),
  createLibrarySource: vi.fn(),
  updateLibrarySource: vi.fn(),
  deleteLibrarySource: vi.fn(),
}));
vi.mock('../libraryScansApi', async (actual) => ({
  ...(await actual<typeof import('../libraryScansApi')>()),
  startLibraryScan: vi.fn(),
  cancelLibraryScan: vi.fn(),
}));
vi.mock('../catalogEntitiesApi', async (actual) => ({
  ...(await actual<typeof import('../catalogEntitiesApi')>()),
  createCatalogEntity: vi.fn(),
  updateCatalogEntity: vi.fn(),
  deleteCatalogEntity: vi.fn(),
}));
vi.mock('../dedupeApi', async (actual) => ({
  ...(await actual<typeof import('../dedupeApi')>()),
  reviewDedupeCandidate: vi.fn(),
}));
vi.mock('../jobsApi', async (actual) => ({
  ...(await actual<typeof import('../jobsApi')>()),
  cancelOperationalJob: vi.fn(),
}));
vi.mock('../metadataApi', async (actual) => ({
  ...(await actual<typeof import('../metadataApi')>()),
  setupMetadataProvider: vi.fn(),
  setMetadataOverride: vi.fn(),
}));
vi.mock('../../velvet/generatedAssetsSdk', async (actual) => ({
  ...(await actual<typeof import('../../velvet/generatedAssetsSdk')>()),
  startThumbnailGeneration: vi.fn(),
  resetCatalogArtwork: vi.fn(),
}));
vi.mock('../catalogTransferApi', async (actual) => ({
  ...(await actual<typeof import('../catalogTransferApi')>()),
  importCatalog: vi.fn(),
}));

import * as sourcesApi from '../librarySourcesApi';
import * as scansApi from '../libraryScansApi';
import * as entitiesApi from '../catalogEntitiesApi';
import * as dedupeApi from '../dedupeApi';
import * as jobsApi from '../jobsApi';
import * as metadataApi from '../metadataApi';
import * as assetsSdk from '../../velvet/generatedAssetsSdk';
import * as transferApi from '../catalogTransferApi';
import {
  createLibraryMutation,
  createLibrarySourceMutation,
  deleteLibraryMutation,
  deleteLibrarySourceMutation,
} from '../librarySourcesQueries';
import { cancelLibraryScanMutation, startLibraryScanMutation } from '../libraryScansQueries';
import {
  deleteCatalogEntityMutation,
  renameCatalogEntityMutation,
} from '../catalogEntitiesQueries';
import { reviewDedupeCandidateMutation } from '../dedupeQueries';
import { applyOperationalJobEventToCache, cancelOperationalJobMutation } from '../jobsQueries';
import { setMetadataOverrideMutation, setupMetadataProviderMutation } from '../metadataQueries';
import {
  resetCatalogArtworkMutation,
  startGeneratedAssetMutation,
} from '../generatedAssetsQueries';
import { importCatalogMutation } from '../catalogTransferQueries';
import { pluginActionMutation } from '../pluginSourcesQueries';
import { peopleOperationMutation } from '../peopleIdentificationQueries';
import type { OperationalJob, OperationalJobEvent, OperationalJobPage } from '../jobsApi';

let client: QueryClient;

const seed = (...keys: QueryKey[]) => keys.forEach((key) => client.setQueryData(key, 'seeded'));
const isInvalidated = (key: QueryKey) => client.getQueryState(key)?.isInvalidated ?? false;

const library = { id: 'library-1', name: 'Main' };
const source = (id: string, name = id) => ({
  id,
  libraryId: library.id,
  name,
  kind: 'filesystem' as const,
  locator: `/media/${id}`,
  enabled: true,
});
const scan = (id: string, status: 'running' | 'cancelling' | 'succeeded') => ({
  id,
  libraryId: library.id,
  status,
});
const job = (id: string, status: OperationalJob['status']): OperationalJob =>
  ({ id, libraryId: library.id, status, progress: 0 }) as unknown as OperationalJob;

beforeEach(() => {
  vi.clearAllMocks();
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
});

describe('library and location writes', () => {
  it('adds a created library to the shared list and marks the list for refresh', async () => {
    vi.mocked(sourcesApi.createLibrary).mockResolvedValue(library as never);
    client.setQueryData(queryKeys.libraries(), [{ id: 'other', name: 'Other' }]);

    await runAdminMutation(client, createLibraryMutation, { name: 'Main' } as never);

    expect(client.getQueryData(queryKeys.libraries())).toEqual([
      { id: 'other', name: 'Other' },
      library,
    ]);
    expect(isInvalidated(queryKeys.libraries())).toBe(true);
  });

  it('drops a deleted library from the shared list', async () => {
    vi.mocked(sourcesApi.deleteLibrary).mockResolvedValue(undefined);
    client.setQueryData(queryKeys.libraries(), [library, { id: 'other', name: 'Other' }]);

    await runAdminMutation(client, deleteLibraryMutation, { libraryId: library.id });

    expect(client.getQueryData(queryKeys.libraries())).toEqual([{ id: 'other', name: 'Other' }]);
  });

  it('keeps one location list per library that creates and deletes edit in place', async () => {
    const sourcesKey = queryKeys.librarySources(library.id);
    client.setQueryData(sourcesKey, [source('a')]);
    vi.mocked(sourcesApi.createLibrarySource).mockResolvedValue(source('b') as never);
    vi.mocked(sourcesApi.deleteLibrarySource).mockResolvedValue(undefined);

    await runAdminMutation(client, createLibrarySourceMutation, {
      libraryId: library.id,
      input: { name: 'b', kind: 'filesystem', locator: '/media/b', enabled: true },
    });
    expect(client.getQueryData(sourcesKey)).toEqual([source('a'), source('b')]);

    await runAdminMutation(client, deleteLibrarySourceMutation, {
      libraryId: library.id,
      id: 'a',
    });
    expect(client.getQueryData(sourcesKey)).toEqual([source('b')]);
  });
});

describe('library scans', () => {
  it('puts a started scan first and replaces a cancelled scan in place', async () => {
    const scansKey = queryKeys.libraryScans(library.id);
    client.setQueryData(scansKey, [scan('old', 'succeeded')]);
    vi.mocked(scansApi.startLibraryScan).mockResolvedValue(scan('new', 'running') as never);
    vi.mocked(scansApi.cancelLibraryScan).mockResolvedValue(scan('new', 'cancelling') as never);

    await runAdminMutation(client, startLibraryScanMutation, { libraryId: library.id });
    expect(client.getQueryData(scansKey)).toEqual([
      scan('new', 'running'),
      scan('old', 'succeeded'),
    ]);

    await runAdminMutation(client, cancelLibraryScanMutation, {
      libraryId: library.id,
      scanId: 'new',
    });
    expect(client.getQueryData(scansKey)).toEqual([
      scan('new', 'cancelling'),
      scan('old', 'succeeded'),
    ]);
  });

  it('refreshes the scan list when a scan cannot start', async () => {
    const scansKey = queryKeys.libraryScans(library.id);
    seed(scansKey);
    vi.mocked(scansApi.startLibraryScan).mockRejectedValue(new Error('scan already running'));

    await expect(
      runAdminMutation(client, startLibraryScanMutation, { libraryId: library.id })
    ).rejects.toThrow('scan already running');
    expect(isInvalidated(scansKey)).toBe(true);
  });
});

describe('catalog entity writes', () => {
  it('a rename refreshes admin lists, the admin detail, the browse detail, and the directory', async () => {
    vi.mocked(entitiesApi.updateCatalogEntity).mockResolvedValue({} as never);
    const lists = queryKeys.adminCatalogEntities(library.id, 'performer');
    const otherLibrary = queryKeys.adminCatalogEntities('library-2', 'performer');
    const detail = queryKeys.adminCatalogEntity(library.id, 'p1');
    const browse = queryKeys.catalogEntity(library.id, 'p1');
    const shared = queryKeys.catalogEntityById('p1');
    const directory = queryKeys.entityDirectory(library.id, 'performer');
    seed(lists, otherLibrary, detail, browse, directory, shared);

    await runAdminMutation(client, renameCatalogEntityMutation, {
      libraryId: library.id,
      kind: 'performer',
      entityId: 'p1',
      name: 'Renamed',
    });

    expect([lists, detail, browse, directory].map(isInvalidated)).toEqual([true, true, true, true]);
    expect(isInvalidated(shared)).toBe(true);
    expect(isInvalidated(otherLibrary)).toBe(false);
  });

  it('a delete drops the deleted entity instead of refetching it', async () => {
    vi.mocked(entitiesApi.deleteCatalogEntity).mockResolvedValue(undefined);
    const detail = queryKeys.adminCatalogEntity(library.id, 'p1');
    const browse = queryKeys.catalogEntity(library.id, 'p1');
    const shared = queryKeys.catalogEntityById('p1');
    seed(detail, browse, shared);

    await runAdminMutation(client, deleteCatalogEntityMutation, {
      libraryId: library.id,
      kind: 'tag',
      entityId: 'p1',
    });

    expect(client.getQueryState(detail)).toBeUndefined();
    expect(client.getQueryState(browse)).toBeUndefined();
    expect(client.getQueryState(shared)).toBeUndefined();
  });
});

describe('dedupe review', () => {
  it('refreshes candidates and decisions after a review and after a conflict', async () => {
    const candidates = queryKeys.dedupeCandidates(library.id, 'pending');
    const decisions = queryKeys.dedupeDecisions(library.id, 'c1');
    const variables = {
      libraryId: library.id,
      candidateId: 'c1',
      input: { decision: 'reject' } as never,
    };
    seed(candidates, decisions);
    vi.mocked(dedupeApi.reviewDedupeCandidate).mockResolvedValueOnce({} as never);
    await runAdminMutation(client, reviewDedupeCandidateMutation, variables);
    expect([candidates, decisions].map(isInvalidated)).toEqual([true, true]);

    client.clear();
    seed(candidates, decisions);
    vi.mocked(dedupeApi.reviewDedupeCandidate).mockRejectedValueOnce(new Error('conflict'));
    await expect(
      runAdminMutation(client, reviewDedupeCandidateMutation, variables)
    ).rejects.toThrow('conflict');
    expect([candidates, decisions].map(isInvalidated)).toEqual([true, true]);
  });
});

describe('operational jobs', () => {
  const page = (...items: OperationalJob[]): InfiniteData<OperationalJobPage, string | null> => ({
    pages: [{ items, nextCursor: null } as OperationalJobPage],
    pageParams: [null],
  });

  it('folds an event into the cached job and every cached job list', () => {
    const event = {
      jobId: 'j1',
      sequence: 3,
      status: 'running',
      progress: 0.5,
      createdAt: '2026-10-10T00:00:00Z',
    } as unknown as OperationalJobEvent;
    const allJobs = queryKeys.operationalJobs(library.id, '', '');
    const runningJobs = queryKeys.operationalJobs(library.id, 'running', '');
    client.setQueryData(queryKeys.operationalJob(library.id, 'j1'), job('j1', 'queued'));
    client.setQueryData(allJobs, page(job('j1', 'queued'), job('j2', 'queued')));
    client.setQueryData(runningJobs, page(job('j1', 'queued')));

    applyOperationalJobEventToCache(client, library.id, event);

    const status = (key: QueryKey) =>
      client
        .getQueryData<InfiniteData<OperationalJobPage>>(key)
        ?.pages[0].items.map((item) => item.status);
    expect(
      client.getQueryData<OperationalJob>(queryKeys.operationalJob(library.id, 'j1'))?.status
    ).toBe('running');
    expect(status(allJobs)).toEqual(['running', 'queued']);
    expect(status(runningJobs)).toEqual(['running']);
    expect(isInvalidated(queryKeys.operationalJob(library.id, 'j1'))).toBe(false);

    applyOperationalJobEventToCache(client, library.id, { ...event, status: 'succeeded' });
    expect(isInvalidated(queryKeys.operationalJob(library.id, 'j1'))).toBe(true);
  });

  it('a cancel writes the returned job and refreshes every job list', async () => {
    const cancelled = job('j1', 'cancelling');
    vi.mocked(jobsApi.cancelOperationalJob).mockResolvedValue(cancelled);
    const lists = queryKeys.operationalJobs(library.id, '', '');
    seed(lists);

    await runAdminMutation(client, cancelOperationalJobMutation, job('j1', 'running'));

    expect(client.getQueryData(queryKeys.operationalJob(library.id, 'j1'))).toEqual(cancelled);
    expect(isInvalidated(lists)).toBe(true);
  });

  it('starting generated media refreshes generated assets and Activity', async () => {
    vi.mocked(assetsSdk.startThumbnailGeneration).mockResolvedValue({} as never);
    const assets = queryKeys.generatedAssets(library.id, '');
    const jobs = queryKeys.operationalJobs(library.id, '', '');
    seed(assets, jobs);

    await runAdminMutation(client, startGeneratedAssetMutation, {
      libraryId: library.id,
      request: { kind: 'thumbnail', body: {} as never },
    });

    expect([assets, jobs].map(isInvalidated)).toEqual([true, true]);
  });
});

describe('other admin areas', () => {
  it('artwork reset writes a missing artwork for its target', async () => {
    vi.mocked(assetsSdk.resetCatalogArtwork).mockResolvedValue(undefined);
    const target = {
      libraryId: library.id,
      targetKind: 'scene' as const,
      targetId: 's1',
      role: 'cover' as const,
    };

    await runAdminMutation(client, resetCatalogArtworkMutation, target);

    expect(client.getQueryData(queryKeys.catalogArtwork(target))).toMatchObject({
      ...target,
      status: 'missing',
      assetId: '',
    });
  });

  it('provider setup refreshes provider lists for every library', async () => {
    vi.mocked(metadataApi.setupMetadataProvider).mockResolvedValue({} as never);
    seed(queryKeys.metadataProviders(library.id), queryKeys.metadataProviders('library-2'));

    await runAdminMutation(client, setupMetadataProviderMutation, {
      libraryId: library.id,
      input: {} as never,
    });

    expect(isInvalidated(queryKeys.metadataProviders(library.id))).toBe(true);
    expect(isInvalidated(queryKeys.metadataProviders('library-2'))).toBe(true);
  });

  it('an override refreshes the field comparison and the entity reads that show it', async () => {
    vi.mocked(metadataApi.setMetadataOverride).mockResolvedValue({} as never);
    const comparison = queryKeys.metadataComparison(library.id, 'p1', 'name');
    const otherField = queryKeys.metadataComparison(library.id, 'p1', 'aliases');
    const browse = queryKeys.catalogEntity(library.id, 'p1');
    const shared = queryKeys.catalogEntityById('p1');
    seed(comparison, otherField, browse, shared);

    await runAdminMutation(client, setMetadataOverrideMutation, {
      libraryId: library.id,
      entityId: 'p1',
      field: 'name',
      value: 'Override',
    });

    expect(isInvalidated(shared)).toBe(true);
    expect([comparison, browse].map(isInvalidated)).toEqual([true, true]);
    expect(isInvalidated(otherField)).toBe(false);
  });

  it('only a committed catalog import refreshes the library catalog', async () => {
    vi.mocked(transferApi.importCatalog).mockResolvedValue({} as never);
    const entities = queryKeys.adminCatalogEntities(library.id, 'studio');
    const variables = {
      libraryId: library.id,
      value: {} as never,
      sourceRemap: {},
      pathRemap: {},
    };
    seed(entities);

    await runAdminMutation(client, importCatalogMutation, { ...variables, dryRun: true });
    expect(isInvalidated(entities)).toBe(false);

    await runAdminMutation(client, importCatalogMutation, { ...variables, dryRun: false });
    expect(isInvalidated(entities)).toBe(true);
  });

  it('a plugin action refreshes plugin lists and signed-in user-data reads', async () => {
    const keys = [
      queryKeys.pluginSources(),
      queryKeys.availablePlugins(),
      queryKeys.installedPlugins(),
      queryKeys.userDataCapability(),
      queryKeys.continueWatching('core', 'subject'),
      queryKeys.playbackProgress('core', 'subject'),
    ];
    seed(...keys);

    await runAdminMutation(client, pluginActionMutation, () => Promise.resolve());

    expect(keys.map(isInvalidated)).toEqual(keys.map(() => true));
  });

  it('a people operation refreshes every people read', async () => {
    const keys = [
      queryKeys.peopleInstallation(),
      queryKeys.peopleClusters(),
      queryKeys.peopleJobs(library.id),
    ];
    seed(...keys);

    await runAdminMutation(client, peopleOperationMutation, () => Promise.resolve());

    expect(keys.map(isInvalidated)).toEqual([true, true, true]);
  });
});
