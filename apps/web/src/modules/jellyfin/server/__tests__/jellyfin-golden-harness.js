// Golden fixture recorder for the Node Jellyfin/Emby adapter (test-only).
//
// The fixtures under `../../__fixtures__/golden/` are the contract the `protocol-jellyfin` plugin must
// meet. This module serves
// `core-dataset.json` as Velvet Core's /api/v1 answers, sends each case's request through the
// Express router, and turns what came back into a stable JSON record: volatile values (the clock,
// random IDs, play-session proofs) are replaced by placeholders, and the Core calls the adapter made
// are listed in a stable order.

import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { coreEtagMatches, goHeaders, goServerAnswer, serveContent } from './go-serve-content.js';

export const GOLDEN_DIR = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  '../../__fixtures__/golden'
);

// Fixture labels for the router's RegExp routes, keyed by the RegExp's source text. A RegExp route
// missing here shows up in the route-coverage check as its raw source, so a new one fails until it
// has a label and a case.
const REGEXP_ROUTE_LABELS = new Map([
  [
    String(/^\/Videos\/(?<itemId>[^/]+?)\/stream\.(?<format>[^/.]+?)\/?$/i),
    '/Videos/:itemId/stream.:format',
  ],
  [String(/^\/?$/), '/'],
]);

const routeLabel = (routePath) =>
  routePath instanceof RegExp
    ? (REGEXP_ROUTE_LABELS.get(String(routePath)) ?? String(routePath))
    : String(routePath);

const isRouter = (handle) => typeof handle === 'function' && Array.isArray(handle.stack);

/**
 * Runs `load` (which imports or builds routers) with `Router.prototype.use` recording on each new
 * layer the path it mounts at, which Express 5's Layer does not keep. `Router` is
 * `express.Router`.
 */
export async function withMountPaths(Router, load) {
  const original = Router.prototype.use;
  Router.prototype.use = function use(...args) {
    const before = this.stack.length;
    const result = original.apply(this, args);
    // As Router.prototype.use reads its arguments: a leading non-function is the path.
    let first = args[0];
    while (Array.isArray(first) && first.length > 0) [first] = first;
    const mountPath = typeof first === 'function' ? '/' : args[0];
    for (const layer of this.stack.slice(before)) layer.mountPath = mountPath;
    return result;
  };
  try {
    return await load();
  } finally {
    Router.prototype.use = original;
  }
}

// The label a mounted router adds in front of its routes' labels.
const mountLabel = (layer) => {
  if (layer.slash) return '';
  if (typeof layer.mountPath !== 'string') {
    throw new Error(
      layer.mountPath === undefined
        ? 'a router is mounted at a path that was not recorded: load the routes through withMountPaths'
        : `a router is mounted at a non-string path: ${String(layer.mountPath)}`
    );
  }
  return layer.mountPath.replace(/\/+$/, '');
};

/**
 * Every `METHOD path` the live Express router serves, as `{ label, route }`, read from its stack
 * (and the stacks of the routers it mounts, under their mount paths), so RegExp routes and routes
 * registered with a computed or array path count too. `router.all` routes are `ALL`; a route with
 * `all` and other methods is refused, since it has no single answer per method. Express also
 * answers HEAD on a GET route; that implicit HEAD is not listed.
 */
export const servedRoutes = (router, mount = '') =>
  router.stack.flatMap((layer) => {
    if (isRouter(layer.handle)) return servedRoutes(layer.handle, mount + mountLabel(layer));
    if (!layer.route) return [];
    const { route } = layer;
    const paths = Array.isArray(route.path) ? route.path : [route.path];
    const named = Object.keys(route.methods).filter((method) => method !== '_all');
    if (route.methods._all && named.length > 0) {
      throw new Error(`${paths.map(routeLabel)} has all() alongside ${named}`);
    }
    const methods = route.methods._all ? ['ALL'] : named.map((method) => method.toUpperCase());
    return paths.flatMap((routePath) =>
      methods.map((method) => ({ label: `${method} ${mount}${routeLabel(routePath)}`, route }))
    );
  });
export const loadGoldenDataset = () =>
  JSON.parse(fs.readFileSync(path.join(GOLDEN_DIR, 'core-dataset.json'), 'utf8'));

// The clock every case runs at; it appears in fixtures as `<now>`.
export const GOLDEN_NOW = new Date('2026-03-04T05:06:07.000Z');
export const GOLDEN_CORE_ORIGIN = 'http://velvet-server:8080';
export const GOLDEN_CATALOG_TOKEN = 'catalog-secret';
export const GOLDEN_PROTOCOL_TOKEN = 'protocol-secret-abcdef0123456789';

// The signed-in player every `player` case acts as.
export const GOLDEN_PLAYER = Object.freeze({
  username: 'viewer',
  code: 'golden-code',
  token: 'viewer:golden-code',
  userId: '0123456789abcdef0123456789abcdef',
  accountId: 'b'.repeat(64),
  tokenId: 'golden-credential',
});
export const GOLDEN_PLAYLIST_ID = 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa';
export const GOLDEN_UNKNOWN_SCENE_ID = 'dddddddd-dddd-4ddd-8ddd-dddddddddddd';

const UUID = /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/gi;
// A play-session ID is `<Core session ID>.<HMAC proof>`; the proof (43 base64url characters) is
// the Node adapter's own signature and is replaced by `<proof>`.
const PLAY_SESSION_PROOF =
  /([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.[A-Za-z0-9_-]{43}(?![A-Za-z0-9_-])/gi;
// Response headers that belong to the protocol. Express's own (ETag, Date, X-Powered-By,
// Content-Length of a JSON body, connection headers) are not part of the contract.
const RECORDED_RESPONSE_HEADERS = [
  'accept-ranges',
  'cache-control',
  'content-disposition',
  'content-range',
  'content-type',
  'location',
  'retry-after',
];
// Media and resource responses (video, HLS manifests, artwork, multipart ranges) and 304s also
// carry the validators and length the adapter copies from Core.
const RECORDED_MEDIA_RESPONSE_HEADERS = ['content-length', 'etag', 'last-modified'];
const MEDIA_CONTENT_TYPE = /^(?:video|audio|image)\/|mpegurl|octet-stream|^multipart\/byteranges/i;
// Go's multipart writer picks a random 60-hex-character boundary for every multi-range answer.
const MULTIPART_BOUNDARY = /^multipart\/byteranges; boundary=([0-9a-f]{60})$/;

const findAnsweringRoute = (router, method, pathname, mount) => {
  for (const layer of router.stack) {
    if (isRouter(layer.handle)) {
      if (!layer.match(pathname)) continue;
      const rest = pathname.slice(layer.path.length) || '/';
      const found = findAnsweringRoute(layer.handle, method, rest, mount + mountLabel(layer));
      if (found) return found;
      continue;
    }
    if (!layer.route || !layer.route._handlesMethod(method)) continue;
    // Each of the route's paths has its own matcher, in order.
    const index = layer.matchers.findIndex((matches) => matches(pathname));
    if (index < 0) continue;
    const { route } = layer;
    const paths = Array.isArray(route.path) ? route.path : [route.path];
    const answeredAs = route.methods._all
      ? 'ALL'
      : method === 'HEAD' && !route.methods.head
        ? 'GET'
        : method;
    return { label: `${answeredAs} ${mount}${routeLabel(paths[index])}`, route };
  }
  return null;
};

/**
 * The route that answers `method` on `requestPath` (a recorded `/jellyfin/…` or `/emby/…` path),
 * as `{ label, route }`: the first route in the router's stack that matches, as Express picks it,
 * through mounted routers and including GET routes answering HEAD. `null` when only the router's
 * middleware would see it.
 */
export const answeringRoute = (router, method, requestPath) => {
  const pathname =
    new URL(requestPath, 'http://golden.invalid').pathname.replace(
      /^\/(?:jellyfin|emby)(?=\/|$)/i,
      ''
    ) || '/';
  return findAnsweringRoute(router, method, pathname, '');
};

const json = (body, status = 200, headers = {}) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'content-type': 'application/json', ...headers },
  });

const headerValue = (headers, name) => {
  if (!headers) return undefined;
  if (typeof headers.get === 'function') return headers.get(name) ?? undefined;
  const key = Object.keys(headers).find((item) => item.toLowerCase() === name.toLowerCase());
  return key === undefined ? undefined : headers[key];
};

const coreSceneSummary = (scene) => ({
  id: scene.id,
  libraryId: scene.libraryId,
  title: scene.title,
  description: scene.description,
  releaseDate: scene.releaseDate,
  createdAt: scene.createdAt,
  updatedAt: scene.updatedAt,
  artworkState: scene.artworkState,
  artworkUrl: scene.artworkUrl,
});

const coreSceneDetail = (scene, dataset) => ({
  ...coreSceneSummary(scene),
  library: { id: scene.libraryId, name: dataset.libraryName },
  editions: [
    {
      id: scene.presentation.editionId,
      name: 'Main',
      position: 0,
      presentations: [
        {
          id: scene.presentation.id,
          position: 0,
          kind: scene.presentation.kind,
          projection: scene.presentation.projection,
          horizontalFov: 0,
          verticalFov: 0,
          stereoLayout: 'mono',
          eyeOrder: 'left-first',
          lensProfile: '',
          flatViewMode: 'native',
          projectionEvidence: null,
          renditions: [
            {
              id: scene.rendition.id,
              position: 0,
              label: 'Original',
              container: scene.rendition.container,
              videoCodec: scene.rendition.videoCodec,
              audioCodec: scene.rendition.audioCodec,
              subtitleCodec: '',
              hdrFormat: '',
              bitDepth: 8,
              width: scene.rendition.width,
              height: scene.rendition.height,
              bitrate: scene.rendition.bitrate,
              durationMs: scene.rendition.durationMs,
              blob: {
                id: `blob-${scene.rendition.id}`,
                sha256: 'a'.repeat(64),
                size: scene.rendition.size,
              },
              availability: [{ locationId: 'location-1', available: true }],
              seekAssets: [],
              timedActions: [],
            },
          ],
        },
      ],
    },
  ],
  externalAliases: [],
});

const coreEntity = (entity, dataset) => ({
  id: entity.id,
  libraryId: dataset.libraryId,
  kind: entity.kind,
  name: entity.name,
  description: entity.description,
  sceneCount: entity.sceneIds.length,
  artworkState: 'missing',
  artworkUrl: '',
  parentId: null,
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
});

const credentialKind = (headers) => {
  const authorization = String(headerValue(headers, 'authorization') || '');
  if (authorization === `Bearer ${GOLDEN_CATALOG_TOKEN}`) return 'catalog';
  if (authorization === `Bearer ${GOLDEN_PROTOCOL_TOKEN}`) {
    return headerValue(headers, 'velvet-device-credential') ? 'protocol+owner' : 'protocol';
  }
  return authorization ? 'unknown' : 'none';
};

// Request headers a recorded Core call lists, and the key it lists each under.
const FORWARDED_MEDIA_REQUEST_HEADERS = [
  ['range', 'range'],
  ['if-range', 'ifRange'],
  ['if-match', 'ifMatch'],
  ['if-none-match', 'ifNoneMatch'],
  ['if-modified-since', 'ifModifiedSince'],
  ['if-unmodified-since', 'ifUnmodifiedSince'],
];

const SCENE_RELATIONSHIP = /^\/api\/v1\/scenes\/([^/]+)\/relationships\/(performer|studio|tag)$/;
const SCENE_MARKERS = /^\/api\/v1\/scenes\/([^/]+)\/markers$/;
const SCENE_PLAN = /^\/api\/v1\/scenes\/([^/]+)\/playback-plans$/;
const SESSION_MASTER = /^\/api\/v1\/playback-sessions\/([^/]+)\/master\.m3u8$/;
const SESSION_RESOURCE = /^\/api\/v1\/playback-sessions\/[^/]+\/resources\/[^/]+$/;
const SESSION = /^\/api\/v1\/playback-sessions\/[^/]+$/;
const RENDITION_ORIGINAL = /^\/api\/v1\/scenes\/[^/]+\/renditions\/[^/]+\/original$/;
const SCENE_DETAIL = /^\/api\/v1\/scenes\/([^/]+)$/;

/**
 * Velvet Core as the adapter sees it, serving `dataset`. Every call is recorded in `calls` with
 * the credential it carried (`catalog`, `protocol`, or `protocol+owner` when it carried the
 * player's credential headers); `unexpected` lists calls Core does not serve.
 */
export function createGoldenCore(dataset = loadGoldenDataset()) {
  const calls = [];
  const unexpected = [];
  const scenes = new Map(dataset.scenes.map((scene) => [scene.id, scene]));
  const entities = new Map(dataset.entities.map((entity) => [entity.id, entity]));
  const libraryPath = `/api/v1/libraries/${dataset.libraryId}`;
  const entityGraphPath = new RegExp(`^${libraryPath}/entities/([^/]+)$`);
  const bytes = (base64) => new Uint8Array(Buffer.from(base64, 'base64'));
  const { lastModified, mediaRule } = dataset.playback;
  // Core's media answer for one `mediaRule` kind: the kind's headers (ETag `"<sha256>"` of the
  // content), Core's own If-None-Match 304 where the kind has one, the headers Core sets after
  // that check, then Go's http.ServeContent.
  const serveMedia = (kind, method, content, init) => {
    const rule = mediaRule.kinds[kind];
    const sha256 = crypto.createHash('sha256').update(content).digest('hex');
    const headers = goHeaders();
    const setAll = (values) => {
      for (const [name, value] of Object.entries(values)) {
        headers.set(name, value.replace('<sha256>', sha256));
      }
    };
    const header = (name) => headerValue(init.headers, name);
    setAll(rule.headers);
    let answer;
    if (rule.coreIfNoneMatch && coreEtagMatches(header('if-none-match'), headers.get('etag'))) {
      answer = goServerAnswer(method, 304, headers);
    } else {
      setAll(rule.headersAfterIfNoneMatch);
      answer = serveContent({ method, header }, headers, lastModified, content);
    }
    return new Response(answer.body, { status: answer.status, headers: answer.headers });
  };
  const sceneNotFound = () => json({ error: { code: 'scene_not_found' } }, 404);

  const route = (method, url, init) => {
    const { pathname, searchParams } = url;
    const readable = method === 'GET' || method === 'HEAD';

    if (method === 'GET' && pathname === `${libraryPath}/scenes`) {
      const query = (searchParams.get('q') || '').toLocaleLowerCase();
      const ids = searchParams.get('ids')?.split(',');
      const items = dataset.scenes
        .filter((scene) => !ids || ids.includes(scene.id))
        .filter(
          (scene) =>
            !query ||
            scene.title.toLocaleLowerCase().includes(query) ||
            scene.description.toLocaleLowerCase().includes(query)
        )
        .filter((scene) =>
          ['performer', 'studio', 'tag'].every((kind) => {
            const wanted = searchParams.get(`${kind}Id`);
            return !wanted || scene.relationships[kind].some((entity) => entity.id === wanted);
          })
        )
        .sort((left, right) => right.createdAt.localeCompare(left.createdAt));
      const limit = Number(searchParams.get('limit') || 50);
      return json({
        items: items.slice(0, limit).map(coreSceneSummary),
        total: items.length,
        targets: [],
        nextCursor: null,
      });
    }
    if (method === 'GET' && pathname === `${libraryPath}/entity-directory/summary`) {
      const kind = searchParams.get('kind');
      const items = dataset.entities.filter((entity) => entity.kind === kind);
      return json({
        items: items.slice(0, Number(searchParams.get('limit') || 50)).map((entity) => ({
          id: entity.id,
          name: entity.name,
          sceneCount: entity.sceneIds.length,
          artworkUrl: '',
        })),
        total: items.length,
        nextCursor: null,
      });
    }
    if (method === 'GET' && pathname === `${libraryPath}/entities`) {
      const kind = searchParams.get('kind');
      const items = dataset.entities.filter((entity) => entity.kind === kind);
      return json({
        items: items.map((entity) => coreEntity(entity, dataset)),
        targets: [],
        total: items.length,
        nextCursor: null,
      });
    }
    const entityGraph = pathname.match(entityGraphPath);
    if (method === 'GET' && entityGraph) {
      const entity = entities.get(entityGraph[1]);
      if (!entity) return json({ error: { code: 'entity_not_found' } }, 404);
      return json({
        entity: coreEntity(entity, dataset),
        parent: null,
        children: [],
        scenes: entity.sceneIds.map((id) => ({ id, title: scenes.get(id).title })),
        markers: [],
        childCount: 0,
        sceneCount: entity.sceneIds.length,
        markerCount: 0,
        externalAliasCount: 0,
        metadataClaimCount: 0,
        externalAliases: [],
        metadataClaims: [],
      });
    }
    if (method === 'GET' && pathname === '/api/v1/scenes/resolve') {
      const sceneId = dataset.legacySceneAliases[searchParams.get('externalId')];
      return sceneId ? json({ sceneId }) : sceneNotFound();
    }
    const relationship = pathname.match(SCENE_RELATIONSHIP);
    if (method === 'GET' && relationship) {
      const scene = scenes.get(relationship[1]);
      if (!scene) return sceneNotFound();
      return json({
        items: scene.relationships[relationship[2]].map((entity) => ({
          id: entity.id,
          libraryId: dataset.libraryId,
          kind: relationship[2],
          name: entity.name,
        })),
      });
    }
    const markers = pathname.match(SCENE_MARKERS);
    if (method === 'GET' && markers) {
      const scene = scenes.get(markers[1]);
      return scene ? json({ items: scene.markers }) : sceneNotFound();
    }
    const plan = pathname.match(SCENE_PLAN);
    if (method === 'POST' && plan) {
      const scene = scenes.get(plan[1]);
      if (!scene) return sceneNotFound();
      const { capabilities } = JSON.parse(init.body);
      if (!capabilities.audioCodecs.includes('aac')) {
        return json(
          { error: { code: 'bitrate_exceeds_policy', message: 'No rendition fits.' } },
          409
        );
      }
      const intent = capabilities.containers.includes(scene.rendition.container)
        ? 'direct'
        : capabilities.containers.some((container) => ['mp4', 'mkv'].includes(container))
          ? 'remux'
          : 'transcode';
      const sessionId = dataset.playback.sessionIdsByIntent[intent];
      return json({
        sceneId: scene.id,
        editionId: scene.presentation.editionId,
        presentation: { id: scene.presentation.id },
        rendition: { id: scene.rendition.id },
        replica: { locationId: 'location-1' },
        intent,
        executorPlan: { preferred: 'software', hardwareCapabilityKey: null, fallback: '' },
        streamPlan: {},
        reasonCodes: [],
        fallbacks: [],
        sessionId,
        masterManifestUrl: `/api/v1/playback-sessions/${sessionId}/master.m3u8`,
      });
    }
    const master = pathname.match(SESSION_MASTER);
    if (readable && master) {
      const manifest = Buffer.from(
        `#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1000000\n/api/v1/playback-sessions/${master[1]}/resources/${dataset.playback.resourceId}\n`
      );
      return serveMedia('master', method, manifest, init);
    }
    if (readable && SESSION_RESOURCE.test(pathname)) {
      return serveMedia('resource', method, bytes(dataset.playback.segmentBytesBase64), init);
    }
    if (method === 'DELETE' && SESSION.test(pathname)) {
      return new Response(null, { status: 204 });
    }
    if (readable && RENDITION_ORIGINAL.test(pathname)) {
      return serveMedia('original', method, bytes(dataset.playback.originalBytesBase64), init);
    }
    const artworkScene = dataset.scenes.find(
      (item) => item.artworkUrl && item.artworkUrl === pathname
    );
    if (readable && artworkScene) {
      return serveMedia('artwork', method, bytes(dataset.playback.artworkBytesBase64), init);
    }
    const detail = pathname.match(SCENE_DETAIL);
    if (method === 'GET' && detail) {
      const found = scenes.get(detail[1]);
      return found ? json(coreSceneDetail(found, dataset)) : sceneNotFound();
    }
    return null;
  };

  const fetch = async (input, init = {}) => {
    const url = new URL(String(input));
    const method = String(init.method || 'GET').toUpperCase();
    const call = {
      method,
      path: `${url.pathname}${url.search}`,
      credential: credentialKind(init.headers),
    };
    if (headerValue(init.headers, 'velvet-acting-account')) call.actingAccount = true;
    // The range and validators the adapter passed on, which decide Core's media answer.
    for (const [name, key] of FORWARDED_MEDIA_REQUEST_HEADERS) {
      const value = headerValue(init.headers, name);
      if (value) call[key] = value;
    }
    if (init.body !== undefined && init.body !== null) call.body = JSON.parse(init.body);
    calls.push(call);
    const response = route(method, url, init);
    if (response) return response;
    unexpected.push(`${method} ${call.path}`);
    return json({ error: { code: 'not_found' } }, 404);
  };

  return { fetch, calls, unexpected };
}

/** Send one request to `server` and read back status, headers and the raw body bytes. */
export const sendRequest = (server, { method, path: requestPath, headers = {}, body, bodyText }) =>
  new Promise((resolve, reject) => {
    const payload =
      body !== undefined ? JSON.stringify(body) : bodyText !== undefined ? bodyText : null;
    const contentType =
      headers['Content-Type'] ||
      headers['content-type'] ||
      (body !== undefined ? 'application/json' : 'text/plain');
    const request = http.request(
      {
        hostname: '127.0.0.1',
        port: server.address().port,
        path: requestPath,
        method,
        headers: {
          ...headers,
          ...(payload !== null
            ? { 'content-type': contentType, 'content-length': Buffer.byteLength(payload) }
            : {}),
        },
      },
      (response) => {
        const chunks = [];
        response.on('data', (chunk) => chunks.push(chunk));
        response.on('end', () =>
          resolve({
            status: response.statusCode,
            headers: response.headers,
            bytes: Buffer.concat(chunks),
          })
        );
      }
    );
    request.on('error', reject);
    if (payload !== null) request.write(payload);
    request.end();
  });

/** The response body as the fixture keeps it: parsed JSON, text, or base64 bytes. */
export const decodeBody = (contentType, bytes) => {
  if (bytes.length === 0) return {};
  const type = String(contentType || '');
  if (type.includes('json')) return { body: JSON.parse(bytes.toString('utf8')) };
  if (type.startsWith('text/') || type.includes('mpegurl') || type.includes('yaml')) {
    return { bodyText: bytes.toString('utf8') };
  }
  return { bodyBase64: bytes.toString('base64') };
};

/**
 * Replaces volatile values with placeholders, deterministically: the golden clock becomes
 * `<now>`, a play-session proof becomes `<proof>`, and a UUID the dataset does not define becomes
 * `<uuid-N>` (numbered by first appearance within the case).
 */
export function createNormalizer(knownIds) {
  const known = new Set([...knownIds].map((id) => id.toLowerCase()));
  const random = new Map();
  const nowIso = GOLDEN_NOW.toISOString();
  const text = (value) =>
    value
      .split(nowIso)
      .join('<now>')
      .replace(PLAY_SESSION_PROOF, '$1.<proof>')
      .replace(UUID, (id) => {
        if (known.has(id.toLowerCase())) return id;
        if (!random.has(id)) random.set(id, `<uuid-${random.size + 1}>`);
        return random.get(id);
      });
  const walk = (value) => {
    if (typeof value === 'string') return text(value);
    if (Array.isArray(value)) return value.map(walk);
    if (value && typeof value === 'object') {
      return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, walk(item)]));
    }
    return value;
  };
  return walk;
}

export const datasetIds = (dataset) => [
  dataset.libraryId,
  ...dataset.scenes.flatMap((scene) => [scene.id, scene.rendition.id]),
  ...dataset.scenes.flatMap((scene) => scene.markers.map((marker) => marker.id)),
  ...dataset.entities.map((entity) => entity.id),
  ...Object.values(dataset.playback.sessionIdsByIntent),
  dataset.playback.resourceId,
  GOLDEN_PLAYLIST_ID,
  GOLDEN_UNKNOWN_SCENE_ID,
];

const callOrder = (left, right) =>
  `${left.path} ${left.method}`.localeCompare(`${right.path} ${right.method}`) ||
  JSON.stringify(left).localeCompare(JSON.stringify(right));

// A binding placeholder in a request: `{{name}}`.
const BINDING_PLACEHOLDER = /\{\{[A-Za-z][A-Za-z0-9]*\}\}/g;

// RFC 6901.
const readJsonPointer = (value, pointer) => {
  if (pointer === '') return value;
  if (!pointer.startsWith('/')) throw new Error(`not a JSON pointer: ${pointer}`);
  return pointer
    .slice(1)
    .split('/')
    .map((token) => token.replace(/~1/g, '/').replace(/~0/g, '~'))
    .reduce(
      (node, token) => (node === null || node === undefined ? undefined : node[token]),
      value
    );
};

/** The value a binding's `extract` names in a dependency's raw answer. */
export const extractBinding = (answer, extract) => {
  const kinds = ['jsonPointer', 'header', 'manifestLinePrefix'].filter((kind) => kind in extract);
  if (kinds.length !== 1) throw new Error(`a binding extracts exactly one value: ${kinds}`);
  let value;
  if (kinds[0] === 'jsonPointer') value = readJsonPointer(answer.body, extract.jsonPointer);
  if (kinds[0] === 'header') value = answer.headers?.[extract.header.toLowerCase()];
  if (kinds[0] === 'manifestLinePrefix') {
    value = String(answer.bodyText ?? '')
      .split('\n')
      .find((line) => line.startsWith(extract.manifestLinePrefix));
  }
  if (typeof value !== 'string' || value === '') {
    throw new Error(`nothing to extract for ${JSON.stringify(extract)}`);
  }
  if (extract.urlPart === 'pathname') return new URL(value, 'http://golden.invalid').pathname;
  if (extract.urlPart !== undefined) throw new Error(`unknown urlPart ${extract.urlPart}`);
  return value;
};

/**
 * The request a case sends: its recorded request with each binding's placeholder replaced by the
 * value the binding extracts from the raw answer of a case in its `dependsOn` (`answers`, by case
 * ID). A placeholder no binding fills, a binding whose placeholder is not in the request, and a
 * binding from a case outside `dependsOn` all fail.
 */
export function resolveGoldenRequest(goldenCase, answers) {
  const values = new Map();
  for (const binding of goldenCase.bindings ?? []) {
    if (!(goldenCase.dependsOn ?? []).includes(binding.from)) {
      throw new Error(
        `${goldenCase.id} binds ${binding.into} from ${binding.from}, not in dependsOn`
      );
    }
    const answer = answers[binding.from];
    if (!answer) throw new Error(`${goldenCase.id}: ${binding.from} has not run`);
    const value = extractBinding(answer, binding.extract);
    if (binding.encode !== undefined && binding.encode !== 'uriComponent') {
      throw new Error(`unknown binding encoding ${binding.encode}`);
    }
    values.set(binding.into, binding.encode === 'uriComponent' ? encodeURIComponent(value) : value);
  }
  const used = new Set();
  const fill = (value) => {
    if (typeof value === 'string') {
      return value.replace(BINDING_PLACEHOLDER, (placeholder) => {
        if (!values.has(placeholder)) {
          throw new Error(`${goldenCase.id}: no binding fills ${placeholder}`);
        }
        used.add(placeholder);
        return values.get(placeholder);
      });
    }
    if (Array.isArray(value)) return value.map(fill);
    if (value && typeof value === 'object') {
      return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, fill(item)]));
    }
    return value;
  };
  const request = fill(goldenCase.request);
  const unused = [...values.keys()].filter((placeholder) => !used.has(placeholder));
  if (unused.length > 0) throw new Error(`${goldenCase.id}: unused bindings ${unused}`);
  return request;
}

/**
 * Runs one case and returns its fixture record. `context.raw` holds the raw (not normalized)
 * answers of the cases in its `dependsOn`, by case ID, which its `bindings` read. The record keeps
 * the request with its placeholders, as a replay starts from it.
 */
export async function recordGoldenCase(server, core, goldenCase, context) {
  const request = resolveGoldenRequest(goldenCase, context.raw);
  const recordedRequest = goldenCase.request;
  const firstCall = core.calls.length;
  const firstUnexpected = core.unexpected.length;
  const response = await sendRequest(server, request);
  // Some routes answer before their best-effort Core calls settle; let them finish.
  await new Promise((resolve) => setTimeout(resolve, 5));
  context.raw[goldenCase.id] = {
    status: response.status,
    headers: response.headers,
    ...decodeBody(response.headers['content-type'], response.bytes),
  };

  const contentType = String(response.headers['content-type'] || '');
  const recordedHeaders =
    MEDIA_CONTENT_TYPE.test(contentType) || response.status === 304 || response.status === 416
      ? [...RECORDED_RESPONSE_HEADERS, ...RECORDED_MEDIA_RESPONSE_HEADERS].sort()
      : RECORDED_RESPONSE_HEADERS;
  const headers = Object.fromEntries(
    recordedHeaders
      .filter((name) => response.headers[name] !== undefined)
      .map((name) => [name, response.headers[name]])
  );
  // The boundary is written as `<boundary>` in the Content-Type and in the body bytes.
  let bodyBytes = response.bytes;
  const boundary = contentType.match(MULTIPART_BOUNDARY)?.[1];
  if (boundary) {
    headers['content-type'] = contentType.replace(boundary, '<boundary>');
    bodyBytes = Buffer.from(
      bodyBytes.toString('latin1').split(boundary).join('<boundary>'),
      'latin1'
    );
  }
  const decoded = decodeBody(contentType, bodyBytes);
  const normalize = createNormalizer(context.knownIds);
  const record = {
    id: goldenCase.id,
    profile: goldenCase.profile,
    route: goldenCase.route,
    ...(goldenCase.knownBroken ? { knownBroken: { reason: goldenCase.knownBroken } } : {}),
    ...(goldenCase.note ? { note: goldenCase.note } : {}),
    ...(goldenCase.intended ? { intended: goldenCase.intended } : {}),
    ...(goldenCase.dependsOn ? { dependsOn: goldenCase.dependsOn } : {}),
    ...(goldenCase.bindings ? { bindings: goldenCase.bindings } : {}),
    request: {
      method: recordedRequest.method,
      path: recordedRequest.path,
      ...(recordedRequest.headers && Object.keys(recordedRequest.headers).length > 0
        ? { headers: recordedRequest.headers }
        : {}),
      ...(recordedRequest.body !== undefined ? { body: recordedRequest.body } : {}),
      ...(recordedRequest.bodyText !== undefined ? { bodyText: recordedRequest.bodyText } : {}),
    },
    response: { status: response.status, headers, ...decoded },
    coreCalls: core.calls.slice(firstCall).sort(callOrder),
  };
  return {
    record: normalize(record),
    // The request as sent, normalized like the record (proofs as `<proof>`).
    sentRequest: normalize(request),
    unexpected: core.unexpected.slice(firstUnexpected),
  };
}

// The fields an `intended.response` may replace, and the fields `intended.rules` may name.
const INTENDED_BODY_FIELDS = ['body', 'bodyText', 'bodyBase64'];

/**
 * The response the plugin must give for a fixture: the recorded `response` with exactly the
 * fields in `intended.response` replaced (README, "Intended differences"). A header set to null
 * is absent; a body field replaces the whole recorded body, and `noBody: true` removes it.
 * Fields in `intended.rules` keep their recorded value here and are checked by their rule.
 */
export function pluginResponse(fixture) {
  const { response, intended } = fixture;
  if (!intended?.response) return response;
  const { status, headers = {}, noBody, ...body } = intended.response;
  const result = {
    ...response,
    ...(status !== undefined ? { status } : {}),
    headers: { ...response.headers },
  };
  for (const [name, value] of Object.entries(headers)) {
    if (value === null) delete result.headers[name];
    else result.headers[name] = value;
  }
  if (noBody || Object.keys(body).length > 0) {
    for (const field of INTENDED_BODY_FIELDS) delete result[field];
  }
  return { ...result, ...body };
}

/** Problems with a fixture's `intended` field: unknown keys, or a rule for a replaced field. */
export function intendedProblems(fixture) {
  const { intended } = fixture;
  if (!intended) return [];
  const problems = [];
  const known = (object, keys, where) => {
    for (const key of Object.keys(object ?? {})) {
      if (!keys.includes(key)) problems.push(`${where}.${key} is not part of the format`);
    }
  };
  known(intended, ['reason', 'response', 'rules'], 'intended');
  if (typeof intended.reason !== 'string' || !intended.reason) {
    problems.push('intended.reason is missing');
  }
  if (!intended.response && !intended.rules) problems.push('intended changes nothing');
  known(intended.response, ['status', 'headers', 'noBody', ...INTENDED_BODY_FIELDS], 'response');
  const bodies = INTENDED_BODY_FIELDS.filter((field) => field in (intended.response ?? {}));
  if (bodies.length + (intended.response?.noBody ? 1 : 0) > 1) {
    problems.push('intended.response replaces the body more than once');
  }
  for (const name of Object.keys(intended.response?.headers ?? {})) {
    if (name !== name.toLowerCase()) problems.push(`header ${name} is not lowercase`);
  }
  for (const field of Object.keys(intended.rules ?? {})) {
    const replaced =
      field === 'status'
        ? intended.response?.status !== undefined
        : field === 'body'
          ? bodies.length > 0 || Boolean(intended.response?.noBody)
          : field.startsWith('headers.')
            ? field.slice('headers.'.length) in (intended.response?.headers ?? {})
            : null;
    if (replaced === null) problems.push(`rules.${field} names no response field`);
    if (replaced) problems.push(`rules.${field} also has an exact intended value`);
  }
  return problems;
}

export const goldenFilePath = (caseId) => path.join(GOLDEN_DIR, `${caseId}.json`);

export const readGoldenFixture = (caseId) => {
  const file = goldenFilePath(caseId);
  return fs.existsSync(file) ? JSON.parse(fs.readFileSync(file, 'utf8')) : null;
};

// Written as Prettier formats JSON, so the commit hook never rewrites a recorded fixture.
export const writeGoldenFixture = async (caseId, record) => {
  const file = goldenFilePath(caseId);
  const prettier = await import('prettier');
  const options = (await prettier.resolveConfig(file)) || {};
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(
    file,
    await prettier.format(JSON.stringify(record), { ...options, parser: 'json' })
  );
};

export const goldenIndex = (cases) => ({
  description:
    'Every golden case. Each case replays on its own fresh adapter, after the cases in its dependsOn run on that adapter in the order listed (their answers are not compared, and their own dependsOn is not run: the list is complete), so a case may reuse their answers through its bindings (a play-session ID, a resource URL) or their state (display preferences). knownBroken marks a recorded answer that is wrong; intended marks a case whose fixture lists the answer the plugin gives instead, field by field. See README.md.',
  cases: cases.map(({ id, profile, route, knownBroken, intended, dependsOn }) => ({
    id,
    profile,
    route,
    ...(knownBroken ? { knownBroken: true } : {}),
    ...(intended ? { intended: true } : {}),
    ...(dependsOn ? { dependsOn } : {}),
  })),
});
