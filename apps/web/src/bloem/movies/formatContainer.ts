// Bloem: a container's familiar name for the movie page's file details. The server reports the
// probe's demuxer name, which lists every format the demuxer reads ("mov,mp4,m4a,3gp,3g2,mj2").

const NAMES: ReadonlyArray<[format: string, name: string]> = [
  ['mp4', 'MP4'],
  ['matroska', 'MKV'],
  ['webm', 'WebM'],
  ['avi', 'AVI'],
  ['mpegts', 'MPEG-TS'],
  ['mpeg', 'MPEG'],
  ['asf', 'WMV'],
  ['flv', 'FLV'],
  ['ogg', 'OGG'],
  ['mov', 'MOV'],
];

/** "mov,mp4,m4a,3gp,3g2,mj2" -> "MP4", "matroska,webm" -> "MKV", "avi" -> "AVI"; else the first
 * format uppercased; '' when unknown. */
export const formatContainer = (value: string | null | undefined): string => {
  const formats = (value ?? '')
    .toLowerCase()
    .split(',')
    .map((format) => format.trim())
    .filter(Boolean);
  if (formats.length === 0) return '';
  for (const [format, name] of NAMES) {
    if (formats.includes(format)) return name;
  }
  return formats[0].toUpperCase();
};
