import assert from 'node:assert/strict';
import { mkdir, mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { spawn, spawnSync } from 'node:child_process';
import { generateKeyPairSync, sign } from 'node:crypto';
import { createServer } from 'node:http';

import {
	bulkCreateCatalogEntities,
	bulkCreateSceneMarkers,
	bulkDeleteCatalogEntities,
	bulkDeleteSceneMarkers,
	bulkUpdateCatalogEntities,
	bulkUpdateCatalogImages,
	bulkUpdateSceneMarkers,
	applyAssistedPreview,
	cancelOperationalJob,
	clearCatalogEntityMetadataOverride,
	createCatalogEntity,
	createCatalogGallery,
	createAutoTagPreview,
	createClient,
	createFilenamePreview,
	createLibrary,
	createLibrarySourceInLibrary,
	createMetadataProvider,
	discoverDedupeCandidates,
	exportImageGalleryCatalog,
	deleteLibrarySourceInLibrary,
	getCatalogEntityMetadata,
	getCatalogEntity,
	getAssistedPreview,
	getComponentHealth,
	getDedupeCandidate,
	getGeneratedAsset,
	getCatalogArtwork,
	getCatalogGallery,
	getCatalogStatistics,
	getLibrarySourceInLibrary,
	getLibraryScan,
	getOperationalJob,
	getSystemInfo,
	importImageGalleryCatalog,
	generateCatalogArtwork,
	listCatalogEntities,
	listCatalogImages,
	listAuthorizationAuditEvents,
	listCanonicalScenes,
	listLibraries,
	listLibraryFiles,
	listLibraryScans,
	listLibrarySourcesByLibrary,
	listMetadataProviderEvents,
	listMetadataProviders,
	listMediaCapabilities,
	listOperationalJobEvents,
	listOperationalJobs,
	listDedupeCandidates,
	listDedupeDecisionEvents,
	listGeneratedAssets,
	listSceneCatalogEntities,
	parseCanonicalSceneFixture,
	runMetadataProvider,
	reviewDedupeCandidate,
	resolvePlaybackPlan,
	searchCatalog,
	resetCatalogArtwork,
	setCatalogEntityMetadataOverride,
	startLibraryScan,
	startClipGeneration,
	startThumbnailGeneration,
	startSyntheticMediaJob,
	updateLibrarySourceInLibrary,
	updateMetadataProviderPolicy,
	updateCanonicalScene,
} from '../dist/index.js';

const scriptDirectory = dirname(fileURLToPath(import.meta.url));
const repositoryRoot = resolve(scriptDirectory, '../../..');
const workingDirectory = await mkdtemp(join(tmpdir(), 'velvet-sdk-e2e-'));
const port = 32000 + Math.floor(Math.random() * 20000);
const baseUrl = `http://127.0.0.1:${port}`;
const serverBinary = join(workingDirectory, 'velvet-server');
const { privateKey: oidcPrivateKey, publicKey: oidcPublicKey } = generateKeyPairSync('rsa', {
	modulusLength: 2048,
});
const oidcPublicJwk = oidcPublicKey.export({ format: 'jwk' });
Object.assign(oidcPublicJwk, { kid: 'sdk-e2e', alg: 'RS256', use: 'sig' });
let oidcIssuerUrl = '';
const oidcServer = createServer((request, response) => {
	response.setHeader('Content-Type', 'application/json');
	if (request.url === '/.well-known/openid-configuration') {
		response.end(
			JSON.stringify({
				issuer: oidcIssuerUrl,
				jwks_uri: `${oidcIssuerUrl}/keys`,
				authorization_endpoint: `${oidcIssuerUrl}/authorize`,
				token_endpoint: `${oidcIssuerUrl}/token`,
				id_token_signing_alg_values_supported: ['RS256'],
			})
		);
		return;
	}
	if (request.url === '/keys') {
		response.end(JSON.stringify({ keys: [oidcPublicJwk] }));
		return;
	}
	response.statusCode = 404;
	response.end('{}');
});
await new Promise((resolveListening, rejectListening) => {
	oidcServer.once('error', rejectListening);
	oidcServer.listen(0, '127.0.0.1', resolveListening);
});
const oidcAddress = oidcServer.address();
if (!oidcAddress || typeof oidcAddress === 'string') throw new Error('Could not bind test OIDC issuer');
oidcIssuerUrl = `http://127.0.0.1:${oidcAddress.port}`;
const adminToken = signedAdminToken(oidcPrivateKey, oidcIssuerUrl, 'velvet-sdk-e2e');
const canonicalFixture = parseCanonicalSceneFixture(
	JSON.parse(await readFile(join(repositoryRoot, 'api/fixtures/canonical-scene.json'), 'utf8'))
);
const assistedPreview = JSON.parse(
	await readFile(join(repositoryRoot, 'api/fixtures/assisted-preview.json'), 'utf8')
);
assert.equal(canonicalFixture.title, 'Canonical Fixture Scene');
assert.throws(
	() =>
		parseCanonicalSceneFixture({
			...canonicalFixture,
			artworkState: 'invented',
		}),
	/violates the public contract/
);
const invalidRenderingFixture = structuredClone(canonicalFixture);
invalidRenderingFixture.editions[0].presentations[0].rendering.leftLens.coefficients = [1001];
assert.throws(
	() => parseCanonicalSceneFixture(invalidRenderingFixture),
	/violates the public contract/
);
const relationalLibraryId = '00000000-0000-4000-8000-000000000100';
const relationalSceneId = '00000000-0000-4000-8000-000000000200';
const relationalMarkerId = '00000000-0000-4000-8000-000000000300';
const deletedEntityId = '00000000-0000-4000-8000-000000000999';
const metadataProviderId = '00000000-0000-4000-8000-000000000400';
const dedupeCandidateId = '00000000-0000-4000-8000-000000000500';
const operationalJobId = '00000000-0000-4000-8000-000000000600';
const hierarchyEntityId = (depth) =>
	`00000000-0000-4000-8000-${String(101 + depth).padStart(12, '0')}`;
const hierarchyEntity = (depth) => ({
	id: hierarchyEntityId(depth),
	libraryId: relationalLibraryId,
	kind: 'tag',
	name: `SDK Tag ${depth}`,
	description: '',
	parentId: depth === 0 ? null : hierarchyEntityId(depth - 1),
	createdAt: '2026-08-10T00:00:00Z',
	updatedAt: '2026-08-10T00:00:00Z',
});
const sdkMarker = {
	id: relationalMarkerId,
	sceneId: relationalSceneId,
	title: 'SDK marker',
	startMs: 100,
	endMs: null,
	tags: [hierarchyEntity(0)],
	createdAt: '2026-08-10T00:00:00Z',
	updatedAt: '2026-08-10T00:00:00Z',
};
const metadataProvider = {
	id: metadataProviderId,
	libraryId: relationalLibraryId,
	key: 'sdk-provider',
	name: 'SDK provider',
	version: '1.0.0',
	endpoint: 'https://metadata.invalid/v1/claims',
	allowedFields: ['name'],
	enabled: true,
	outboundEnabled: false,
	includeDrafts: false,
	includeFingerprints: false,
	secretConfigured: true,
	timeoutMs: 5000,
	maxRetries: 0,
	maxResultBytes: 65536,
	createdAt: '2026-08-10T00:00:00Z',
	updatedAt: '2026-08-10T00:00:00Z',
};
const metadataResolution = {
	entityId: hierarchyEntityId(0),
	field: 'name',
	source: 'provider_claim',
	providerKey: 'sdk-provider',
	providerVersion: '1.0.0',
	claimId: '00000000-0000-4000-8000-000000000401',
	overrideId: null,
	value: 'Provider name',
	confidence: 0.9,
	authority: 10,
	candidateCount: 1,
	observedAt: '2026-08-10T00:00:00Z',
	reason: 'Selected the highest-authority provider claim.',
};
const dedupeCandidate = {
	id: dedupeCandidateId,
	libraryId: relationalLibraryId,
	leftSceneId: relationalSceneId,
	rightSceneId: '00000000-0000-4000-8000-000000000201',
	suggestedRelationship: 'alternate_encode',
	score: 0.88,
	evidenceRevision: 1,
	reviewStatus: 'pending',
	reviewedRevision: 0,
	createdAt: '2026-08-10T00:00:00Z',
	updatedAt: '2026-08-10T00:00:00Z',
	evidence: [{ id: '00000000-0000-4000-8000-000000000501', kind: 'perceptual_video',
		algorithm: 'sdk-phash', algorithmVersion: '1', score: 0.9, observations: { distance: 3 },
		observedAt: '2026-08-10T00:00:00Z', createdAt: '2026-08-10T00:00:00Z' }],
};
const dedupeDecision = { id: '00000000-0000-4000-8000-000000000502', candidateId: dedupeCandidateId,
	decision: 'keep_separate', classification: 'edition', actor: 'sdk', reason: 'Alternate cut',
	evidenceRevision: 1, createdAt: '2026-08-10T00:00:00Z' };
const operationalJob = {
	id: operationalJobId, libraryId: relationalLibraryId, type: 'synthetic_media',
	idempotencyKey: 'sdk-job-1', parentJobId: '', status: 'succeeded',
	progress: { current: 2, total: 2, unit: 'steps' }, attempt: 1, maxAttempts: 3,
	cancellationRequestedAt: null, result: { synthetic: true }, error: { code: '', message: '' },
	startedAt: '2026-08-10T00:00:00Z', completedAt: '2026-08-10T00:00:01Z',
	createdAt: '2026-08-10T00:00:00Z', updatedAt: '2026-08-10T00:00:01Z',
	subtasks: [{ id: '00000000-0000-4000-8000-000000000601', key: 'analyze', label: 'Analyze',
		status: 'succeeded', progress: { current: 1, total: 1, unit: '' }, error: { code: '', message: '' },
		createdAt: '2026-08-10T00:00:00Z', updatedAt: '2026-08-10T00:00:01Z' }],
};
const operationalJobEvent = { id: '00000000-0000-4000-8000-000000000602', jobId: operationalJobId,
	sequence: 4, type: 'succeeded', status: 'succeeded', progress: operationalJob.progress,
	detail: { steps: 2 }, createdAt: '2026-08-10T00:00:01Z' };
const relationalRequests = [];
const relationalClient = createClient({
	baseUrl: 'http://sdk-contract.invalid',
	fetch: async (request) => {
		relationalRequests.push({ method: request.method, url: request.url });
		const url = new URL(request.url);
		if (url.pathname.endsWith('/assisted/filename-previews')) {
			return Response.json(assistedPreview, { status: 201 });
		}
		if (url.pathname.endsWith('/assisted/auto-tag-previews')) {
			return Response.json({ ...assistedPreview, type: 'auto_tag' }, { status: 201 });
		}
		if (url.pathname.endsWith(`/assisted/previews/${assistedPreview.id}/apply`)) {
			return Response.json({ ...operationalJob, type: 'assisted_apply', result: {
				previewId: assistedPreview.id, physicalChanges: 0, outboundSubmissions: 0,
			} }, { status: 202 });
		}
		if (url.pathname.endsWith(`/assisted/previews/${assistedPreview.id}`)) {
			return Response.json(assistedPreview);
		}
		if (url.pathname.endsWith('/jobs/synthetic-media')) return Response.json(operationalJob, { status: 202 });
		if (url.pathname.endsWith(`/jobs/${operationalJobId}/events`)) {
			return Response.json({ items: [operationalJobEvent], nextAfter: 4, hasMore: false });
		}
		if (url.pathname.endsWith(`/jobs/${operationalJobId}`)) return Response.json(operationalJob);
		if (url.pathname.endsWith('/jobs')) return Response.json({ items: [operationalJob], nextCursor: null });
		if (url.pathname.endsWith('/dedupe/discover')) {
			return Response.json({ libraryId: relationalLibraryId, sceneCount: 2, candidateCount: 1,
				evidenceCount: 1, truncated: false, completedAt: '2026-08-10T00:00:00Z' });
		}
		if (url.pathname.endsWith(`/dedupe/candidates/${dedupeCandidateId}/review`)) {
			return Response.json({ candidate: { ...dedupeCandidate, reviewStatus: 'keep_separate',
				classification: 'edition', reviewedRevision: 1 }, decision: dedupeDecision });
		}
		if (url.pathname.endsWith(`/dedupe/candidates/${dedupeCandidateId}/decisions`)) {
			return Response.json({ items: [dedupeDecision] });
		}
		if (url.pathname.endsWith(`/dedupe/candidates/${dedupeCandidateId}`)) return Response.json(dedupeCandidate);
		if (url.pathname.endsWith('/dedupe/candidates')) return Response.json({ items: [dedupeCandidate], nextCursor: null });
		if (url.pathname.endsWith('/metadata/providers')) {
			if (request.method === 'POST') return Response.json(metadataProvider, { status: 201 });
			return Response.json({ items: [metadataProvider] });
		}
		if (url.pathname.endsWith(`/metadata/providers/${metadataProviderId}/policy`)) {
			return Response.json({ ...metadataProvider, outboundEnabled: true });
		}
		if (url.pathname.endsWith(`/metadata/providers/${metadataProviderId}/events`)) {
			return Response.json({ items: [{ id: '00000000-0000-4000-8000-000000000402', providerId: metadataProviderId,
				libraryId: relationalLibraryId, action: 'policy_updated', actor: 'sdk', entityId: null,
				detail: { outboundEnabled: true }, occurredAt: '2026-08-10T00:00:00Z' }] });
		}
		if (url.pathname.endsWith(`/metadata/providers/${metadataProviderId}/runs`)) {
			return Response.json({ ...operationalJob, type: 'metadata_provider',
				idempotencyKey: 'metadata-provider-sdk-1' }, { status: 202 });
		}
		if (url.pathname.endsWith('/metadata/override/name')) {
			return Response.json(request.method === 'PUT' ? { ...metadataResolution, source: 'user_override',
				overrideId: '00000000-0000-4000-8000-000000000403', claimId: null, value: 'Operator name',
				reason: 'Using the active user override.' } : metadataResolution);
		}
		if (url.pathname.endsWith('/metadata')) {
			return Response.json({ claims: [{ id: metadataResolution.claimId, field: 'name', value: 'Provider name',
				provider: 'sdk-provider', providerVersion: '1.0.0', evidence: { source: 'sdk' }, confidence: 0.9,
				authority: 10, observedAt: '2026-08-10T00:00:00Z' }], resolution: metadataResolution,
				overrideHistory: [] });
		}
		if (url.pathname.endsWith(`/entities/${deletedEntityId}`)) {
			return Response.json(
				{ error: { code: 'catalog_entity_not_found', message: 'Deleted', requestId: 'sdk' } },
				{ status: 404 }
			);
		}
		if (url.pathname.endsWith('/entities/bulk')) {
			if (request.method === 'DELETE') return new Response(null, { status: 204 });
			return Response.json({ items: [hierarchyEntity(0)] }, { status: request.method === 'POST' ? 201 : 200 });
		}
		if (url.pathname.endsWith('/markers/bulk')) {
			if (request.method === 'DELETE') return new Response(null, { status: 204 });
			return Response.json({ items: [sdkMarker] }, { status: request.method === 'POST' ? 201 : 200 });
		}
		if (url.pathname.includes('/relationships/')) return Response.json({ items: [hierarchyEntity(0)] });
		if (request.method === 'POST') return Response.json(hierarchyEntity(0), { status: 201 });
		if (url.searchParams.has('kind')) {
			return Response.json({ items: [hierarchyEntity(0)], nextCursor: null });
		}
		const entityId = url.pathname.split('/').at(-1);
		const depth = Number(entityId.slice(-12)) - 101;
		return Response.json({
			entity: hierarchyEntity(depth),
			parent: depth === 0 ? null : hierarchyEntity(depth - 1),
			children: depth === 31 ? [] : [hierarchyEntity(depth + 1)],
			scenes: [{ id: relationalSceneId, title: 'SDK related scene' }],
			markers: [sdkMarker],
			childCount: depth === 31 ? 0 : 1,
			sceneCount: 1,
			markerCount: 1,
			externalAliasCount: 0,
			metadataClaimCount: 0,
			externalAliases: [],
			metadataClaims: [],
		});
	},
});
const sdkTag = await createCatalogEntity({
	client: relationalClient,
	path: { libraryId: relationalLibraryId },
	body: { kind: 'tag', name: 'SDK Tag' },
	throwOnError: true,
});
assert.equal(sdkTag.data?.kind, 'tag');
const sdkProvider = await createMetadataProvider({ client: relationalClient,
	path: { libraryId: relationalLibraryId }, body: { key: 'sdk-provider', name: 'SDK provider', version: '1.0.0',
		endpoint: 'https://metadata.invalid/v1/claims', secretReference: 'VELVET_METADATA_SDK',
		allowedFields: ['name'], timeoutMs: 5000, maxRetries: 0, maxResultBytes: 65536 }, throwOnError: true });
assert.equal(sdkProvider.data?.outboundEnabled, false);
assert.equal('secretReference' in sdkProvider.data, false, 'generated provider responses must redact secret references');
await listMetadataProviders({ client: relationalClient, path: { libraryId: relationalLibraryId }, throwOnError: true });
const enabledProvider = await updateMetadataProviderPolicy({ client: relationalClient,
	path: { libraryId: relationalLibraryId, providerId: metadataProviderId },
	body: { outboundEnabled: true, includeDrafts: false, includeFingerprints: false }, throwOnError: true });
assert.equal(enabledProvider.data?.outboundEnabled, true);
const comparison = await getCatalogEntityMetadata({ client: relationalClient,
	path: { libraryId: relationalLibraryId, entityId: hierarchyEntityId(0) }, query: { field: 'name' }, throwOnError: true });
assert.equal(comparison.data?.resolution.reason, 'Selected the highest-authority provider claim.');
const overridden = await setCatalogEntityMetadataOverride({ client: relationalClient,
	path: { libraryId: relationalLibraryId, entityId: hierarchyEntityId(0), field: 'name' },
	body: { value: 'Operator name' }, throwOnError: true });
assert.equal(overridden.data?.source, 'user_override');
await clearCatalogEntityMetadataOverride({ client: relationalClient,
	path: { libraryId: relationalLibraryId, entityId: hierarchyEntityId(0), field: 'name' }, throwOnError: true });
await runMetadataProvider({ client: relationalClient,
	path: { libraryId: relationalLibraryId, providerId: metadataProviderId },
	body: { entityId: hierarchyEntityId(0), idempotencyKey: 'metadata-provider-sdk-1' }, throwOnError: true });
await listMetadataProviderEvents({ client: relationalClient,
	path: { libraryId: relationalLibraryId, providerId: metadataProviderId }, throwOnError: true });
const discoveredDedupe = await discoverDedupeCandidates({ client: relationalClient,
	path: { libraryId: relationalLibraryId }, throwOnError: true });
assert.equal(discoveredDedupe.data?.candidateCount, 1);
const dedupeList = await listDedupeCandidates({ client: relationalClient,
	path: { libraryId: relationalLibraryId }, query: { status: 'pending', limit: 20 }, throwOnError: true });
assert.equal(dedupeList.data?.items[0]?.evidence[0]?.kind, 'perceptual_video');
await getDedupeCandidate({ client: relationalClient,
	path: { libraryId: relationalLibraryId, candidateId: dedupeCandidateId }, throwOnError: true });
const reviewedDedupe = await reviewDedupeCandidate({ client: relationalClient,
	path: { libraryId: relationalLibraryId, candidateId: dedupeCandidateId },
	body: { decision: 'keep_separate', classification: 'edition', evidenceRevision: 1,
		expectedReviewedRevision: 0, reason: 'Alternate cut' }, throwOnError: true });
assert.equal(reviewedDedupe.data?.decision.evidenceRevision, 1);
await listDedupeDecisionEvents({ client: relationalClient,
	path: { libraryId: relationalLibraryId, candidateId: dedupeCandidateId }, throwOnError: true });
const filenamePreview = await createFilenamePreview({ client: relationalClient,
	path: { libraryId: relationalLibraryId }, body: { sceneIds: [relationalSceneId] }, throwOnError: true });
assert.equal(filenamePreview.data?.consequences.physicalChanges, 0);
const autoTagPreview = await createAutoTagPreview({ client: relationalClient,
	path: { libraryId: relationalLibraryId }, body: { sceneIds: [relationalSceneId], targetKinds: ['tag'],
		includeAncestors: true, dryRun: true }, throwOnError: true });
assert.equal(autoTagPreview.data?.type, 'auto_tag');
await getAssistedPreview({ client: relationalClient,
	path: { libraryId: relationalLibraryId, previewId: assistedPreview.id }, throwOnError: true });
const assistedApply = await applyAssistedPreview({ client: relationalClient,
	path: { libraryId: relationalLibraryId, previewId: assistedPreview.id },
	body: { idempotencyKey: 'sdk-assisted-apply-1' }, throwOnError: true });
assert.equal(assistedApply.data?.type, 'assisted_apply');
const startedOperationalJob = await startSyntheticMediaJob({ client: relationalClient,
	path: { libraryId: relationalLibraryId }, body: { idempotencyKey: 'sdk-job-1' }, throwOnError: true });
assert.equal(startedOperationalJob.data?.id, operationalJobId);
const polledOperationalJob = await getOperationalJob({ client: relationalClient,
	path: { libraryId: relationalLibraryId, jobId: operationalJobId }, throwOnError: true });
const reconnectedOperationalEvents = await listOperationalJobEvents({ client: relationalClient,
	path: { libraryId: relationalLibraryId, jobId: operationalJobId }, query: { after: 3, limit: 50 }, throwOnError: true });
assert.equal(polledOperationalJob.data?.status, reconnectedOperationalEvents.data?.items[0]?.status);
assert.deepEqual(polledOperationalJob.data?.result, { synthetic: true });
await listOperationalJobs({ client: relationalClient, path: { libraryId: relationalLibraryId },
	query: { type: 'synthetic_media', limit: 20 }, throwOnError: true });
await cancelOperationalJob({ client: relationalClient,
	path: { libraryId: relationalLibraryId, jobId: operationalJobId }, throwOnError: true });
await bulkCreateCatalogEntities({ client: relationalClient, path: { libraryId: relationalLibraryId },
	body: { items: [{ kind: 'tag', name: 'SDK bulk tag' }] }, throwOnError: true });
await bulkUpdateCatalogEntities({ client: relationalClient, path: { libraryId: relationalLibraryId },
	body: { items: [{ id: hierarchyEntityId(0), name: 'Updated SDK tag' }] }, throwOnError: true });
await bulkDeleteCatalogEntities({ client: relationalClient, path: { libraryId: relationalLibraryId },
	body: { ids: [hierarchyEntityId(0)] }, throwOnError: true });
await listCatalogEntities({ client: relationalClient, path: { libraryId: relationalLibraryId },
	query: { kind: 'tag', limit: 50 }, throwOnError: true });
await listSceneCatalogEntities({ client: relationalClient,
	path: { sceneId: relationalSceneId, kind: 'tag' }, throwOnError: true });
await listSceneCatalogEntities({ client: relationalClient,
	path: { sceneId: relationalSceneId, kind: 'group' }, throwOnError: true });
for (let depth = 0; depth < 32; depth += 1) {
	const graph = await getCatalogEntity({ client: relationalClient,
		path: { libraryId: relationalLibraryId, entityId: hierarchyEntityId(depth) }, throwOnError: true });
	assert.equal(graph.data?.parent?.id ?? null, depth === 0 ? null : hierarchyEntityId(depth - 1));
}
const deletedGraph = await getCatalogEntity({ client: relationalClient,
	path: { libraryId: relationalLibraryId, entityId: deletedEntityId } });
assert.equal(deletedGraph.response.status, 404);
await bulkCreateSceneMarkers({ client: relationalClient, path: { sceneId: relationalSceneId },
	body: { items: [{ title: 'SDK marker', startMs: 100, tagIds: [] }] }, throwOnError: true });
await bulkUpdateSceneMarkers({ client: relationalClient, path: { sceneId: relationalSceneId },
	body: { items: [{ id: relationalMarkerId, title: 'Updated SDK marker' }] }, throwOnError: true });
await bulkDeleteSceneMarkers({ client: relationalClient, path: { sceneId: relationalSceneId },
	body: { ids: [relationalMarkerId] }, throwOnError: true });
assert.equal(relationalRequests.length, 65,
	'generated SDK should traverse assisted curation, metadata, dedupe, jobs, deep, and bulk relationships');
assert.throws(
	() => parseCanonicalSceneFixture({ ...canonicalFixture, title: '' }),
	/violates the public contract/
);
assert.throws(
	() =>
		parseCanonicalSceneFixture({
			...canonicalFixture,
			createdAt: 'not-a-date',
		}),
	/violates the public contract/
);
const uppercaseHashFixture = structuredClone(canonicalFixture);
uppercaseHashFixture.editions[0].presentations[0].renditions[0].blob.sha256 = 'A'.repeat(64);
assert.throws(
	() => parseCanonicalSceneFixture(uppercaseHashFixture),
	/violates the public contract/
);
const build = spawnSync('go', ['build', '-o', serverBinary, './cmd/velvet-server'], {
	cwd: repositoryRoot,
	encoding: 'utf8',
});
if (build.status !== 0) {
	await rm(workingDirectory, { recursive: true, force: true });
	throw new Error(`Could not build Velvet Server for SDK test:\n${build.stdout}${build.stderr}`);
}

// Core is Postgres only: the server gets a throwaway database on the
// test PostgreSQL (`make sdk-check` starts one) and it is dropped afterwards.
const createdDatabase = spawnSync('go', ['run', './internal/testsupport/pgtest/pgtestdb', 'create', 'velvet_sdk_e2e_'], {
	cwd: repositoryRoot,
	encoding: 'utf8',
});
if (createdDatabase.status !== 0) {
	await rm(workingDirectory, { recursive: true, force: true });
	throw new Error(`Could not create the SDK test database:\n${createdDatabase.stderr}`);
}
const database = JSON.parse(createdDatabase.stdout);

const server = spawn(serverBinary, [], {
	cwd: repositoryRoot,
	env: {
		...process.env,
		VELVET_HTTP_ADDR: `127.0.0.1:${port}`,
		VELVET_DATABASE_DRIVER: 'postgres',
		VELVET_DATABASE_DSN: database.dsn,
		VELVET_GENERATED_ASSET_DIR: join(workingDirectory, 'generated-assets'),
		VELVET_OIDC_ISSUER: oidcIssuerUrl,
		VELVET_OIDC_CLIENT_ID: 'velvet-sdk-e2e',
	},
	stdio: ['ignore', 'pipe', 'pipe'],
});

let serverOutput = '';
server.stdout.on('data', (chunk) => (serverOutput += chunk));
server.stderr.on('data', (chunk) => (serverOutput += chunk));

try {
	await waitUntilReady(baseUrl);
	const client = createClient({
		baseUrl,
		headers: { Authorization: `Bearer ${adminToken}` },
	});
	const systemInfo = await getSystemInfo({ client, throwOnError: true });
	assert.deepEqual(systemInfo.data?.authentication.roles, ['user', 'admin']);
	assert.equal(systemInfo.data?.mediaInspection.provider, 'ffprobe');
	assert.equal(systemInfo.data?.mediaInspection.maxConcurrency, 2);
	assert.equal(systemInfo.data?.mediaInspection.hardwareAccelerationRequired, false);
	const componentHealth = await getComponentHealth({ client, throwOnError: true });
	assert.equal(componentHealth.data?.status, 'ready');
	assert.equal(
		componentHealth.data?.components.find((component) => component.name === 'stash_adapter')?.status,
		'disabled'
	);
	const createdLibrary = await createLibrary({
		client,
		throwOnError: true,
		body: { name: 'SDK Test Collection' },
	});
	assert.ok(createdLibrary.data?.id, 'generated SDK should return the created library');
	const authorizationAudit = await listAuthorizationAuditEvents({
		client,
		throwOnError: true,
		query: { limit: 20 },
	});
	assert.ok(
		authorizationAudit.data?.items.some(
			(event) =>
				event.action === 'POST /api/v1/libraries' &&
				event.outcome === 'succeeded' &&
				event.actorSubjectDigest.length === 64
		),
		'generated SDK should expose the redacted administrative audit event'
	);
	const mediaDirectory = join(workingDirectory, 'media');
	await mkdir(mediaDirectory);
	const mediaPath = join(mediaDirectory, 'sdk-test.mp4');
	const mediaBuild = spawnSync(
		process.env.VELVET_FFMPEG_PATH ?? 'ffmpeg',
		[
			'-nostdin',
			'-v',
			'error',
			'-f',
			'lavfi',
			'-i',
			'testsrc=size=128x72:rate=1',
			'-t',
			'1',
			'-c:v',
			'mpeg4',
			'-y',
			mediaPath,
		],
		{ encoding: 'utf8' }
	);
	assert.equal(
		mediaBuild.status,
		0,
		`failed to create SDK test media: ${mediaBuild.error?.message ?? mediaBuild.stderr}`
	);
	const imagePath = join(mediaDirectory, 'zz-sdk-image.jpg');
	const imageBuild = spawnSync(
		process.env.VELVET_FFMPEG_PATH ?? 'ffmpeg',
		[
			'-nostdin',
			'-v',
			'error',
			'-f',
			'lavfi',
			'-i',
			'testsrc=size=96x64:rate=1',
			'-frames:v',
			'1',
			'-y',
			imagePath,
		],
		{ encoding: 'utf8' }
	);
	assert.equal(
		imageBuild.status,
		0,
		`failed to create SDK test image: ${imageBuild.error?.message ?? imageBuild.stderr}`
	);

	const created = await createLibrarySourceInLibrary({
		client,
		throwOnError: true,
		path: { libraryId: createdLibrary.data.id },
		body: {
			name: 'SDK Test Source',
			kind: 'filesystem',
			locator: mediaDirectory,
			enabled: true,
		},
	});
	assert.ok(created.data?.id, 'generated SDK should return the created source');
	assert.equal(created.data.libraryId, createdLibrary.data.id);

	const libraries = await listLibraries({ client, throwOnError: true });
	assert.ok(libraries.data?.items.some((library) => library.id === createdLibrary.data.id));

	const listed = await listLibrarySourcesByLibrary({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	assert.equal(listed.data?.items.length, 1);
	assert.equal(listed.data?.items[0]?.id, created.data.id);
	assert.equal(listed.data?.nextCursor, null);

	const fetched = await getLibrarySourceInLibrary({
		client,
		path: { libraryId: createdLibrary.data.id, sourceId: created.data.id },
		throwOnError: true,
	});
	assert.equal(fetched.data?.name, 'SDK Test Source');

	const updated = await updateLibrarySourceInLibrary({
		client,
		path: { libraryId: createdLibrary.data.id, sourceId: created.data.id },
		body: { name: 'SDK Disabled Source', enabled: false },
		throwOnError: true,
	});
	assert.equal(updated.data?.id, created.data.id);
	assert.equal(updated.data?.enabled, false);

	await updateLibrarySourceInLibrary({
		client,
		path: { libraryId: createdLibrary.data.id, sourceId: created.data.id },
		body: { enabled: true },
		throwOnError: true,
	});
	const startedScan = await startLibraryScan({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	assert.ok(startedScan.data?.id, 'generated SDK should start a durable scan job');
	const completedScan = await waitForScan(client, createdLibrary.data.id, startedScan.data.id);
	assert.equal(completedScan.status, 'completed');
	assert.equal(completedScan.observedFiles, 2);
	const scanHistory = await listLibraryScans({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	assert.equal(scanHistory.data?.items.length, 1);
	const inventoried = await listLibraryFiles({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	const inventoriedVideo = inventoried.data?.items.find(
		(item) => item.relativePath === 'sdk-test.mp4'
	);
	assert.ok(inventoriedVideo, 'generated SDK should inventory the video fixture');
	assert.equal(inventoriedVideo.available, true);
	assert.ok(
		['pending', 'running', 'completed', 'failed'].includes(
			inventoriedVideo.inspection.status
		)
	);
	assert.equal(inventoriedVideo.inspection.hardwareAccelerationUsed, false);
	const thumbnail = await startThumbnailGeneration({
		client,
		path: { libraryId: createdLibrary.data.id },
		body: {
			blobId: inventoriedVideo.blobId,
			idempotencyKey: 'sdk-thumbnail-1',
			width: 640,
			height: 360,
			timestampMs: 0,
		},
		throwOnError: true,
	});
	assert.equal(thumbnail.data?.asset.type, 'thumbnail');
	const terminalAsset = await waitForGeneratedAsset(client, createdLibrary.data.id, thumbnail.data.asset.id);
	assert.ok(['ready', 'failed'].includes(terminalAsset.status));
	assert.ok(terminalAsset.attempts.length >= 1 && terminalAsset.attempts.length <= 3);
	if (terminalAsset.status === 'failed') {
		assert.equal(terminalAsset.attempts.length, 3, 'retryable generation failure should exhaust its bounded attempts');
	}
	const clip = await startClipGeneration({
		client,
		path: { libraryId: createdLibrary.data.id },
		body: {
			blobId: inventoriedVideo.blobId,
			idempotencyKey: 'sdk-clip-1',
			width: 640,
			height: 360,
			startMs: 0,
			durationMs: 2000,
		},
		throwOnError: true,
	});
	assert.equal(clip.data?.asset.type, 'clip');
	const terminalClip = await waitForGeneratedAsset(client, createdLibrary.data.id, clip.data.asset.id);
	assert.ok(['ready', 'failed'].includes(terminalClip.status));
	const generatedAssets = await listGeneratedAssets({
		client,
		path: { libraryId: createdLibrary.data.id },
		query: { limit: 10 },
		throwOnError: true,
	});
	// The requested thumbnail and clip, plus the automatic pHash that is queued
	// as soon as the video's inspection is stored.
	const generatedTypes = (generatedAssets.data?.items ?? []).map((asset) => asset.type);
	assert.deepEqual(generatedTypes.filter((type) => type !== 'perceptual_fingerprint').sort(), ['clip', 'thumbnail']);
	assert.ok(generatedTypes.filter((type) => type === 'perceptual_fingerprint').length <= 1);
	const mediaCapabilities = await listMediaCapabilities({ client, throwOnError: true });
	assert.ok(mediaCapabilities.data?.items.some((capability) => capability.backend === 'software'));
	const catalogImages = await waitForCatalogImages(client, createdLibrary.data.id);
	assert.equal(catalogImages.items.length, 1);
	assert.equal(catalogImages.items[0].assets.original.status, 'ready');
	const gallery = await createCatalogGallery({
		client,
		path: { libraryId: createdLibrary.data.id },
		body: {
			identityNamespace: 'sdk-e2e',
			identityKey: 'manual-gallery',
			name: 'SDK gallery',
			kind: 'manual',
			originDigest: 'a'.repeat(64),
			coverImageId: catalogImages.items[0].id,
			chapters: [{ index: 0, title: 'Start' }],
			items: [{ imageId: catalogImages.items[0].id, position: 0, chapterIndex: 0 }],
		},
		throwOnError: true,
	});
	assert.equal(gallery.data?.items[0]?.image.id, catalogImages.items[0].id);
	const artworkPath = {
		libraryId: createdLibrary.data.id,
		targetKind: 'gallery',
		targetId: gallery.data.id,
		role: 'cover',
	};
	const missingArtwork = await getCatalogArtwork({ client, path: artworkPath, throwOnError: true });
	assert.equal(missingArtwork.data?.status, 'missing');
	const generatedArtwork = await generateCatalogArtwork({
		client,
		path: artworkPath,
		body: { idempotencyKey: 'sdk-gallery-cover-1' },
		throwOnError: true,
	});
	assert.equal(generatedArtwork.data?.artwork.recipeVersion, 'gallery-cover-v1');
	assert.equal(generatedArtwork.data?.artwork.targetId, gallery.data.id);
	await resetCatalogArtwork({ client, path: artworkPath, throwOnError: true });
	const resetArtwork = await getCatalogArtwork({ client, path: artworkPath, throwOnError: true });
	assert.equal(resetArtwork.data?.status, 'missing');
	await bulkUpdateCatalogImages({
		client,
		path: { libraryId: createdLibrary.data.id },
		body: { items: [{ id: catalogImages.items[0].id, title: 'SDK image' }] },
		throwOnError: true,
	});
	const galleryDetail = await getCatalogGallery({
		client,
		path: { libraryId: createdLibrary.data.id, galleryId: gallery.data.id },
		throwOnError: true,
	});
	assert.equal(galleryDetail.data?.chapters[0]?.title, 'Start');
	const portableCatalog = await exportImageGalleryCatalog({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	assert.equal(portableCatalog.data?.images.length, 1);
	await importImageGalleryCatalog({
		client,
		path: { libraryId: createdLibrary.data.id },
		body: portableCatalog.data,
		throwOnError: true,
	});
	const canonicalScenes = await waitForCanonicalScenes(client, createdLibrary.data.id);
	assert.equal(canonicalScenes.items.length, 1);
	const updatedScene = await updateCanonicalScene({
		client,
		path: { sceneId: canonicalScenes.items[0].id },
		body: { title: 'SDK canonical scene' },
		throwOnError: true,
	});
	assert.equal(updatedScene.data?.title, 'SDK canonical scene');
	const discovery = await searchCatalog({
		client,
		path: { libraryId: createdLibrary.data.id },
		query: { q: 'SDK canonical', kind: ['scene'], limit: 10, sort: 'name', direction: 'asc' },
		throwOnError: true,
	});
	assert.equal(discovery.data?.items[0]?.id, canonicalScenes.items[0].id);
	assert.equal(discovery.data?.counts.scene, 1);
	const catalogStatistics = await getCatalogStatistics({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	assert.equal(catalogStatistics.data?.scenes, 1);
	assert.equal(catalogStatistics.data?.locations, 2);
	const playbackPlan = await resolvePlaybackPlan({
		client,
		path: { sceneId: canonicalScenes.items[0].id },
		body: {
			capabilities: {
				containers: ['mp4'],
				videoCodecs: ['mpeg4'],
				audioCodecs: [],
				maxWidth: 1920,
				maxHeight: 1080,
				maxBitrate: 100_000_000,
				projections: ['rectilinear'],
				stereoLayouts: ['mono'],
				vrViewModes: [],
				preferredSourceIds: [],
				allowRemux: true,
				allowTranscode: true,
			},
		},
		throwOnError: true,
	});
	assert.equal(playbackPlan.data?.sceneId, canonicalScenes.items[0].id);
	assert.equal(playbackPlan.data?.intent, 'direct');
	assert.equal(playbackPlan.data?.presentation.viewMode, 'native');
	assert.equal(playbackPlan.data?.executorPlan.hardwareCapabilityKey, null);

	const repeatedScan = await startLibraryScan({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	const unchangedScan = await waitForScan(client, createdLibrary.data.id, repeatedScan.data.id);
	assert.equal(unchangedScan.hashedFiles, 0);
	assert.equal(unchangedScan.unchangedFiles, 2);

	await rm(mediaPath);
	const missingScan = await startLibraryScan({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	const reconciledScan = await waitForScan(client, createdLibrary.data.id, missingScan.data.id);
	assert.equal(reconciledScan.missingFiles, 1);
	const missingInventory = await listLibraryFiles({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	const missingMedia = missingInventory.data?.items.find((item) => item.relativePath === 'sdk-test.mp4');
	assert.equal(missingMedia?.available, false);
	assert.ok(missingMedia?.missingAt);

	await deleteLibrarySourceInLibrary({
		client,
		path: { libraryId: createdLibrary.data.id, sourceId: created.data.id },
		throwOnError: true,
	});
	const afterDelete = await listLibrarySourcesByLibrary({
		client,
		path: { libraryId: createdLibrary.data.id },
		throwOnError: true,
	});
	assert.equal(afterDelete.data?.items.length, 0);
} catch (error) {
	throw new Error(`${error.message}\nVelvet Server output:\n${serverOutput}`, {
		cause: error,
	});
} finally {
	await stopServer(server);
	await new Promise((resolveClose) => oidcServer.close(resolveClose));
	spawnSync('go', ['run', './internal/testsupport/pgtest/pgtestdb', 'drop', database.name], {
		cwd: repositoryRoot,
		encoding: 'utf8',
	});
	await rm(workingDirectory, { recursive: true, force: true });
}

function signedAdminToken(privateKey, issuer, audience) {
	const encode = (value) => Buffer.from(JSON.stringify(value)).toString('base64url');
	const issuedAt = Math.floor(Date.now() / 1000);
	const unsigned = `${encode({ alg: 'RS256', typ: 'at+jwt', kid: 'sdk-e2e' })}.${encode({
		iss: issuer,
		sub: 'sdk-admin',
		aud: audience,
		iat: issuedAt,
		exp: issuedAt + 300,
		roles: ['admin'],
	})}`;
	return `${unsigned}.${sign('RSA-SHA256', Buffer.from(unsigned), privateKey).toString('base64url')}`;
}

async function waitUntilReady(url) {
	for (let attempt = 0; attempt < 100; attempt += 1) {
		if (server.exitCode !== null) {
			throw new Error(`Velvet Server exited with code ${server.exitCode}`);
		}
		try {
			const response = await fetch(`${url}/readyz`);
			if (response.ok) return;
		} catch {
			// The server is still compiling or binding its listener.
		}
		await new Promise((resolveTimeout) => setTimeout(resolveTimeout, 100));
	}
	throw new Error('Velvet Server did not become ready');
}

async function waitForScan(client, libraryId, scanId) {
	for (let attempt = 0; attempt < 100; attempt += 1) {
		const response = await getLibraryScan({
			client,
			path: { libraryId, scanId },
			throwOnError: true,
		});
		if (response.data.status === 'completed') return response.data;
		if (response.data.status === 'failed' || response.data.status === 'cancelled') {
			throw new Error(`SDK scan reached ${response.data.status}`);
		}
		await new Promise((resolveTimeout) => setTimeout(resolveTimeout, 25));
	}
	throw new Error('SDK scan did not complete');
}

async function waitForCanonicalScenes(client, libraryId) {
	for (let attempt = 0; attempt < 100; attempt += 1) {
		const response = await listCanonicalScenes({
			client,
			path: { libraryId },
			query: { limit: 10 },
			throwOnError: true,
		});
		if (response.data.items.length > 0) return response.data;
		await new Promise((resolveTimeout) => setTimeout(resolveTimeout, 25));
	}
	throw new Error('Canonical scene reconciliation did not complete');
}

async function waitForCatalogImages(client, libraryId) {
	for (let attempt = 0; attempt < 100; attempt += 1) {
		const response = await listCatalogImages({
			client,
			path: { libraryId },
			query: { limit: 10 },
			throwOnError: true,
		});
		if (response.data.items.length > 0) return response.data;
		await new Promise((resolveTimeout) => setTimeout(resolveTimeout, 25));
	}
	throw new Error('Image catalog reconciliation did not complete');
}

async function waitForGeneratedAsset(client, libraryId, assetId) {
	for (let attempt = 0; attempt < 100; attempt += 1) {
		const response = await getGeneratedAsset({
			client,
			path: { libraryId, assetId },
			throwOnError: true,
		});
		if (response.data.status === 'ready' || response.data.status === 'failed') return response.data;
		await new Promise((resolveTimeout) => setTimeout(resolveTimeout, 25));
	}
	throw new Error('Generated asset did not reach a terminal state');
}

async function stopServer(process) {
	if (process.exitCode !== null) return;
	const gracefulExit = waitForExit(process, 5000);
	process.kill('SIGTERM');
	if (await gracefulExit) return;

	const forcedExit = waitForExit(process, 1000);
	process.kill('SIGKILL');
	await forcedExit;
}

async function waitForExit(process, timeoutMilliseconds) {
	return Promise.race([
		new Promise((resolveExit) => process.once('exit', () => resolveExit(true))),
		new Promise((resolveTimeout) => setTimeout(() => resolveTimeout(false), timeoutMilliseconds)),
	]);
}
