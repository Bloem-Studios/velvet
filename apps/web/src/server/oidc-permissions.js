const SESSION_PERMISSION_ALLOWLIST = new Set(['media:download']);

const permissionTokens = (value) => {
  if (typeof value === 'string') return value.split(/[\s,]+/).filter(Boolean);
  if (Array.isArray(value)) return value.flatMap(permissionTokens);
  return [];
};

const decodeJwtPayload = (token) => {
  if (typeof token !== 'string') return null;
  const parts = token.split('.');
  if (parts.length < 2) return null;
  try {
    const payload = JSON.parse(Buffer.from(parts[1], 'base64url').toString('utf8'));
    return typeof payload === 'object' && payload !== null ? payload : null;
  } catch {
    return null;
  }
};

export const extractSessionPermissions = (tokens) => {
  const claims = [
    decodeJwtPayload(tokens?.id_token),
    decodeJwtPayload(tokens?.access_token),
  ].filter(Boolean);
  const candidates = [tokens?.scope];
  for (const claim of claims) {
    candidates.push(claim.scope, claim.scp, claim.permissions, claim.authorities);
  }
  return [...new Set(candidates.flatMap(permissionTokens))]
    .filter((permission) => SESSION_PERMISSION_ALLOWLIST.has(permission))
    .sort();
};
