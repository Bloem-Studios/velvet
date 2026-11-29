const STASH_SCENE_SEGMENT_PATH_PATTERN = /^\/scene\/\d+\/stream\.m3u8\/.+/;

const stripApiKeyQueryParam = (line, extraQueryParams = {}) => {
  const [pathPart, queryPart] = line.split('?');
  const params = new URLSearchParams(queryPart || '');
  params.delete('apikey');

  Object.entries(extraQueryParams).forEach(([key, value]) => {
    if (key === 'apikey' || typeof value !== 'string' || params.has(key)) {
      return;
    }

    params.set(key, value);
  });

  const nextQuery = params.toString();

  return nextQuery ? `${pathPart}?${nextQuery}` : pathPart;
};

export const HLS_SCENE_MEDIA_PATH_PATTERN = /^\/scene\/(\d+)\/stream\.m3u8(?:\/.+\.ts)?$/;

export function getHlsSceneId(mediaPath) {
  if (typeof mediaPath !== 'string') {
    return null;
  }

  return mediaPath.match(HLS_SCENE_MEDIA_PATH_PATTERN)?.[1] || null;
}

export function hasUnsafeSceneFilePath(filePath) {
  return (
    typeof filePath !== 'string' ||
    !filePath.trim() ||
    filePath.includes('\0') ||
    /(^|[\\/])\.\.([\\/]|$)/.test(filePath) ||
    /^[a-z]+:/i.test(filePath)
  );
}

export function appendSafeMediaQueryParams(url, query, validatedFilePath = null) {
  Object.entries(query || {}).forEach(([key, value]) => {
    if (key === 'apikey' || value === undefined) {
      return;
    }

    if (key === 'path') {
      if (validatedFilePath) {
        url.searchParams.set('path', validatedFilePath);
      }
      return;
    }

    if (Array.isArray(value)) {
      value.forEach((entry) => {
        if (typeof entry === 'string') {
          url.searchParams.append(key, entry);
        }
      });
      return;
    }

    if (typeof value === 'string') {
      url.searchParams.set(key, value);
    }
  });
}

export function rewriteProxyHlsManifest(manifestText, extraSegmentQueryParams = {}) {
  if (typeof manifestText !== 'string' || manifestText.length === 0) {
    return manifestText;
  }

  return manifestText
    .split('\n')
    .map((line) => {
      if (!STASH_SCENE_SEGMENT_PATH_PATTERN.test(line)) {
        return line;
      }

      return stripApiKeyQueryParam(`/media${line}`, extraSegmentQueryParams);
    })
    .join('\n');
}
