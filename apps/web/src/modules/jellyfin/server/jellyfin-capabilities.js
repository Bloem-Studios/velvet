// A Jellyfin/Emby client's PlaybackInfo device profile as Velvet Core playback capabilities.

const DEFAULT_MAX_BITRATE = 40_000_000;

const splitValues = (value) =>
  String(value || '')
    .split(',')
    .map((item) => item.trim().toLowerCase())
    .filter(Boolean);

const uniqueValues = (values, fallback = []) => {
  const result = [...new Set(values.filter(Boolean))];
  return result.length > 0 ? result : fallback;
};

export function jellyfinCapabilities(body = {}) {
  const profile = body.DeviceProfile || body.deviceProfile || {};
  const directProfiles = profile.DirectPlayProfiles || profile.directPlayProfiles || [];
  const transcodeProfiles = profile.TranscodingProfiles || profile.transcodingProfiles || [];
  const containers = directProfiles.flatMap((item) =>
    splitValues(item.Container || item.container)
  );
  const videoCodecs = directProfiles.flatMap((item) =>
    splitValues(item.VideoCodec || item.videoCodec)
  );
  // The client also decodes the audio its transcoding profiles produce
  // (nearly always AAC), so Core can convert a track it cannot copy.
  const audioCodecs = [...directProfiles, ...transcodeProfiles].flatMap((item) =>
    splitValues(item.AudioCodec || item.audioCodec)
  );
  const subtitleFormats = (profile.SubtitleProfiles || profile.subtitleProfiles || []).flatMap(
    (item) => splitValues(item.Format || item.format)
  );
  const requestedBitrate = Number(body.MaxStreamingBitrate || body.maxStreamingBitrate || 0);
  const profileBitrate = Number(profile.MaxStreamingBitrate || profile.maxStreamingBitrate || 0);
  const bitrateValues = [requestedBitrate, profileBitrate].filter((value) => value > 0);
  return {
    containers: uniqueValues(containers, ['mp4', 'mkv', 'webm']),
    videoCodecs: uniqueValues(videoCodecs, ['h264', 'hevc', 'vp9', 'av1']),
    audioCodecs: uniqueValues(audioCodecs, ['aac', 'opus', 'ac3', 'eac3']),
    subtitleFormats: uniqueValues(subtitleFormats, ['webvtt', 'vtt']),
    hdrFormats: ['sdr', 'hdr10', 'hlg', 'dolby_vision'],
    maxWidth: Math.max(Number(profile.MaxWidth || profile.maxWidth || 0), 7680),
    maxHeight: Math.max(Number(profile.MaxHeight || profile.maxHeight || 0), 4320),
    maxBitrate: bitrateValues.length > 0 ? Math.min(...bitrateValues) : DEFAULT_MAX_BITRATE,
    projections: ['rectilinear', 'equirectangular', 'fisheye'],
    stereoLayouts: ['mono', 'side_by_side', 'top_bottom'],
    vrViewModes: ['immersive', 'viewport_2d', 'derived_2d'],
    preferredSourceIds: [],
    allowRemux: directProfiles.length > 0 || transcodeProfiles.length > 0,
    allowTranscode: transcodeProfiles.length > 0,
  };
}
