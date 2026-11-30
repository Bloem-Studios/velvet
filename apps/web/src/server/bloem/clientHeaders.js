// Bloem: the client details the gateway sends Core with a playback plan, for the play log.
//
// Bloem-Client-IP is req.ip: the client address after the gateway's trusted-proxy rules
// (client-address.js), IPv6 already folded to its /64. Bloem-Client-UA is the browser's
// User-Agent, cut to 512 characters. Both are built here from the gateway's own view and set
// only on routes flagged `bloemClient`; the gateway forwards request headers from an allowlist,
// so a browser's own Bloem-Client-* headers never reach Core. Core trusts these headers only
// from a configured gateway peer.

export const BLOEM_CLIENT_UA_MAX_LENGTH = 512;

export function setBloemClientHeaders(headers, request) {
  const ip = request?.ip;
  if (typeof ip === 'string' && ip.trim()) headers.set('Bloem-Client-IP', ip.trim());
  const userAgent = request?.headers?.['user-agent'];
  if (typeof userAgent === 'string' && userAgent.trim()) {
    try {
      headers.set('Bloem-Client-UA', userAgent.trim().slice(0, BLOEM_CLIENT_UA_MAX_LENGTH));
    } catch {
      // A value Headers refuses is dropped: the play log never blocks a playback plan.
    }
  }
}
