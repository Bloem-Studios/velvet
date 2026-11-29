// Where hls.js starts loading a Velvet playback stream, in seconds of scene time.
//
// A transcode that starts later lists gap segments from 0 to its start. hls.js honours the
// playlist's EXT-X-START only with startPosition -1, and starting at 0 walks the gaps (about one
// second per two-second gap), so the start is passed explicitly. A stream from the beginning
// starts at 0: its playlist is EVENT while it encodes, and -1 would start at the live edge.
export const hlsStartPosition = (streamStart: number | undefined): number =>
  typeof streamStart === 'number' && Number.isFinite(streamStart) && streamStart > 0
    ? streamStart
    : 0;
