// Utilities for generating video thumbnail VTT files for scrubbing

/**
 * Generate a VTT file URL for video thumbnails using individual screenshot requests.
 * This creates timeline thumbnails for player scrubbing.
 */
export function generateThumbnailsVtt(sceneId: string, duration: number): string {
  if (!sceneId || !duration || duration <= 0) return '';

  // Generate thumbnails every 10 seconds
  const interval = 10;
  const thumbnailCount = Math.ceil(duration / interval);

  // Create VTT content
  let vttContent = 'WEBVTT\n\n';

  for (let i = 0; i < thumbnailCount; i++) {
    const startTime = i * interval;
    const endTime = Math.min((i + 1) * interval, duration);

    // Format time as HH:MM:SS.mmm
    const formatTime = (seconds: number): string => {
      const h = Math.floor(seconds / 3600);
      const m = Math.floor((seconds % 3600) / 60);
      const s = Math.floor(seconds % 60);
      const ms = Math.floor((seconds % 1) * 1000);
      return `${h.toString().padStart(2, '0')}:${m.toString().padStart(2, '0')}:${s.toString().padStart(2, '0')}.${ms.toString().padStart(3, '0')}`;
    };

    const start = formatTime(startTime);
    const end = formatTime(endTime);

    // Use Stash's screenshot API at specific timestamps
    // Based on the media proxy pattern: /media/scene/{id}/screenshot?t={seconds}
    const thumbnailUrl = `/media/scene/${sceneId}/screenshot?t=${startTime}`;

    vttContent += `${start} --> ${end}\n`;
    vttContent += `${thumbnailUrl}\n\n`;
  }

  // Convert to blob URL
  const blob = new Blob([vttContent], { type: 'text/vtt' });
  return URL.createObjectURL(blob);
}

/**
 * Generate a simple VTT file with poster image as fallback
 * Used when duration is unknown or scene doesn't support timeline thumbnails
 */
export function generateFallbackThumbnailsVtt(posterUrl: string): string {
  if (!posterUrl) return '';

  const vttContent = `WEBVTT

00:00:00.000 --> 99:59:59.999
${posterUrl}
`;

  const blob = new Blob([vttContent], { type: 'text/vtt' });
  return URL.createObjectURL(blob);
}

/**
 * Generate a VTT file for sprite thumbnails based on Stash's sprite system.
 * Uses standard sprite coordinates: url#xywh=x,y,w,h.
 * Works with proxy architecture by accepting already-proxied sprite URLs
 */
export function generateSpriteVtt(spriteUrl: string, duration: number): string {
  if (!spriteUrl || !duration || duration <= 0) return '';

  // Stash's default sprite configuration
  const thumbnailWidth = 160;
  const thumbnailHeight = 90;
  const columns = 10; // Stash default columns per row
  const interval = 10; // 10 second intervals

  const thumbnailCount = Math.ceil(duration / interval);

  // Create VTT content with sprite coordinates
  let vttContent = 'WEBVTT\n\n';

  for (let i = 0; i < thumbnailCount; i++) {
    const startTime = i * interval;
    const endTime = Math.min((i + 1) * interval, duration);

    // Format time as HH:MM:SS.mmm
    const formatTime = (seconds: number): string => {
      const h = Math.floor(seconds / 3600);
      const m = Math.floor((seconds % 3600) / 60);
      const s = Math.floor(seconds % 60);
      const ms = Math.floor((seconds % 1) * 1000);
      return `${h.toString().padStart(2, '0')}:${m.toString().padStart(2, '0')}:${s.toString().padStart(2, '0')}.${ms.toString().padStart(3, '0')}`;
    };

    const start = formatTime(startTime);
    const end = formatTime(endTime);

    // Calculate sprite position in grid
    const column = i % columns;
    const row = Math.floor(i / columns);

    // Calculate pixel coordinates
    const x = column * thumbnailWidth;
    const y = row * thumbnailHeight;

    // VTT format with sprite coordinates: URL#xywh=x,y,w,h
    const spriteCoordinates = `${spriteUrl}#xywh=${x},${y},${thumbnailWidth},${thumbnailHeight}`;

    vttContent += `${start} --> ${end}\n`;
    vttContent += `${spriteCoordinates}\n\n`;
  }

  // Convert to blob URL
  const blob = new Blob([vttContent], { type: 'text/vtt' });
  return URL.createObjectURL(blob);
}

/**
 * Generate VTT using Stash's sprite image through proxy
 * This creates a proper sprite-based VTT file using the proxied sprite URL
 */
export function generateProxySpritevtt(sceneId: string, duration: number): string {
  if (!sceneId || !duration || duration <= 0) return '';

  // Use the proxy sprite URL pattern
  const spriteUrl = `/media/scene/${sceneId}_sprite.jpg`;
  return generateSpriteVtt(spriteUrl, duration);
}

export function rewriteThumbnailSpriteUrls(vttContent: string, spriteBasePath = '/media/scene/') {
  if (!vttContent) return '';

  return vttContent.replace(
    /(^|\n)(?!https?:\/\/|\/media\/scene\/)([a-f0-9_]+_sprite\.jpg#xywh=[^\n]+)/gi,
    (_, prefix, spriteRef) => `${prefix}${spriteBasePath}${spriteRef}`
  );
}

export function createBlobVttUrl(vttContent: string): string {
  if (!vttContent) return '';
  const blob = new Blob([vttContent], { type: 'text/vtt' });
  return URL.createObjectURL(blob);
}

/**
 * Clean up blob URLs to prevent memory leaks
 */
export function revokeThumbnailsVtt(vttUrl: string) {
  if (vttUrl && vttUrl.startsWith('blob:')) {
    URL.revokeObjectURL(vttUrl);
  }
}
