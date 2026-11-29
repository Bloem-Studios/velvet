import type { PlaybackTimedActionResource, TimedActionAxis } from '../../platform/velvet/generated';

export interface TimedActionPoint {
  at: number;
  pos: number;
}

export interface TimedActionTrack {
  axis: TimedActionAxis;
  offsetMs: number;
  actions: TimedActionPoint[];
  // The session resource, for drivers that hand the script to the device.
  resource?: PlaybackTimedActionResource;
}

const MAX_ACTIONS = 200_000;
const MAX_BYTES = 8 << 20;

const isPoint = (value: unknown): value is TimedActionPoint => {
  if (!value || typeof value !== 'object') return false;
  const point = value as { at?: unknown; pos?: unknown };
  return (
    Number.isSafeInteger(point.at) &&
    Number(point.at) >= 0 &&
    Number.isInteger(point.pos) &&
    Number(point.pos) >= 0 &&
    Number(point.pos) <= 100
  );
};

export const parseTimedActionPayload = (payload: unknown): TimedActionPoint[] => {
  if (!payload || typeof payload !== 'object') throw new Error('Interactive actions are invalid.');
  const { actions, inverted } = payload as { actions?: unknown; inverted?: unknown };
  if (!Array.isArray(actions) || actions.length === 0 || actions.length > MAX_ACTIONS) {
    throw new Error('Interactive actions are outside the supported bounds.');
  }
  if (!actions.every(isPoint)) throw new Error('Interactive actions contain an invalid command.');
  const sorted = actions.slice().sort((left, right) => left.at - right.at);
  return inverted === true
    ? sorted.map((point) => ({ at: point.at, pos: 100 - point.pos }))
    : sorted;
};

export const loadTimedActionTracks = async (
  resources: PlaybackTimedActionResource[],
  signal: AbortSignal,
  fetchImpl: typeof fetch = fetch
): Promise<TimedActionTrack[]> => {
  const tracks: TimedActionTrack[] = [];
  for (const resource of resources) {
    const response = await fetchImpl(resource.url, {
      credentials: 'include',
      headers: { Accept: resource.contentType },
      signal,
    });
    const declaredSize = Number(response.headers.get('content-length'));
    if (!response.ok || (Number.isFinite(declaredSize) && declaredSize > MAX_BYTES)) {
      throw new Error('Interactive actions could not be loaded.');
    }
    const text = await response.text();
    if (new TextEncoder().encode(text).byteLength > MAX_BYTES) {
      throw new Error('Interactive actions are outside the supported bounds.');
    }
    tracks.push({
      axis: resource.axis,
      offsetMs: resource.bindingOffsetMs,
      actions: parseTimedActionPayload(JSON.parse(text)),
      resource,
    });
  }
  return tracks;
};

// The variant key for one manifest entry; the unnamed script is ''.
export const timedActionVariantKey = (resource: PlaybackTimedActionResource): string =>
  resource.variant ?? '';

// One resource per axis: the chosen variant when present, else the default.
export const selectTimedActionResources = (
  resources: PlaybackTimedActionResource[],
  chosen: Readonly<Partial<Record<TimedActionAxis, string>>> = {}
): PlaybackTimedActionResource[] => {
  const byAxis = new Map<TimedActionAxis, PlaybackTimedActionResource[]>();
  for (const resource of resources) {
    byAxis.set(resource.axis, [...(byAxis.get(resource.axis) ?? []), resource]);
  }
  const selected: PlaybackTimedActionResource[] = [];
  for (const [axis, items] of byAxis) {
    const choice = chosen[axis];
    selected.push(
      items.find((item) => choice !== undefined && timedActionVariantKey(item) === choice) ??
        items.find((item) => item.isDefault !== false) ??
        items[0]
    );
  }
  return selected;
};
