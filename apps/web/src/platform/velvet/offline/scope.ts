export type OfflineScope = Readonly<{
  server: string;
  environment: 'production' | 'demo';
  account: string;
}>;
export function canonicalOfflineScope(scope: OfflineScope): OfflineScope {
  if (
    !scope ||
    typeof scope.server !== 'string' ||
    scope.server.length > 2048 ||
    typeof scope.account !== 'string' ||
    !scope.account.length ||
    scope.account.length > 2048 ||
    !['production', 'demo'].includes(scope.environment)
  )
    throw new Error('Invalid offline scope');
  const url = new URL(scope.server);
  if (
    !['https:', 'http:'].includes(url.protocol) ||
    url.username ||
    url.password ||
    url.search ||
    url.hash
  )
    throw new Error('Invalid offline scope');
  return Object.freeze({
    server: url.href.replace(/\/+$/, ''),
    environment: scope.environment,
    account: scope.account,
  });
}
export function offlineOperationID(): string {
  const random = crypto.getRandomValues(new Uint8Array(16));
  random[6] = (random[6] & 15) | 64;
  random[8] = (random[8] & 63) | 128;
  const hex = Array.from(random, (byte) => byte.toString(16).padStart(2, '0')).join('');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
