import type { PlaybackProbeSource } from './browserPlayback';
import {
  canonicalPlaybackOptions,
  selectCanonicalPlayback,
  type PlaybackSurfacePreference,
} from './canonicalPlaybackSelection';
import { getCanonicalScene, type CanonicalScene } from './canonicalScenesSdk';

const UUID = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;
const SCENE_TTL_MS = 60_000;
const scenes = new Map<string, { at: number; scene: Promise<CanonicalScene> }>();

export function resetPlaybackProbeSourcesForTest(): void {
  scenes.clear();
}

const sceneFor = (sceneId: string): Promise<CanonicalScene> => {
  const cached = scenes.get(sceneId);
  if (cached && Date.now() - cached.at < SCENE_TTL_MS) return cached.scene;
  const scene = getCanonicalScene(sceneId);
  scenes.set(sceneId, { at: Date.now(), scene });
  scene.catch(() => scenes.delete(sceneId));
  return scene;
};

/**
 * The source a player that knows only the scene (the VR scene
 * view, the mini player) probes for direct play: the requested rendition, or
 * the one the page would choose for the preferred surface. Undefined when the
 * scene cannot be read, so playback keeps the conservative request.
 */
export async function resolvePlaybackProbeSource(
  sceneId: string,
  {
    editionId,
    presentationId,
    renditionId,
    preference,
  }: {
    editionId?: string;
    presentationId?: string;
    renditionId?: string;
    preference?: PlaybackSurfacePreference;
  } = {}
): Promise<PlaybackProbeSource | undefined> {
  if (!UUID.test(sceneId)) return undefined;
  try {
    const options = canonicalPlaybackOptions(await sceneFor(sceneId)).filter(
      (option) =>
        (!editionId || option.edition.id === editionId) &&
        (!presentationId || option.presentation.id === presentationId)
    );
    return selectCanonicalPlayback(options, renditionId, preference);
  } catch {
    return undefined;
  }
}
