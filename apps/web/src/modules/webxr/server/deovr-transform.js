/**
 * DeoVR JSON from Velvet's canonical catalog.
 *
 * Field names follow DeoVR's published JSON API (https://deovr.com/app/doc, "DeoVR Classic App
 * documentation") and, where that page is silent, the JSON that XBVR serves DeoVR
 * (xbapps/xbvr pkg/api/deovr.go), which the DeoVR app reads. docs/deovr-api-reference.md lists
 * every field Velvet sends and where each was verified. Nothing else is sent.
 *
 * URLs come from an `access` object so credentials stay where they belong:
 * - `navigate(url)` builds navigation links (library -> video JSON). Only these may carry the
 *   DeoVR deep-link credential, because DeoVR fetches them as new top-level requests.
 * - The media builders (`resource`, `original`, `hls`, `funscript`, `icon`) build media links.
 *   The router signs them with short-lived, owner-bound grants; they never embed the credential.
 */
import {
  DEOVR_DEVICE_PROFILES,
  DEOVR_HLS_MAX_BITRATE,
  bitrateLimit,
  fitH264,
  fitsH264,
  directFrameRateFor,
  frameRateFor,
  deovrDeviceProfile,
} from './deovr-devices.js';
import { conversionSize, derived2DFrameSize, derived2DOutputSize } from './derived-2d-size.js';
import { deovrNumericId } from './deovr-ids.js';

export function withNavigationCredential(url, credential) {
  if (!credential) return url;
  const nextUrl = new URL(url);
  nextUrl.searchParams.set('token', credential);
  return nextUrl.toString();
}

/**
 * Credential-free URL access (tests and the in-app browser session). The router replaces the
 * media builders with grant-signed ones.
 */
export function createDeoVRUrlAccess({ baseUrl = '', navigationCredential = null } = {}) {
  const base = String(baseUrl || '').replace(/\/$/, '');
  const query = (values) => new URLSearchParams(values).toString();
  return {
    navigate: (url) => withNavigationCredential(url, navigationCredential),
    icon: () => `${base}/deovr/Icon`,
    resource: (path, file) => (path ? `${base}/deovr/resource?${query({ path, file })}` : null),
    original: (sceneId, renditionId, extension) =>
      `${base}/deovr/original/${sceneId}/${renditionId}/video.${extension}`,
    hls: (sceneId, renditionId, height, stream) =>
      `${base}/deovr/hls/${sceneId}/${renditionId}/${height}/${stream.projection}/${stream.mode}/${stream.device}/master.m3u8`,
    funscript: (sceneId, renditionId, axis, stream) =>
      `${base}/deovr/funscript/${sceneId}?${query({
        renditionId,
        axis,
        projection: stream.projection,
        mode: stream.mode,
      })}`,
  };
}

const lower = (value) =>
  String(value || '')
    .trim()
    .toLowerCase();

const isRightFirst = (eyeOrder) => lower(eyeOrder).replace(/-/g, '_') === 'right_first';

// DeoVR's named fisheye lens meshes. mkx200 and rf52 are documented screenType values;
// mkx220 and vrca220 are the lens names XBVR sends as screenType and DeoVR's filename flags.
const NAMED_LENSES = [
  ['mkx200', /mkx[\s_-]*200/],
  ['mkx220', /mkx[\s_-]*220/],
  ['rf52', /rf[\s_-]*5\.?2/],
  ['vrca220', /vrca[\s_-]*220/],
];

const namedLens = (lensProfile) => {
  const value = lower(lensProfile);
  return NAMED_LENSES.find(([, pattern]) => pattern.test(value))?.[0] || '';
};

/**
 * How DeoVR plays a presentation: `screenType`, `stereoMode`, `is3d`, and the `mode` Core is asked
 * to deliver, which the JSON always agrees with:
 * - `immersive`: the full frame as it is (VR, and packed-stereo flat films), Core asked for
 *   immersive playback as a spatial VR player, so it never crops a packed frame.
 * - `flat`: a flat mono film, delivered natively.
 * - `mono`: right-eye-first stereo (one eye for now). DeoVR has no
 *   eye-order field, so Core is asked for a derived 2D picture of one eye and the JSON says flat
 *   and `stereoMode: off`. Core cannot derive 2D from a fisheye lens, so a right-first fisheye
 *   scene is not offered (`showable: false`).
 * A cubemap is never showable: DeoVR has no cubemap mesh and Core cannot convert one.
 */
export function deovrPlayback(presentation = {}) {
  const screen = deovrScreen(presentation);
  const projection = lower(presentation.projection);
  if (projection === 'cubemap_360') return { ...screen, mode: 'immersive', showable: false };
  if (screen.stereoMode !== 'off' && isRightFirst(presentation.eyeOrder)) {
    const fisheye =
      projection.startsWith('fisheye') || Boolean(namedLens(presentation.lensProfile));
    return { screenType: 'flat', stereoMode: 'off', is3d: false, mode: 'mono', showable: !fisheye };
  }
  const flatMono = screen.screenType === 'flat' && screen.stereoMode === 'off';
  return { ...screen, mode: flatMono ? 'flat' : 'immersive', showable: true };
}

/** DeoVR's screenType, stereoMode and is3d for a presentation's own frame. */
export function deovrScreen(presentation = {}) {
  const projection = lower(presentation.projection);
  const lens = namedLens(presentation.lensProfile);
  const horizontalFov = Number(presentation.horizontalFov || 0);
  let screenType;
  if (!projection || projection === 'rectilinear' || projection === 'flat') {
    screenType = 'flat';
  } else if (projection === 'equirectangular_360' || projection === 'cubemap_360') {
    screenType = 'sphere';
  } else if (projection === 'equirectangular_180') {
    screenType = 'dome';
  } else if (projection.startsWith('fisheye') || lens) {
    screenType = lens || 'fisheye';
  } else if (projection === 'equirectangular') {
    screenType = horizontalFov >= 300 || lower(presentation.kind) === 'vr360' ? 'sphere' : 'dome';
  } else {
    screenType = 'dome';
  }
  // Projection and stereo layout are independent: a flat 3D film is flat and side by side.
  const layout = lower(presentation.stereoLayout);
  const stereoMode = layout === 'side_by_side' ? 'sbs' : layout === 'top_bottom' ? 'tb' : 'off';
  return { screenType, stereoMode, is3d: stereoMode !== 'off' };
}

const availableRenditions = (presentation) =>
  (presentation?.renditions || []).filter((rendition) =>
    (rendition.availability || []).some((location) => location.available)
  );

// Whether DeoVR can be given this presentation at all (see deovrPlayback).
export const deovrCanShow = (presentation) => deovrPlayback(presentation || {}).showable;

/**
 * The presentation DeoVR plays: the first available VR one, else the first available one, among
 * those DeoVR can show; null when there is none.
 */
export function selectDeoVRPresentation(scene) {
  const presentations = (scene?.editions || [])
    .flatMap((edition) => edition.presentations || [])
    .filter(deovrCanShow);
  return (
    presentations.find(
      (presentation) =>
        deovrScreen(presentation).screenType !== 'flat' &&
        availableRenditions(presentation).length > 0
    ) ||
    presentations.find((presentation) => availableRenditions(presentation).length > 0) ||
    presentations[0] ||
    null
  );
}

/** The rendition DeoVR plays: the largest available one. */
export function selectDeoVRRendition(presentation) {
  const candidates = availableRenditions(presentation).length
    ? availableRenditions(presentation)
    : presentation?.renditions || [];
  return (
    candidates
      .slice()
      .sort(
        (left, right) =>
          Number(right.height || 0) - Number(left.height || 0) ||
          Number(right.bitrate || 0) - Number(left.bitrate || 0)
      )[0] || null
  );
}

// What DeoVR on Quest decodes from a file (deovr.com/app/doc, "Supported local file formats and
// codecs", Quest/Pico): MP4, MKV and WebM; H.264, HEVC, VP9, and AV1 on Quest 3/3S.
const DIRECT_CONTAINERS = new Map([
  ['mp4', 'mp4'],
  ['m4v', 'mp4'],
  ['mov,mp4,m4a,3gp,3g2,mj2', 'mp4'],
  ['mkv', 'mkv'],
  ['matroska', 'mkv'],
  ['matroska,webm', 'mkv'],
  ['webm', 'webm'],
]);
const DIRECT_CODECS = new Map([
  ['h264', 'h264'],
  ['avc', 'h264'],
  ['avc1', 'h264'],
  ['hevc', 'h265'],
  ['h265', 'h265'],
  ['hvc1', 'h265'],
  ['av1', 'av1'],
  ['vp9', 'vp9'],
]);

const PROFILE_CODECS = { h264: 'h264', h265: 'hevc', vp9: 'vp9', av1: 'av1' };

/**
 * Whether DeoVR on this headset plays the original file as it is: a container and codec the
 * headset decodes (its profile, deovr-devices.js), within its size limits, and a frame DeoVR shows
 * as it is. A right-first scene needs Core's one-eye conversion, so it has no direct original.
 */
export function directOriginal(presentation, rendition, device = deovrDeviceProfile('unknown')) {
  const container = DIRECT_CONTAINERS.get(lower(rendition?.container));
  const codec = DIRECT_CODECS.get(lower(rendition?.videoCodec));
  const playback = deovrPlayback(presentation || {});
  if (!container || !codec || !playback.showable || playback.mode === 'mono') return null;
  if (!device.videoCodecs.includes(PROFILE_CODECS[codec])) return null;
  const width = Number(rendition?.width || 0);
  const height = Number(rendition?.height || 0);
  if (width > device.maxWidth || height > device.maxHeight) return null;
  // H.264 is held to level 5.2 (long side, macroblocks, and macroblocks a second at its frame
  // rate), so a tall, square or fast frame past it is no direct original. Without a recorded
  // nominal rate the original is checked at the unknown rate (directFrameRateFor): no Core frame
  // rate cap stands behind a direct file.
  if (codec === 'h264' && !fitsH264(width, height, directFrameRateFor(rendition, playback.mode))) {
    return null;
  }
  return { container, codec };
}

const VR_LADDER = [2880, 2160, 1440, 1080];
const FLAT_LADDER = [720, 480];

const isSDR = (rendition) => ['', 'sdr'].includes(lower(rendition?.hdrFormat));

/**
 * Whether Core hands this headset the source video as it is (a copy) at full size. Core copies a
 * codec the headset decodes within its size limits, and converts everything else (a smaller
 * rung, a one-eye picture, HDR, a codec the headset lacks) to H.264 only (transcode/plan.go,
 * preferredVideoCodec). An H.264 source counts as converted here: it is held to H.264 level 5.2
 * either way.
 */
const copiesSource = (rendition, mode, device, maxBitrate = DEOVR_HLS_MAX_BITRATE) => {
  const codec = DIRECT_CODECS.get(lower(rendition?.videoCodec));
  const width = Number(rendition?.width || 0);
  const height = Number(rendition?.height || 0);
  const bitrate = Number(rendition?.bitrate || 0);
  return (
    Boolean(codec) &&
    codec !== 'h264' &&
    mode !== 'mono' &&
    isSDR(rendition) &&
    bitrate <= maxBitrate &&
    device.videoCodecs.includes(PROFILE_CODECS[codec]) &&
    width > 0 &&
    width <= device.maxWidth &&
    height <= device.maxHeight
  );
};

/**
 * The HLS ladder. Each rung has the picture DeoVR is told about (`width`, `height`), the box Core
 * is held to (`maxWidth`, `maxHeight`, sealed in its grant), its bitrate, and the frame rate its
 * box was fitted for (`fps`, sealed too).
 *
 * Every ladder has an H.264 rung: the largest picture of the source within H.264 level 5.2 at its
 * frame rate (fitH264: a long side of at most 4096, at most 36,864 macroblocks, and at most
 * 2,073,600 macroblocks a second; the frame rate is kept and the picture shrinks), the headset's
 * frame, and the rung bitrate. Core copies the source on it when the headset decodes it as it is,
 * and converts it (to H.264, the only codec Core converts to) when it must: a smaller picture or
 * bitrate, a one-eye picture, HDR, or the account's policy. So the ladder always has a rung that
 * plays. Core keeps the source frame rate. The rate is frameRateFor's: the higher of the average
 * and the nominal rate, an older standard average, or, when unknown, 120 (VR, one eye) or 60
 * (flat). An H.264 source, which Core may copy into a rung unchanged, is fitted at the direct
 * original's rate instead (directFrameRateFor).
 *
 * A one-eye (mono) ladder is fitted to the eye frame Core derives (derived-2d-size.js), and each
 * rung advertises exactly the picture Core produces and checks for it.
 *
 * A source the headset decodes that is past level 5.2 also gets a copy rung first, at its own
 * size. That rung is never offered H.264 (the HLS route leaves it out of the codecs for any rung
 * whose box allows a frame past level 5.2 at its frame rate), so Core copies it or refuses it, and
 * never converts it to H.264 the headset cannot decode. Then up to two smaller standard steps.
 *
 * The rung bitrate is 80 Mbps, or less when the headset or the request asks for less.
 */
export function hlsRungs(
  rendition,
  {
    flat = false,
    mode = 'immersive',
    layout = '',
    projection = 'rectilinear',
    eyeRegion = null,
    device = deovrDeviceProfile('unknown'),
    maxBitrate: requested = Infinity,
  } = {}
) {
  const maxBitrate = Math.min(
    DEOVR_HLS_MAX_BITRATE,
    bitrateLimit(device.maxBitrate),
    bitrateLimit(requested)
  );
  // An H.264 source's rung box can let Core copy it unchanged, which, for level purposes, is
  // offering the original: fit it at the rate a direct original is checked at (no recorded nominal
  // rate: the unknown rate), so Core must scale, and so re-encode, whenever the source may be past
  // level 5.2. Other sources, and a one-eye picture, are always
  // encoded.
  const h264Copy = mode !== 'mono' && DIRECT_CODECS.get(lower(rendition?.videoCodec)) === 'h264';
  const fps = h264Copy ? directFrameRateFor(rendition, mode) : frameRateFor(rendition, mode);
  const sourceWidth = Number(rendition?.width || 0);
  const sourceHeight = Number(rendition?.height || 0);
  // One eye of a packed frame: the frame Core derives and encodes.
  const frame =
    mode === 'mono'
      ? derived2DFrameSize(sourceWidth, sourceHeight, layout, projection, eyeRegion)
      : sourceWidth > 0 && sourceHeight > 0
        ? { width: sourceWidth, height: sourceHeight }
        : null;
  const fitted =
    frame &&
    fitH264(frame.width, frame.height, {
      boxWidth: device.maxWidth,
      boxHeight: device.maxHeight,
      fps,
    });
  if (!fitted) {
    return [{ height: 1080, width: 1920, maxHeight: 1080, maxWidth: 1920, maxBitrate, fps }];
  }
  // The picture Core delivers in a box, exactly as Core computes it: for one eye what its filters
  // produce (Core boxes the whole source frame first); otherwise its conversion size, which is
  // not always the box (5760 x 2880 in 2960 x 1480 is 2958 x 1478).
  const picture = (boxHeight) =>
    mode === 'mono'
      ? derived2DOutputSize(
          frame.width,
          frame.height,
          Math.min(sourceWidth, fitted.width),
          Math.min(sourceHeight, boxHeight)
        )
      : conversionSize(frame.width, frame.height, fitted.width, boxHeight);
  const rung = (boxHeight) => ({
    ...picture(boxHeight),
    maxHeight: boxHeight,
    maxWidth: fitted.width,
    maxBitrate,
    fps,
  });
  const steps = (flat ? FLAT_LADDER : VR_LADDER).filter((step) => step < fitted.height).map(rung);
  const copy =
    !fitsH264(frame.width, frame.height, fps) && copiesSource(rendition, mode, device, maxBitrate)
      ? [
          {
            height: frame.height,
            width: frame.width,
            maxHeight: frame.height,
            maxWidth: device.maxWidth,
            maxBitrate,
            fps,
          },
        ]
      : [];
  return [...copy, rung(fitted.height), ...steps].slice(0, 3);
}

const seekAsset = (rendition, type) =>
  (rendition?.seekAssets || []).find((asset) => asset.type === type) || null;

const readySeekAssetUrl = (rendition, type) => {
  const asset = seekAsset(rendition, type);
  return asset?.status === 'ready' && asset.url ? asset.url : null;
};

/** The seek video state of a rendition: 'ready', 'missing', 'pending', ... */
export const seekVideoState = (rendition) =>
  seekAsset(rendition, 'seek_video')?.status || 'missing';

const RELEASE_DATE = /^(\d{4})-(\d{2})-(\d{2})$/;

const unixSeconds = (date) => {
  const match = String(date || '').match(RELEASE_DATE);
  if (!match) return null;
  return Date.UTC(Number(match[1]), Number(match[2]) - 1, Number(match[3])) / 1000;
};

const isPlayable = (track) => track.enabled && track.status === 'playable';

// Every playable script of the presentation: the played rendition's first, then the other
// renditions' scripts that are different assets. Core binds one script per axis to each rendition
// and keeps no script label, so a script is named by its axis and, from the second script of an
// axis on, an index: "<scene>.funscript", "<scene>.twist.funscript", "<scene>.2.funscript".
const sceneScripts = (presentation, rendition) => {
  const seen = new Set();
  const counts = new Map();
  const renditions = [
    rendition,
    ...(presentation?.renditions || []).filter((item) => item.id !== rendition?.id),
  ].filter(Boolean);
  const scripts = [];
  for (const item of renditions) {
    for (const track of (item.timedActions || []).filter(isPlayable)) {
      if (seen.has(track.assetId)) continue;
      seen.add(track.assetId);
      const index = (counts.get(track.axis) || 0) + 1;
      counts.set(track.axis, index);
      scripts.push({ rendition: item, axis: track.axis, index });
    }
  }
  return scripts;
};

const scriptTitle = (title, axis, index) =>
  `${axis === 'stroke' ? title : `${title}.${axis}`}${index > 1 ? `.${index}` : ''}.funscript`;

// Markers become chapters. A marker titled "Intro" sets skipIntro (seconds DeoVR skips): its end,
// or failing that, the start of the next marker.
const chaptersOf = (markers) =>
  (markers || [])
    .filter((marker) => Number.isFinite(Number(marker?.startMs)))
    .slice()
    .sort((left, right) => Number(left.startMs) - Number(right.startMs));

const skipIntroOf = (chapters) => {
  const index = chapters.findIndex((marker) => lower(marker.title) === 'intro');
  if (index < 0) return null;
  const intro = chapters[index];
  const end = Number(intro.endMs || 0) > Number(intro.startMs) ? Number(intro.endMs) : null;
  const next = chapters[index + 1] ? Number(chapters[index + 1].startMs) : null;
  const seconds = Math.floor((end ?? next ?? 0) / 1000);
  return seconds > 0 ? seconds : null;
};

/**
 * The full DeoVR video JSON for one scene.
 *
 * @param {{scene: object, summary?: object, markers?: object[]}} details Core's scene detail,
 *   its list summary (description, release date, performers, studios, tags) and its markers.
 */
// Only Core's own versioned backup-still route stands in for a cover.
const BACKUP_STILL_PATH =
  /^\/api\/v1\/libraries\/[a-zA-Z0-9-]+\/generated-assets\/[a-zA-Z0-9-]+\/backup-still(\?v=[A-Za-z0-9%._-]{1,128})?$/;

/**
 * A scene's DeoVR thumbnail: its ready cover; while Core holds the cover for a metadata agent's,
 * the backup still Core picked from the scene's sprite, through the same media grant;
 * otherwise the icon.
 */
export function deovrThumbnail(scene, access) {
  if (scene.artworkState === 'ready' && scene.artworkUrl) {
    return access.resource(scene.artworkUrl, 'cover.jpg') || access.icon();
  }
  const backupUrl = scene.artworkWaiting?.backupUrl || '';
  if (BACKUP_STILL_PATH.test(backupUrl)) {
    return access.resource(backupUrl, 'cover.jpg') || access.icon();
  }
  return access.icon();
}

export function toDeoVRVideo(
  details,
  { access, isFavorite = false, deviceKey = 'unknown', maxBitrate = Infinity } = {}
) {
  const { scene, summary = {}, markers = [] } = details;
  const presentation = selectDeoVRPresentation(scene);
  if (!presentation) return null;
  const rendition = selectDeoVRRendition(presentation);
  const device = deovrDeviceProfile(deviceKey);
  // Scene media grants last the scene's duration plus 30 minutes (the router caps them at 6 h).
  const grant = { durationMs: Math.max(0, Number(rendition?.durationMs || 0)) };
  const screen = deovrPlayback(presentation);
  // What every HLS rung and script session asks Core for, so delivery matches the JSON.
  const stream = {
    projection: lower(presentation.projection) || 'rectilinear',
    mode: screen.mode,
    device: Object.hasOwn(DEOVR_DEVICE_PROFILES, deviceKey) ? deviceKey : 'unknown',
  };
  const title = summary.title || scene.title || `Scene ${scene.id}`;
  const video = {
    title,
    videoLength: Math.floor(Number(rendition?.durationMs || 0) / 1000),
    thumbnailUrl: deovrThumbnail(scene, access),
    screenType: screen.screenType,
    stereoMode: screen.stereoMode,
    is3d: screen.is3d,
    isFavorite: Boolean(isFavorite),
    fullVideoReady: true,
    fullAccess: true,
    encodings: [],
  };

  // DeoVR's numeric id is Core's stable scene number (assigned on first read, never reused or
  // shared). An older Core without one gets no id rather than a guessed one.
  if (Number.isSafeInteger(scene.numericId) && scene.numericId > 0) video.id = scene.numericId;
  const description = summary.description || scene.description || '';
  if (description) video.description = description;
  const date = unixSeconds(summary.releaseDate || scene.releaseDate);
  if (date !== null) video.date = date;

  if (rendition) {
    const direct = directOriginal(presentation, rendition, device);
    if (direct) {
      video.encodings.push({
        name: direct.codec,
        videoSources: [
          {
            resolution: Number(rendition.height || 0),
            height: Number(rendition.height || 0),
            width: Number(rendition.width || 0),
            url: access.original(scene.id, rendition.id, direct.container, grant),
          },
        ],
      });
    }
    const rungs = hlsRungs(rendition, {
      flat: screen.screenType === 'flat',
      mode: screen.mode,
      layout: presentation.stereoLayout,
      projection: presentation.projection,
      // The eye Core crops for DeoVR's one-eye picture (flatEyeMode left): its stored region.
      eyeRegion: presentation.rendering?.leftEyeRegion,
      device,
      maxBitrate,
    });
    video.encodings.push({
      name: 'hls',
      // Each rung advertises the picture it delivers (one eye for a mono rung).
      videoSources: rungs.map((rung) => ({
        resolution: rung.height,
        height: rung.height,
        width: rung.width,
        url: access.hls(
          scene.id,
          rendition.id,
          rung.maxHeight,
          { ...stream, maxWidth: rung.maxWidth, maxBitrate: rung.maxBitrate, fps: rung.fps },
          grant
        ),
      })),
    });
    const preview = readySeekAssetUrl(rendition, 'preview');
    if (preview) video.videoPreview = access.resource(preview, 'preview.mp4');
    // videoThumbnail is DeoVR's low-resolution seek video. The sprite image is never sent here.
    const seekVideo = readySeekAssetUrl(rendition, 'seek_video');
    if (seekVideo) video.videoThumbnail = access.resource(seekVideo, 'seek.mp4');
  }

  const chapters = chaptersOf(markers);
  if (chapters.length > 0) {
    video.timeStamps = chapters.map((marker) => ({
      ts: Math.max(0, Math.floor(Number(marker.startMs) / 1000)),
      name: marker.title || 'Chapter',
    }));
    const skipIntro = skipIntroOf(chapters);
    if (skipIntro !== null) video.skipIntro = skipIntro;
  }

  const studio = (summary.studios || [])[0];
  if (studio?.id && studio.name) {
    video.paysite = { id: deovrNumericId(studio.id), name: studio.name, is3rdParty: true };
  }
  if (summary.performers?.length) {
    video.actors = summary.performers.map((performer) => ({
      id: deovrNumericId(performer.id),
      name: performer.name,
    }));
  }
  if (summary.tags?.length) {
    video.categories = summary.tags.map((tag) => ({
      tag: { id: deovrNumericId(tag.id), name: tag.name },
    }));
  }

  const scripts = sceneScripts(presentation, rendition);
  video.isScripted = scripts.length > 0;
  if (scripts.length > 0) {
    video.fleshlight = scripts.map((script) => ({
      title: scriptTitle(title, script.axis, script.index),
      url: access.funscript(scene.id, script.rendition.id, script.axis, stream, grant),
    }));
  }
  return video;
}

/**
 * Whether a Core scene list item may be listed for DeoVR: not when every presentation it has is
 * one DeoVR cannot show (a cubemap, or a right-eye-first fisheye frame; see deovrPlayback), so a
 * list never offers a scene that then answers 404. Core's frame formats decide; an item with only
 * projections (an older Core) is judged by them; an item with neither is listed.
 */
export function deovrListable(item) {
  const formats = Array.isArray(item?.presentationFormats) ? item.presentationFormats : [];
  if (formats.length > 0) return formats.some((format) => deovrCanShow(format));
  const projections = Array.isArray(item?.projections) ? item.projections : [];
  return (
    projections.length === 0 ||
    projections.some((projection) => lower(projection) !== 'cubemap_360')
  );
}

/**
 * DeoVR's short library entry for a Core scene list item: the four fields DeoVR documents for
 * large lists (thumbnailUrl, title, videoLength, video_url). DeoVR fetches video_url when the
 * scene is opened.
 */
export function toDeoVRLazyEntry(item, { access, baseUrl = '' } = {}) {
  const base = String(baseUrl || '').replace(/\/$/, '');
  return {
    title: item.title || `Scene ${item.id}`,
    videoLength: Math.floor(Number(item.durationMs || 0) / 1000),
    thumbnailUrl: deovrThumbnail(item, access),
    video_url: access.navigate(`${base}/deovr/video/${item.id}`),
  };
}

/** A library entry that opens another DeoVR list (a studio, a tag, the next page). */
export function toDeoVRListEntry({ title, url, image = null, access }) {
  return {
    title,
    thumbnailUrl: (image && access.resource(image, 'cover.jpg')) || access.icon(),
    video_url: access.navigate(url),
  };
}

/** DeoVR's multi-list JSON: named tabs of entries. */
export function buildDeoVRLibrary(tabs, authorized = '1') {
  return {
    authorized,
    scenes: tabs.map((tab) => ({ name: tab.name, list: tab.list })),
  };
}
