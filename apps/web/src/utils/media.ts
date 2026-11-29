// Helper to convert absolute URLs to proxy paths
export const getProxyPath = (path: string | null | undefined): string | null => {
  if (!path || typeof path !== 'string') return null;

  // Handle empty strings or just numeric IDs (invalid paths)
  if (path.trim() === '' || /^\d+$/.test(path.trim())) {
    return null;
  }

  // Check if this looks like just a scene/performer/studio ID
  if (/^(scene|performer|studio)\/\d+$/.test(path)) {
    return null;
  }

  if (path.startsWith('http')) {
    // Extract the path part from absolute URL, but remove apikey parameter for security
    const url = new URL(path);
    // Remove apikey from query parameters for security
    const searchParams = new URLSearchParams(url.search);
    searchParams.delete('apikey');
    const cleanSearch = searchParams.toString();
    const fullPath = url.pathname;

    // Ensure the path is valid (not just a scene ID)
    if (
      fullPath === '' ||
      /^\/\d+$/.test(fullPath) ||
      fullPath === '/' ||
      /^\/(scene|performer|studio)\/\d+$/.test(fullPath)
    ) {
      return null;
    }

    const proxyUrl = `/media${fullPath}${cleanSearch ? `?${cleanSearch}` : ''}`;
    return proxyUrl;
  }

  // Handle relative paths - ensure they're valid
  const cleanPath = path.startsWith('/') ? path : `/${path}`;

  // Check for invalid patterns
  if (
    /^\/\d+$/.test(cleanPath) ||
    cleanPath === '/' ||
    /^\/(scene|performer|studio)\/\d+$/.test(cleanPath)
  ) {
    return null;
  }

  // Don't double-prefix if path already has /media
  if (cleanPath.startsWith('/media/')) {
    return cleanPath;
  }

  // Authorized Velvet resources are already same-origin and must never be rewritten as Stash media.
  if (cleanPath.startsWith('/api/v1/')) {
    return cleanPath;
  }

  const proxyUrl = `/media${cleanPath}`;
  return proxyUrl;
};
