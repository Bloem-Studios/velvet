export const sanitizeBrowserReturnTo = (value: unknown): string => {
  if (typeof value !== 'string') {
    return '/';
  }

  let decoded: string;
  try {
    decoded = decodeURIComponent(value);
  } catch {
    return '/';
  }

  const hasUnsafeCharacter = [...decoded].some((character) => {
    const codePoint = character.codePointAt(0) ?? 0;
    return character === '\\' || codePoint <= 0x1f || codePoint === 0x7f;
  });
  if (!decoded.startsWith('/') || decoded.startsWith('//') || hasUnsafeCharacter) {
    return '/';
  }

  try {
    const trustedOrigin = 'https://velvet.invalid';
    const target = new URL(value, trustedOrigin);
    const pathname = target.pathname.toLowerCase();
    if (
      target.origin !== trustedOrigin ||
      pathname === '/login' ||
      pathname.startsWith('/login/') ||
      pathname === '/auth' ||
      pathname.startsWith('/auth/')
    ) {
      return '/';
    }

    return `${target.pathname}${target.search}${target.hash}`;
  } catch {
    return '/';
  }
};
