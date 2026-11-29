import type { CanonicalScene } from './generated/index.js';

const UUID_PATTERN = /^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
const SHA256_PATTERN = /^[0-9a-f]{64}$/;
const RFC3339_PATTERN = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;
const SOURCE_KINDS = new Set(['filesystem', 'network', 'object_store']);
const ARTWORK_STATES = new Set(['missing', 'pending', 'running', 'ready', 'failed', 'stale']);

export function parseCanonicalSceneFixture(value: unknown): CanonicalScene {
	assertCanonicalScene(value);
	return value;
}

function assertCanonicalScene(value: unknown): asserts value is CanonicalScene {
	assertObject(value, [
		'id',
		'library',
		'title',
		'description',
		'createdAt',
		'updatedAt',
		'editions',
		'externalAliases',
		'artworkState',
		'artworkUrl',
	]);
	assertUUID(value.id);
	assertCatalogLibrary(value.library);
	assertBoundedString(value.title, 1, 500);
	assertBoundedString(value.description, 0, 10_000);
	assertDateTime(value.createdAt);
	assertDateTime(value.updatedAt);
	assertArray(value.editions, assertEdition, 1);
	assertArray(value.externalAliases, assertExternalAlias);
	if (!ARTWORK_STATES.has(String(value.artworkState))) fail('artworkState');
	assertBoundedString(value.artworkUrl, 0, 2048);
	if (value.artworkUrl !== '' && !String(value.artworkUrl).startsWith('/api/v1/libraries/')) {
		fail('artworkUrl');
	}
}

function assertCatalogLibrary(value: unknown): void {
	assertObject(value, ['id', 'name']);
	assertUUID(value.id);
	assertBoundedString(value.name, 1, 120);
}

function assertEdition(value: unknown): void {
	assertObject(value, ['id', 'name', 'position', 'presentations']);
	assertUUID(value.id);
	assertBoundedString(value.name, 1, 240);
	assertNonnegativeInteger(value.position);
	assertArray(value.presentations, assertPresentation, 1);
}

function assertPresentation(value: unknown): void {
	assertObject(value, [
		'id',
		'position',
		'kind',
		'projection',
		'horizontalFov',
		'verticalFov',
		'stereoLayout',
		'eyeOrder',
		'lensProfile',
		'rendering',
		'flatViewMode',
		'projectionEvidence',
		'renditions',
	]);
	assertUUID(value.id);
	assertNonnegativeInteger(value.position);
	assertBoundedString(value.kind, 1, 64);
	assertBoundedString(value.projection, 1, 80);
	assertBoundedString(value.stereoLayout, 1, 64);
	assertBoundedString(value.eyeOrder, 1, 64);
	assertBoundedString(value.lensProfile, 0, 191);
	assertPresentationRendering(value.rendering);
	assertBoundedString(value.flatViewMode, 1, 64);
	if (value.projectionEvidence !== null) assertProjectionEvidence(value.projectionEvidence);
	assertNonnegativeNumber(value.horizontalFov);
	assertNonnegativeNumber(value.verticalFov);
	assertArray(value.renditions, assertRendition, 1);
}

function assertPresentationRendering(value: unknown): void {
	assertObject(value, [
		'orientation',
		'projectionBounds',
		'leftEyeRegion',
		'rightEyeRegion',
		'leftLens',
		'rightLens',
		'cubemap',
	]);
	assertObject(value.orientation, ['yaw', 'pitch', 'roll']);
	for (const key of ['yaw', 'pitch', 'roll']) assertNumberInRange(value.orientation[key], -360, 360);
	assertTextureRegion(value.projectionBounds);
	assertTextureRegion(value.leftEyeRegion);
	assertTextureRegion(value.rightEyeRegion);
	assertLensCalibration(value.leftLens);
	assertLensCalibration(value.rightLens);
	assertObject(value.cubemap, ['layout', 'paddingRatioU', 'paddingRatioV']);
	if (!['', 'google_3x2'].includes(String(value.cubemap.layout))) fail('cubemap layout');
	assertNumberInRange(value.cubemap.paddingRatioU, 0, 0.5, false, true);
	assertNumberInRange(value.cubemap.paddingRatioV, 0, 0.5, false, true);
}

function assertTextureRegion(value: unknown): void {
	assertObject(value, ['u', 'v', 'width', 'height']);
	assertNumberInRange(value.u, 0, 1);
	assertNumberInRange(value.v, 0, 1);
	assertNumberInRange(value.width, 0, 1, true);
	assertNumberInRange(value.height, 0, 1, true);
}

function assertLensCalibration(value: unknown): void {
	assertObject(value, [
		'model',
		'version',
		'focalScale',
		'centerX',
		'centerY',
		'radiusX',
		'radiusY',
		'coefficients',
	]);
	if (!['none', 'equidistant_v1'].includes(String(value.model))) fail('lens model');
	if (!['1', 'mkx200-v1'].includes(String(value.version))) fail('lens version');
	assertNumberInRange(value.focalScale, 0, 1000, true);
	assertNumberInRange(value.centerX, 0, 1);
	assertNumberInRange(value.centerY, 0, 1);
	assertNumberInRange(value.radiusX, 0, 1, true);
	assertNumberInRange(value.radiusY, 0, 1, true);
	assertArray(value.coefficients, (coefficient) => assertNumberInRange(coefficient, -1000, 1000));
	if (!Array.isArray(value.coefficients) || value.coefficients.length > 16) fail('lens coefficients');
}

function assertProjectionEvidence(value: unknown): void {
	assertObject(value, ['value', 'origin', 'confidence', 'reviewStatus', 'observedAt', 'updatedAt']);
	assertBoundedString(value.value, 1, 80);
	assertBoundedString(value.origin, 1, 64);
	assertNonnegativeNumber(value.confidence);
	if (value.confidence > 1) fail('confidence');
	if (!['pending', 'accepted', 'rejected'].includes(String(value.reviewStatus))) fail('review status');
	assertDateTime(value.observedAt);
	assertDateTime(value.updatedAt);
}

function assertRendition(value: unknown): void {
	assertObject(value, [
		'id',
		'position',
		'label',
		'container',
		'videoCodec',
		'audioCodec',
		'subtitleCodec',
		'hdrFormat',
		'bitDepth',
		'width',
		'height',
		'bitrate',
		'durationMs',
		'frameRate',
		'blob',
		'availability',
		'seekAssets',
		'timedActions',
	]);
	assertUUID(value.id);
	assertNonnegativeInteger(value.position);
	assertBoundedString(value.label, 1, 240);
	assertBoundedString(value.container, 0, 160);
	assertBoundedString(value.videoCodec, 0, 80);
	assertBoundedString(value.audioCodec, 0, 80);
	assertBoundedString(value.subtitleCodec, 0, 80);
	assertBoundedString(value.hdrFormat, 0, 80);
	for (const key of ['width', 'height', 'bitrate', 'durationMs', 'bitDepth'])
		assertNonnegativeInteger(value[key]);
	assertBoundedString(value.frameRate, 1, 40);
	assertBlob(value.blob);
	assertArray(value.availability, assertAvailability);
	assertArray(value.seekAssets, assertSeekAsset, 5);
	if (!Array.isArray(value.seekAssets) || value.seekAssets.length !== 5) fail('seek assets');
	assertArray(value.timedActions, assertTimedAction);
	if (!Array.isArray(value.timedActions) || value.timedActions.length > 10) fail('timed actions');
}

function assertTimedAction(value: unknown): void {
	assertObject(value, [
		'assetId',
		'axis',
		'status',
		'diagnosticCode',
		'parserVersion',
		'detectedVersion',
		'actionCount',
		'bindingOffsetMs',
		'enabled',
		'confidence',
	]);
	assertUUID(value.assetId);
	if (!['stroke', 'surge', 'sway', 'twist', 'roll', 'pitch', 'vibrate', 'valve', 'suction', 'lubricate'].includes(String(value.axis)))
		fail('timed-action axis');
	if (!['playable', 'invalid'].includes(String(value.status))) fail('timed-action status');
	assertBoundedString(value.diagnosticCode, 0, 64);
	assertBoundedString(value.parserVersion, 0, 40);
	assertBoundedString(value.detectedVersion, 0, 40);
	assertNonnegativeInteger(value.actionCount);
	if (!Number.isSafeInteger(value.bindingOffsetMs)) fail('timed-action offset');
	if (typeof value.enabled !== 'boolean') fail('timed-action enabled');
	if (typeof value.confidence !== 'number' || value.confidence < 0 || value.confidence > 1)
		fail('timed-action confidence');
	if (value.summary === undefined) return;
	assertObject(value.summary, [
		'version',
		'heatmap',
		'averageSpeed',
		'peakSpeed',
		'activeDurationMs',
	]);
	assertBoundedString(value.summary.version, 0, 40);
	assertArray(value.summary.heatmap, (item) => {
		if (!Number.isSafeInteger(item) || Number(item) < 0 || Number(item) > 100) fail('heatmap value');
	});
	if (!Array.isArray(value.summary.heatmap) || value.summary.heatmap.length > 64) fail('heatmap');
	assertNonnegativeNumber(value.summary.averageSpeed);
	assertNonnegativeNumber(value.summary.peakSpeed);
	assertNonnegativeInteger(value.summary.activeDurationMs);
}

function assertSeekAsset(value: unknown): void {
	assertObject(value, ['type', 'status', 'assetId', 'generatorVersion', 'url']);
	if (!['preview', 'sprite', 'vtt', 'perceptual_fingerprint', 'heatmap'].includes(String(value.type)))
		fail('seek asset type');
	if (!['missing', 'pending', 'running', 'ready', 'failed', 'stale'].includes(String(value.status)))
		fail('seek asset status');
	assertBoundedString(value.assetId, 0, 36);
	assertBoundedString(value.generatorVersion, 0, 80);
	assertBoundedString(value.url, 0, 2048);
}

function assertBlob(value: unknown): void {
	assertObject(value, ['id', 'sha256', 'sizeBytes']);
	assertUUID(value.id);
	if (typeof value.sha256 !== 'string' || !SHA256_PATTERN.test(value.sha256)) fail('sha256');
	assertNonnegativeInteger(value.sizeBytes);
}

function assertAvailability(value: unknown): void {
	assertObject(value, ['locationId', 'libraryId', 'sourceId', 'source', 'available', 'missingAt']);
	assertUUID(value.locationId);
	assertUUID(value.libraryId);
	assertUUID(value.sourceId);
	assertSource(value.source);
	if (typeof value.available !== 'boolean') fail('available');
	if (value.missingAt !== null) assertDateTime(value.missingAt);
}

function assertSource(value: unknown): void {
	assertObject(value, ['id', 'name', 'kind', 'enabled']);
	assertUUID(value.id);
	assertBoundedString(value.name, 1, 120);
	if (!SOURCE_KINDS.has(String(value.kind))) fail('source kind');
	if (typeof value.enabled !== 'boolean') fail('source enabled');
}

function assertExternalAlias(value: unknown): void {
	assertObject(value, ['namespace', 'externalId']);
	assertBoundedString(value.namespace, 1, 120);
	assertBoundedString(value.externalId, 1, 191);
}

function assertObject(value: unknown, keys: string[]): asserts value is Record<string, unknown> {
	if (typeof value !== 'object' || value === null || Array.isArray(value)) fail('object');
	const actual = Object.keys(value).sort();
	const expected = [...keys].sort();
	if (actual.length !== expected.length || actual.some((key, index) => key !== expected[index]))
		fail('object keys');
}

function assertArray(value: unknown, validate: (item: unknown) => void, minimumLength = 0): void {
	if (!Array.isArray(value) || value.length < minimumLength) fail('array');
	value.forEach(validate);
}

function assertUUID(value: unknown): void {
	if (typeof value !== 'string' || !UUID_PATTERN.test(value)) fail('UUID');
}

function assertString(value: unknown): asserts value is string {
	if (typeof value !== 'string') fail('string');
}

function assertBoundedString(value: unknown, minimumLength: number, maximumLength: number): void {
	assertString(value);
	const length = [...value].length;
	if (length < minimumLength || length > maximumLength) fail('bounded string');
}

function assertDateTime(value: unknown): void {
	if (typeof value !== 'string' || !RFC3339_PATTERN.test(value) || Number.isNaN(Date.parse(value)))
		fail('date-time');
}

function assertNonnegativeNumber(value: unknown): asserts value is number {
	if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) fail('nonnegative number');
}

function assertNonnegativeInteger(value: unknown): void {
	assertNonnegativeNumber(value);
	if (!Number.isSafeInteger(value)) fail('nonnegative integer');
}

function assertNumberInRange(
	value: unknown,
	minimum: number,
	maximum: number,
	exclusiveMinimum = false,
	exclusiveMaximum = false
): asserts value is number {
	if (
		typeof value !== 'number' ||
		!Number.isFinite(value) ||
		(exclusiveMinimum ? value <= minimum : value < minimum) ||
		(exclusiveMaximum ? value >= maximum : value > maximum)
	) {
		fail('number range');
	}
}

function fail(field: string): never {
	throw new Error(`Canonical scene fixture violates the public contract at ${field}.`);
}
