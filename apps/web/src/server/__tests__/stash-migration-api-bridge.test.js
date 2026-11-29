import { describe, expect, it, vi } from 'vitest';

import { createStashMigrationApiBridge } from '../stash-migration-api-bridge.js';

const scene = {
  id: '00000000-0000-4000-8000-000000000001',
  title: 'Fixture scene',
  paths: {
    screenshot: '/api/v1/libraries/library-1/generated-assets/art-1/content',
    preview: '/api/v1/libraries/library-1/generated-assets/preview-1/content',
    stream: null,
    sprite: null,
    vtt: null,
  },
  files: [],
  performers: [],
  tags: [],
  studio: null,
};

const makeBridge = ({ jobs = [] } = {}) => {
  const catalog = {
    findScenes: vi.fn(async () => ({ count: 1, scenes: [scene] })),
    getSceneById: vi.fn(async () => scene),
    getPerformersLibraryPage: vi.fn(async () => ({ performers: [], total: 0 })),
    getStudiosLibraryPage: vi.fn(async () => ({ studios: [], total: 0 })),
    getTagsLibraryPage: vi.fn(async () => ({ tags: [], total: 0 })),
    getLibraryId: vi.fn(async () => 'library-1'),
  };
  const command = vi.fn(async (path, options = {}) => {
    if (path.endsWith('/playback-plans')) {
      return {
        sessionId: '00000000-0000-4000-8000-000000000002',
        masterManifestUrl:
          '/api/v1/playback-sessions/00000000-0000-4000-8000-000000000002/master.m3u8',
      };
    }
    if (path.endsWith('/jobs?limit=20')) return { items: jobs, nextCursor: null };
    if (options.method === 'DELETE') return { id: path.split('/').at(-1), status: 'cancelled' };
    const job = jobs.find((item) => item.id === path.split('/').at(-1));
    if (!job) throw new Error('Velvet migration command failed (404)');
    return job;
  });
  return { bridge: createStashMigrationApiBridge({ catalog, command }), catalog, command };
};

describe('bounded Stash migration API bridge', () => {
  it('maps an allowlisted scene read to canonical Velvet data', async () => {
    const { bridge, catalog } = makeBridge();
    const result = await bridge.execute({
      query: `query FindScenes($filter: FindFilterType) {
        findScenes(filter: $filter) { count scenes { id title paths { screenshot preview } } }
      }`,
      variables: { filter: { page: 1, per_page: 20, q: 'fixture' } },
    });

    expect(result).toEqual({
      data: {
        findScenes: {
          count: 1,
          scenes: [
            {
              id: scene.id,
              title: scene.title,
              paths: { screenshot: scene.paths.screenshot, preview: scene.paths.preview },
            },
          ],
        },
      },
    });
    expect(catalog.findScenes).toHaveBeenCalledWith({
      filter: { page: 1, per_page: 20, q: 'fixture' },
      sceneFilter: null,
    });
  });

  it('obtains an opaque HLS URL from Velvet only when stream is explicitly requested', async () => {
    const { bridge, command } = makeBridge();
    const result = await bridge.execute({
      query: `query FindScene($id: ID!) {
        findScene(id: $id) { id paths { stream screenshot } }
      }`,
      variables: { id: scene.id },
    });

    expect(result.data.findScene.paths.stream).toMatch(/^\/api\/v1\/playback-sessions\//);
    expect(command).toHaveBeenCalledWith(
      `/api/v1/scenes/${scene.id}/playback-plans`,
      expect.objectContaining({ method: 'POST' }),
      {}
    );
  });

  it('maps bounded job polling and cancellation to versioned Velvet commands', async () => {
    const { bridge, command } = makeBridge();
    await expect(
      bridge.execute({ query: 'query JobQueue { jobQueue { id status } }' })
    ).resolves.toEqual({ data: { jobQueue: [] } });
    await bridge.execute(
      {
        query: 'mutation StopJob($id: ID!) { stopJob(id: $id) { id status } }',
        variables: { id: '00000000-0000-4000-8000-000000000003' },
      },
      { actor: { roles: ['admin'] } }
    );

    expect(command).toHaveBeenCalledWith(
      '/api/v1/libraries/library-1/jobs?limit=20',
      {
        method: 'GET',
      },
      {}
    );
    expect(command).toHaveBeenCalledWith(
      '/api/v1/libraries/library-1/jobs/00000000-0000-4000-8000-000000000003',
      { method: 'DELETE' },
      { actor: { roles: ['admin'] } }
    );
  });

  it.each([
    ['browser reader', { id: 'reader', profile: { roles: ['user'] } }, false],
    ['device', { kind: 'device', userId: 'reader', tokenId: 'device-1', scope: 'device' }, false],
    ['noncanonical admin', { id: 'reader', profile: { roles: ['velvet-admin'] } }, false],
    ['missing actor', undefined, false],
    ['canonical admin', { id: 'admin', profile: { roles: ['admin'] } }, true],
    [
      'canonical realm admin',
      { id: 'admin', profile: { realm_access: { roles: ['admin'] } } },
      true,
    ],
  ])(
    'preserves ordinary polling and bounds extension task reads for %s',
    async (_name, actor, admin) => {
      const ordinary = {
        id: '00000000-0000-4000-8000-000000000003',
        type: 'library_scan',
        status: 'running',
        progress: 0.25,
        error: null,
      };
      const extension = {
        id: '00000000-0000-4000-8000-000000000004',
        type: 'extension_task',
        status: 'failed',
        description: 'Private extension task',
        progress: 0.625,
        error: { code: 'extension_failure', message: 'Private task failure' },
        arguments: { privateInput: 'internal argument' },
        result: { privateOutput: 'internal result' },
        resourceReadings: { memoryBytes: 1234 },
      };
      const ordinaryFields = {
        id: ordinary.id,
        status: 'RUNNING',
        description: 'library_scan',
        progress: 0.25,
        error: null,
      };
      const extensionFields = {
        id: extension.id,
        status: 'FAILED',
        description: 'Private extension task',
        progress: 0.625,
        error: 'Private task failure',
      };
      // The adapter supplies raw Core records regardless of the caller, like the service bearer.
      const { bridge } = makeBridge({ jobs: [extension, ordinary] });
      const context = { actor };
      const queue = await bridge.execute(
        { query: 'query JobQueue { jobQueue { id status description progress error } }' },
        context
      );
      const detail = (id) =>
        bridge.execute(
          {
            query:
              'query FindJob($id: ID!) { findJob(id: $id) { id status description progress error } }',
            variables: { id },
          },
          context
        );
      const ordinaryResult = await detail(ordinary.id);
      const extensionResult = await detail(extension.id);
      const absentResult = await detail('00000000-0000-4000-8000-000000000005');

      expect.soft(queue).toEqual({
        data: { jobQueue: admin ? [extensionFields, ordinaryFields] : [ordinaryFields] },
      });
      expect.soft(ordinaryResult).toEqual({ data: { findJob: ordinaryFields } });
      expect.soft(absentResult).toEqual({
        data: { findJob: null },
        errors: [
          {
            message: 'Velvet migration command failed (404)',
            extensions: { code: 'UNSUPPORTED_STASH_OPERATION' },
          },
        ],
      });
      expect
        .soft(extensionResult)
        .toEqual(admin ? { data: { findJob: extensionFields } } : absentResult);
    }
  );

  it.each([
    ['reader', { roles: ['user'] }, false],
    ['admins alias', { roles: ['user', 'admins'] }, false],
    ['administrator alias', { roles: ['administrator'] }, false],
    ['administrators alias', { roles: ['administrators'] }, false],
    ['velvet-admin alias', { roles: ['user', 'velvet-admin'] }, false],
    ['velvet_admin alias', { realm_access: { roles: ['velvet_admin'] } }, false],
    ['uppercase role', { roles: ['ADMIN'] }, false],
    ['mixed-case realm role', { realm_access: { roles: ['Admin'] } }, false],
    ['path suffix', { roles: ['tenant/admin'] }, false],
    ['singular role', { role: 'admin' }, false],
    ['isAdmin boolean', { isAdmin: true }, false],
    ['admin boolean', { admin: true }, false],
    ['scalar roles', { roles: 'admin' }, false],
    ['scalar realm roles', { realm_access: { roles: 'admin' } }, false],
    ['nested role array', { roles: [['admin']] }, false],
    ['nested realm role array', { realm_access: { roles: [['admin']] } }, false],
    ['canonical role', { roles: ['user', 'admin'] }, true],
    ['canonical realm role', { realm_access: { roles: ['admin'] } }, true],
    ['trimmed role', { roles: [' admin\t'] }, true],
    ['trimmed realm role', { realm_access: { roles: ['\nadmin '] } }, true],
  ])(
    'authorizes job cancellation only for canonical UserInfo roles: %s',
    async (_name, profile, allowed) => {
      const { bridge, command } = makeBridge();
      const context = { actor: { id: 'fixture-user', profile } };
      const result = await bridge.execute(
        {
          query: 'mutation StopJob($id: ID!) { stopJob(id: $id) { id status } }',
          variables: { id: '00000000-0000-4000-8000-000000000003' },
        },
        context
      );

      if (allowed) {
        expect(result.errors).toBeUndefined();
        expect(result.data.stopJob.status).toBe('CANCELLED');
        expect(command).toHaveBeenCalledTimes(1);
        expect(command).toHaveBeenCalledWith(
          '/api/v1/libraries/library-1/jobs/00000000-0000-4000-8000-000000000003',
          { method: 'DELETE' },
          context
        );
      } else {
        expect(command).not.toHaveBeenCalled();
        expect(result.errors?.[0]?.message).toBe('Administrator access is required.');
      }
    }
  );

  it.each([
    ['subscription Added { jobAdded { id } }', 'subscriptions'],
    ['mutation SQL { execSQL(sql: "DROP TABLE scenes") }', 'unknown mutation'],
    ['query Unknown { systemStatus { databasePath } }', 'unknown field'],
    ['query Introspection { __schema { types { name } } }', 'introspection'],
  ])('rejects %s', async (query) => {
    const { bridge, command } = makeBridge();
    const result = await bridge.execute({ query });
    expect(result.data).toBeUndefined();
    expect(result.errors?.[0]?.extensions?.code).toBe('UNSUPPORTED_STASH_OPERATION');
    expect(command).not.toHaveBeenCalled();
  });

  it('returns a typed migration diagnostic for retired Stash DLNA configuration', async () => {
    const { bridge, command } = makeBridge();
    const result = await bridge.execute({
      query: `query DLNAStatus { dlnaStatus { running recentIPAddresses } }`,
    });

    expect(result).toEqual({
      errors: [
        {
          message:
            'Stash DLNA and UPnP settings are not migrated. Velvet does not ship the optional adapter required for this protocol.',
          extensions: { code: 'UNSUPPORTED_STASH_DLNA_CONFIGURATION' },
        },
      ],
    });
    expect(bridge.operationIds.some((operationId) => /dlna|upnp/i.test(operationId))).toBe(false);
    expect(command).not.toHaveBeenCalled();
  });

  it('recognizes retired DLNA mutations whose verbs precede the protocol name', async () => {
    const { bridge, command } = makeBridge();
    const result = await bridge.execute({
      query: `mutation EnableService { enableDLNA(input: { duration: 5 }) }`,
    });

    expect(result.errors?.[0]?.extensions?.code).toBe('UNSUPPORTED_STASH_DLNA_CONFIGURATION');
    expect(command).not.toHaveBeenCalled();
  });

  it('does not infer retired protocol use from a caller-chosen operation name', async () => {
    const { bridge, catalog } = makeBridge();
    const result = await bridge.execute({
      query: `query DLNAReport { findScenes { count scenes { id title } } }`,
    });

    expect(result.errors?.[0]?.extensions?.code).toBe('UNSUPPORTED_STASH_OPERATION');
    expect(catalog.findScenes).not.toHaveBeenCalled();
  });
});
