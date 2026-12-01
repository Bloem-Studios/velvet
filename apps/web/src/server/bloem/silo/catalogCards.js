import { contentIds } from './ids.js';
import { releaseYear } from './catalogData.js';
import { resolutionLabel, siloInstant } from './wire.js';

// Bloem: Silo's card and detail shapes for Velvet scenes and studios (catalog.js). Integers are JSON integers,
// dates RFC 3339 with milliseconds (or left out), ids strings, image URLs the façade's signed root-relative paths.
// Required members (docs/bloem/silo-client-api-survey.md): every card has content_id, type, title, genres,
// keywords and status (the contract requires the last three; Apple's detail decoder too).

const text = (value) => (typeof value === 'string' ? value : '');
const list = (value) => (Array.isArray(value) ? value : []);
const names = (entries) =>
  list(entries)
    .map((entry) => text(entry?.name))
    .filter(Boolean);

/** Whole minutes of a millisecond duration (at least 1 for a non-empty scene), 0 when unknown. */
export const runtimeMinutes = (ms) => {
  const value = Number(ms);
  return Number.isFinite(value) && value > 0 ? Math.max(1, Math.round(value / 60_000)) : 0;
};

/** Whole seconds of a millisecond duration, 0 when unknown. */
export const wholeSeconds = (ms) => {
  const value = Number(ms);
  return Number.isFinite(value) && value > 0 ? Math.round(value / 1000) : 0;
};

const seconds = (ms) => {
  const value = Number(ms);
  return Number.isFinite(value) && value > 0 ? Math.round(value) / 1000 : 0;
};

/** Leaves out members that are undefined, null or '' (Apple fails on a malformed date; optional = absent). */
export const compact = (object) =>
  Object.fromEntries(
    Object.entries(object).filter(
      ([, value]) => value !== undefined && value !== null && value !== ''
    )
  );

/** Image URL helpers over posters.createImageUrl; any signing failure leaves the image out. */
export function createArtwork(imageUrl) {
  const sign = (target) => {
    try {
      return imageUrl(target);
    } catch {
      return undefined;
    }
  };
  const hasCover = (scene) =>
    text(scene?.artworkUrl) !== '' || ['ready', 'stale'].includes(text(scene?.artworkState));
  return {
    sceneCover: (scene) =>
      hasCover(scene)
        ? sign({ kind: 'scene', targetId: scene.id, libraryId: scene.libraryId, role: 'cover' })
        : undefined,
    // The route falls back to the cover when the scene has no backdrop of its own.
    sceneBackdrop: (scene) =>
      hasCover(scene)
        ? sign({ kind: 'scene', targetId: scene.id, libraryId: scene.libraryId, role: 'backdrop' })
        : undefined,
    portrait: (performerId, libraryId) =>
      sign({ kind: 'performer', targetId: performerId, libraryId, role: 'portrait' }),
    studioLogo: (studio) =>
      sign({ kind: 'studio', targetId: studio.id, libraryId: studio.libraryId, role: 'logo' }),
  };
}

/** Silo's user_state for a scene or studio from the personal state (catalogData.personalState). */
export const sceneUserState = (personal, sceneId) => ({
  played: Boolean(personal?.played.has(sceneId)),
  is_favorite: Boolean(personal?.favoriteScenes.has(sceneId)),
  in_watchlist: false,
});

export const studioUserState = (personal, studioId, sceneIds = []) => ({
  played: sceneIds.length > 0 && sceneIds.every((id) => personal?.played.has(id)),
  is_favorite: Boolean(personal?.favoriteStudios.has(studioId)),
  in_watchlist: false,
});

/** Silo's WatchRollup for one scene. */
export function sceneRollup(personal, sceneId, resume) {
  const played = Boolean(personal?.played.has(sceneId));
  const positionMs = Number(resume?.positionMs) || 0;
  return compact({
    played,
    watched_count: played ? 1 : 0,
    unplayed_count: played ? 0 : 1,
    in_progress_count: positionMs > 0 ? 1 : 0,
    is_in_progress: positionMs > 0,
    position_seconds: positionMs > 0 ? seconds(positionMs) : undefined,
    duration_seconds: Number(resume?.durationMs) > 0 ? seconds(resume.durationMs) : undefined,
  });
}

/** Silo's WatchRollup over many scenes (a season or series). */
export function scenesRollup(personal, scenes) {
  const ids = scenes.map((scene) => scene.id.toLowerCase());
  const watched = ids.filter((id) => personal?.played.has(id)).length;
  const inProgress = ids.filter(
    (id) => personal?.progress.has(id) && !personal?.played.has(id)
  ).length;
  return {
    played: ids.length > 0 && watched === ids.length,
    watched_count: watched,
    unplayed_count: ids.length - watched,
    in_progress_count: inProgress,
  };
}

/**
 * The card for a Velvet scene list item. `role` is the library's ('movies' | 'series'); in a scene library a scene
 * with a studio is an episode of its top studio, one without a studio a movie. `series` is `{id, name}` or null.
 * `progress` (continue watching) adds position_seconds, duration_seconds and progress_updated_at.
 */
export function sceneCard(scene, { role, series, personal, artwork, progress }) {
  const id = scene.id.toLowerCase();
  const asEpisode = role === 'series' && series;
  const year = releaseYear(scene.releaseDate);
  return compact({
    content_id: asEpisode ? contentIds.episode(id) : contentIds.movie(id),
    type: asEpisode ? 'episode' : 'movie',
    title: text(scene.title) || 'Untitled',
    year: year || undefined,
    genres: names(scene.tags),
    keywords: [],
    status: 'released',
    overview: text(scene.description),
    runtime: runtimeMinutes(scene.durationMs) || undefined,
    release_date: text(scene.releaseDate),
    added_at: siloInstant(scene.createdAt),
    poster_url: artwork.sceneCover(scene),
    backdrop_url: artwork.sceneBackdrop(scene),
    studios: names(scene.studios),
    series_id: asEpisode ? contentIds.series(series.id) : undefined,
    series_title: asEpisode ? series.name : undefined,
    season_number: asEpisode ? year : undefined,
    position_seconds: progress ? seconds(progress.positionMs) : undefined,
    duration_seconds: progress ? seconds(progress.durationMs || scene.durationMs) : undefined,
    progress_updated_at: progress ? siloInstant(progress.updatedAt) : undefined,
    user_state: sceneUserState(personal, id),
  });
}

/** The series card for a top studio. */
export function studioCard(studio, { personal, artwork }) {
  return compact({
    content_id: contentIds.series(studio.id),
    type: 'series',
    title: studio.name,
    genres: [],
    keywords: [],
    status: 'continuing',
    overview: studio.description,
    added_at: siloInstant(studio.createdAt),
    poster_url: artwork.studioLogo(studio),
    logo_url: artwork.studioLogo(studio),
    studios: [studio.name],
    user_state: studioUserState(personal, studio.id),
  });
}

const isHdr = (format) => {
  const value = text(format).trim().toLowerCase();
  return value !== '' && value !== 'sdr' && value !== 'none';
};

/** Every rendition of a Velvet scene detail (editions → presentations → renditions), each once. */
export function renditionsOf(scene) {
  const seen = new Set();
  const out = [];
  for (const edition of list(scene?.editions)) {
    for (const presentation of list(edition?.presentations)) {
      for (const rendition of list(presentation?.renditions)) {
        if (typeof rendition?.id === 'string' && rendition.id && !seen.has(rendition.id)) {
          seen.add(rendition.id);
          out.push(rendition);
        }
      }
    }
  }
  return out;
}

/** The technical members a catalog FileVersion and a WatchFileVersion share. */
function versionBase(rendition, fileId, addedAt) {
  const bitrate = Number(rendition.bitrate);
  const size = Number(rendition.blob?.sizeBytes);
  return {
    file_id: fileId,
    resolution: resolutionLabel(Number(rendition.height) || 0),
    codec_video: text(rendition.videoCodec),
    codec_audio: text(rendition.audioCodec),
    container: text(rendition.container),
    file_size: Number.isSafeInteger(size) && size > 0 ? size : 0,
    bitrate: Number.isSafeInteger(bitrate) && bitrate > 0 ? bitrate : 0,
    hdr: isHdr(rendition.hdrFormat),
    added_at: addedAt,
  };
}

/** Catalog detail FileVersion (`duration` whole seconds). */
export const fileVersion = (rendition, fileId, addedAt) => ({
  ...versionBase(rendition, fileId, addedAt),
  duration: wholeSeconds(rendition.durationMs),
});

/** Watch detail WatchFileVersion (`duration_seconds` whole seconds; Velvet has no intro/credits markers). */
export const watchFileVersion = (rendition, fileId, addedAt) => ({
  ...versionBase(rendition, fileId, addedAt),
  duration_seconds: wholeSeconds(rendition.durationMs),
  marker_segments: [],
});
