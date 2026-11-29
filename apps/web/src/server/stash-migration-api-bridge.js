import { buildSchema, graphql, Kind, parse, visit } from 'graphql';

import { hasVelvetAdministratorClaim } from '../platform/admin/adminAccessClaims.js';

const MAX_QUERY_BYTES = 32 * 1024;
const MAX_VARIABLE_BYTES = 32 * 1024;
const MAX_PAGE_SIZE = 100;

const schema = buildSchema(`
  input FindFilterType { page: Int, per_page: Int, q: String, sort: String, direction: String }
  input EntityFilterType { value: [ID!], modifier: String }
  input SceneFilterType { performers: EntityFilterType, studios: EntityFilterType, tags: EntityFilterType }
  input PerformerFilterType { name: String }
  input StudioFilterType { name: String }
  input TagFilterType { name: String }

  type Version { version: String!, apiVersion: String!, migrationOnly: Boolean! }
  type Entity { id: ID!, name: String!, image_path: String, scene_count: Int! }
  type ScenePaths { screenshot: String, preview: String, stream: String, sprite: String, vtt: String }
  type SceneFile {
    duration: Float, size: Float, width: Int, height: Int, video_codec: String,
    audio_codec: String, bit_rate: Float, frame_rate: Float, format: String
  }
  type Caption { language_code: String, caption_type: String }
  type SceneMarker { id: ID!, title: String!, seconds: Float!, end_seconds: Float }
  type Scene {
    id: ID!, title: String!, details: String, date: String, created_at: String, updated_at: String,
    paths: ScenePaths!, files: [SceneFile!]!, studio: Entity, performers: [Entity!]!, tags: [Entity!]!,
    captions: [Caption!]!, scene_markers: [SceneMarker!]!, interactive: Boolean!
  }
  type FindScenesResult { count: Int!, scenes: [Scene!]! }
  type FindPerformersResult { count: Int!, performers: [Entity!]! }
  type FindStudiosResult { count: Int!, studios: [Entity!]! }
  type FindTagsResult { count: Int!, tags: [Entity!]! }
  type Job { id: ID!, status: String!, description: String, progress: Float, error: String }

  type Query {
    version: Version!
    findScene(id: ID!): Scene
    findScenes(filter: FindFilterType, scene_filter: SceneFilterType): FindScenesResult!
    findPerformers(filter: FindFilterType, performer_filter: PerformerFilterType): FindPerformersResult!
    findStudios(filter: FindFilterType, studio_filter: StudioFilterType): FindStudiosResult!
    findTags(filter: FindFilterType, tag_filter: TagFilterType): FindTagsResult!
    jobQueue: [Job!]!
    findJob(id: ID!): Job
  }
  type Mutation { stopJob(id: ID!): Job! }
`);

const allowedOperations = new Map([
  ['query:Version', 'version'],
  ['query:FindScene', 'findScene'],
  ['query:FindScenes', 'findScenes'],
  ['query:FindPerformers', 'findPerformers'],
  ['query:FindStudios', 'findStudios'],
  ['query:FindTags', 'findTags'],
  ['query:JobQueue', 'jobQueue'],
  ['query:FindJob', 'findJob'],
  ['mutation:StopJob', 'stopJob'],
]);

const unsupported = (message) => ({
  errors: [{ message, extensions: { code: 'UNSUPPORTED_STASH_OPERATION' } }],
});

const unsupportedDLNAConfiguration = () => ({
  errors: [
    {
      message:
        'Stash DLNA and UPnP settings are not migrated. Velvet does not ship the optional adapter required for this protocol.',
      extensions: { code: 'UNSUPPORTED_STASH_DLNA_CONFIGURATION' },
    },
  ],
});

const RETIRED_DLNA_FIELDS = new Set([
  'addTempDLNAIP',
  'disableDLNA',
  'dlnaStatus',
  'enableDLNA',
  'removeTempDLNAIP',
]);

const isRetiredDLNAOperation = (source) => {
  let matched = false;
  visit(parse(source), {
    Field(node) {
      if (RETIRED_DLNA_FIELDS.has(node.name.value)) matched = true;
    },
  });
  return matched;
};

const normalizePage = (filter = {}) => ({
  page: Math.max(1, Math.trunc(Number(filter.page) || 1)),
  limit: Math.min(MAX_PAGE_SIZE, Math.max(1, Math.trunc(Number(filter.per_page) || 50))),
});

const operationContract = (source) => {
  const document = parse(source);
  const operations = document.definitions.filter(
    (definition) => definition.kind === Kind.OPERATION_DEFINITION
  );
  if (
    operations.length !== 1 ||
    document.definitions.some((item) => item.kind !== Kind.OPERATION_DEFINITION)
  ) {
    return null;
  }
  const operation = operations[0];
  const name = operation.name?.value || '';
  const expectedRoot = allowedOperations.get(`${operation.operation}:${name}`);
  const rootFields = operation.selectionSet.selections.filter((item) => item.kind === Kind.FIELD);
  if (!expectedRoot || rootFields.length !== 1 || rootFields[0].name.value !== expectedRoot)
    return null;
  if (source.includes('__schema') || source.includes('__type')) return null;
  return { name, operation: operation.operation };
};

const selected = (info, ...path) => {
  let selections = info.fieldNodes.flatMap((node) => node.selectionSet?.selections || []);
  for (const segment of path) {
    const field = selections.find(
      (item) => item.kind === Kind.FIELD && item.name.value === segment
    );
    if (!field) return false;
    selections = field.selectionSet?.selections || [];
  }
  return true;
};

const playbackCapabilities = {
  containers: ['hls', 'mp4', 'webm', 'matroska'],
  videoCodecs: ['h264', 'hevc', 'vp9', 'av1'],
  audioCodecs: ['aac', 'opus', 'ac3', 'eac3'],
  subtitleFormats: ['webvtt'],
  hdrFormats: [],
  maxWidth: 7680,
  maxHeight: 4320,
  maxBitrate: 200000000,
  projections: ['flat', 'rectilinear', 'equirectangular_180', 'equirectangular_360'],
  stereoLayouts: ['mono', 'sbs', 'tb', 'ou'],
  vrViewModes: ['immersive', 'viewport_2d'],
  preferredSourceIds: [],
  allowRemux: true,
  allowTranscode: true,
};

const toEntity = (value) => ({
  id: value.id,
  name: value.name || '',
  image_path: value.image_path || value.artworkUrl || null,
  scene_count: Number(value.scene_count ?? value.sceneCount ?? 0),
});

const toJob = (value) => ({
  id: value.id,
  status: String(value.status || 'unknown').toUpperCase(),
  description: value.description || value.type || null,
  progress: Number.isFinite(value.progress) ? value.progress : null,
  error: value.error?.message || value.error || null,
});

// The migration command adapter uses a service bearer, so Core sees its authority,
// not the browser/device actor. Filter before mapping any extension-task fields.
const canReadJob = (value, context) =>
  value.type !== 'extension_task' || hasVelvetAdministratorClaim(context?.actor);

export function createStashMigrationApiBridge({ catalog, command }) {
  if (!catalog || typeof command !== 'function') {
    throw new Error('The Stash migration bridge requires Velvet catalog and command adapters');
  }

  const rootValue = {
    version: () => ({ version: '0.31.1-velvet-bridge', apiVersion: 'v1', migrationOnly: true }),
    findScenes: async ({ filter = {}, scene_filter: sceneFilter = null }) =>
      catalog.findScenes({
        filter: { ...filter, per_page: normalizePage(filter).limit },
        sceneFilter,
      }),
    findScene: async ({ id }, context, info) => {
      const sceneId = catalog.resolveSceneId ? await catalog.resolveSceneId(id) : id;
      const value = await catalog.getSceneById(sceneId);
      if (!value || !selected(info, 'paths', 'stream')) return value;
      const plan = await command(
        `/api/v1/scenes/${encodeURIComponent(sceneId)}/playback-plans`,
        { method: 'POST', body: { capabilities: playbackCapabilities } },
        context
      );
      return { ...value, paths: { ...value.paths, stream: plan.masterManifestUrl } };
    },
    findPerformers: async ({ filter = {} }) => {
      const { page, limit } = normalizePage(filter);
      const result = await catalog.getPerformersLibraryPage({
        startIndex: (page - 1) * limit,
        limit,
        query: filter.q || '',
      });
      return { count: result.total, performers: result.performers.map(toEntity) };
    },
    findStudios: async ({ filter = {} }) => {
      const { page, limit } = normalizePage(filter);
      const result = await catalog.getStudiosLibraryPage({
        startIndex: (page - 1) * limit,
        limit,
        query: filter.q || '',
      });
      return { count: result.total, studios: result.studios.map(toEntity) };
    },
    findTags: async ({ filter = {} }) => {
      const { page, limit } = normalizePage(filter);
      const result = await catalog.getTagsLibraryPage({
        startIndex: (page - 1) * limit,
        limit,
        query: filter.q || '',
      });
      return { count: result.total, tags: result.tags.map(toEntity) };
    },
    jobQueue: async (_args, context) => {
      const libraryId = await catalog.getLibraryId();
      const result = await command(
        `/api/v1/libraries/${libraryId}/jobs?limit=20`,
        { method: 'GET' },
        context
      );
      return (result.items || []).filter((job) => canReadJob(job, context)).map(toJob);
    },
    findJob: async ({ id }, context) => {
      const libraryId = await catalog.getLibraryId();
      const result = await command(
        `/api/v1/libraries/${libraryId}/jobs/${encodeURIComponent(id)}`,
        { method: 'GET' },
        context
      );
      if (!canReadJob(result, context)) {
        // Match the production command adapter's absent-ID error, including the
        // GraphQL envelope and HTTP status produced by the route.
        throw new Error('Velvet migration command failed (404)');
      }
      return toJob(result);
    },
    stopJob: async ({ id }, context) => {
      if (!hasVelvetAdministratorClaim(context?.actor)) {
        throw new Error('Administrator access is required.');
      }
      const libraryId = await catalog.getLibraryId();
      const result = await command(
        `/api/v1/libraries/${libraryId}/jobs/${encodeURIComponent(id)}`,
        { method: 'DELETE' },
        context
      );
      return toJob(result);
    },
  };

  return Object.freeze({
    operationIds: Object.freeze([...allowedOperations.keys()]),
    identify(body) {
      try {
        return operationContract(typeof body?.query === 'string' ? body.query : '')?.name || null;
      } catch {
        return null;
      }
    },
    async execute(body, context = {}) {
      const source = typeof body?.query === 'string' ? body.query : '';
      let variableBytes;
      try {
        variableBytes = Buffer.byteLength(JSON.stringify(body?.variables || {}));
      } catch {
        return unsupported('Variables must be bounded JSON.');
      }
      if (
        !source ||
        Buffer.byteLength(source) > MAX_QUERY_BYTES ||
        variableBytes > MAX_VARIABLE_BYTES
      ) {
        return unsupported('The migration operation exceeds the bounded bridge contract.');
      }
      try {
        if (isRetiredDLNAOperation(source)) return unsupportedDLNAConfiguration();
        if (!operationContract(source)) {
          return unsupported('That Stash operation is not supported by the migration bridge.');
        }
      } catch {
        return unsupported('The migration operation is not valid GraphQL.');
      }

      const result = await graphql({
        schema,
        source,
        rootValue,
        contextValue: context,
        variableValues: body?.variables || {},
        operationName: body?.operationName,
      });
      if (!result.errors) return result;
      return {
        ...result,
        errors: result.errors.map((error) => ({
          message: error.message,
          extensions: { code: 'UNSUPPORTED_STASH_OPERATION' },
        })),
      };
    },
  });
}
