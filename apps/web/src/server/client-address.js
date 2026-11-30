import net from 'node:net';

import {
  DEFAULT_PROXY_SECRET_HEADER,
  displayHeaderName,
  isProxySecretHeader,
  proxySecretFromEnv,
  takeRequestHeader,
} from './proxy-secret.js';

// The gateway's one trust policy for client addresses and forwarded headers.
//
// These settings make one gateway trust (gatewayTrustFromEnv):
// - VELVET_WEB_BEHIND_PROXY=true: the direct TCP peer is one trusted reverse proxy, whatever its
//   address (Docker network addresses change). From it Web takes the rightmost X-Forwarded-For,
//   X-Forwarded-Proto and X-Forwarded-Host, the entries that proxy wrote, and no further hop.
// - VELVET_WEB_TRUSTED_PROXIES: listed addresses or CIDR prefixes. Alone, a peer in the list may
//   speak for the client. With behind-proxy, they are the CDN egress ranges (user -> CDN -> proxy ->
//   Web): X-Forwarded-For is walked left past listed hops, and the first unlisted one is the client.
// - Neither: no forwarded header is trusted; the client is the direct peer.
// - VELVET_WEB_PROXY_SECRET_FILE (or VELVET_WEB_PROXY_SECRET): the reverse proxy
//   proves each hop with a shared value in one request header (proxy-secret.js). A peer may then
//   speak for the client only on a request carrying it, and, when VELVET_WEB_TRUSTED_PROXIES is
//   set without behind-proxy, only from a listed address as well. With behind-proxy the list keeps
//   its CDN meaning. Every other request is served as from its direct peer. The value alone is
//   the supported setup behind a proxy on a shared network: neighbors on it cannot send it.
//
// The client address keys every per-client budget (sign-in, API browse and playback, the
// personalization PIN, media player sign-in, the hub tracker, CSP reports, the viewport beacon)
// and is sent to Velvet Server as Velvet-Device-Source. Hop counts are never trusted. IPv4-mapped
// addresses count as IPv4, and IPv6 addresses fold to their /64, as Velvet Server buckets them.
//
// applyGatewayTrust gives Express the same decision: req.ip is that client, and req.protocol,
// req.secure, req.host and req.hostname take the trusted peer's own (rightmost) X-Forwarded-Proto
// and X-Forwarded-Host. Nothing else in Web reads X-Forwarded-* (trust-policy-guard.node.test.js).

const LIST_ERROR = 'VELVET_WEB_TRUSTED_PROXIES must list IP addresses or CIDR prefixes';
// A prefix length is 1 or more, written without leading zeros: "/0" or "/00" would trust every peer.
const PREFIX_LENGTH = /^[1-9]\d{0,2}$/;
// The IPv4-mapped block ::ffff:0:0/96. A mapped CIDR keeps only the bits after it.
const MAPPED_PREFIX_BITS = 96;

const ipv6Groups = (address) => {
  const [head, tail = null] = address.split('::');
  const parts = (text) =>
    text === '' || text === null
      ? []
      : text.split(':').flatMap((part) => {
          if (!part.includes('.')) return [part];
          // An embedded IPv4 tail is the last two groups.
          const [a, b, c, d] = part.split('.').map(Number);
          return [((a << 8) | b).toString(16), ((c << 8) | d).toString(16)];
        });
  const front = parts(head);
  const back = tail === null ? [] : parts(tail);
  const missing = 8 - front.length - back.length;
  return [...front, ...Array(Math.max(missing, 0)).fill('0'), ...back];
};

// The IPv4 address an IPv4-mapped IPv6 address (::ffff:a.b.c.d, in any spelling) stands for.
const mappedIPv4 = (value) => {
  const address = value.split('%', 1)[0];
  if (!net.isIPv6(address)) return null;
  const groups = ipv6Groups(address).map((group) => parseInt(group, 16));
  if (groups.length !== 8 || groups.slice(0, 5).some(Boolean) || groups[5] !== 0xffff) return null;
  return [groups[6] >> 8, groups[6] & 0xff, groups[7] >> 8, groups[7] & 0xff].join('.');
};

const unmapped = (address) => {
  const value = String(address ?? '').trim();
  return mappedIPv4(value) ?? value;
};

/** The budget key of one address: IPv4 as is, IPv6 as its /64, anything else as 'unknown'. */
export const clientBudgetAddress = (address) => {
  const value = unmapped(address);
  if (net.isIPv4(value)) return value;
  if (net.isIPv6(value)) {
    const prefix = ipv6Groups(value.split('%', 1)[0])
      .slice(0, 4)
      .map((group) => parseInt(group, 16).toString(16));
    return `${prefix.join(':')}::/64`;
  }
  return 'unknown';
};

/**
 * Parses VELVET_WEB_TRUSTED_PROXIES: comma- or space-separated IP addresses or CIDR prefixes.
 * Throws on anything else, so a mistyped list fails startup instead of trusting nothing silently,
 * and on a /0 (or zero-padded) prefix, which would trust every peer. An IPv4-mapped entry is the
 * IPv4 entry it maps (::ffff:10.0.0.0/104 is 10.0.0.0/8).
 */
export const parseTrustedProxies = (value = '') => {
  const list = new net.BlockList();
  for (const entry of String(value)
    .split(/[\s,]+/)
    .filter(Boolean)) {
    const [address, bits, extra] = entry.split('/');
    if (extra !== undefined || (bits !== undefined && !PREFIX_LENGTH.test(bits)))
      throw new Error(LIST_ERROR);
    let prefix = bits === undefined ? null : Number(bits);
    let plain = address;
    let family = net.isIPv4(address) ? 'ipv4' : net.isIPv6(address) ? 'ipv6' : null;
    const mapped = family === 'ipv6' ? mappedIPv4(address) : null;
    if (mapped) {
      // A mapped prefix of /96 or shorter would reach beyond the IPv4 address it names.
      if (prefix !== null && prefix <= MAPPED_PREFIX_BITS) throw new Error(LIST_ERROR);
      plain = mapped;
      family = 'ipv4';
      if (prefix !== null) prefix -= MAPPED_PREFIX_BITS;
    }
    if (!family || (prefix !== null && prefix > (family === 'ipv4' ? 32 : 128)))
      throw new Error(LIST_ERROR);
    if (prefix === null) list.addAddress(plain, family);
    else list.addSubnet(plain, prefix, family);
  }
  return list;
};

const trusted = (list, address) => {
  const value = unmapped(address);
  const family = net.isIPv4(value) ? 'ipv4' : net.isIPv6(value) ? 'ipv6' : null;
  return Boolean(family && list.check(value, family));
};

const BEHIND_PROXY_ON = new Set(['true', '1', 'yes']);
const BEHIND_PROXY_ERROR =
  'VELVET_WEB_BEHIND_PROXY must be true, 1 or yes, or be left unset when no proxy is in front';

/** Parses VELVET_WEB_BEHIND_PROXY: true/1/yes turn it on, unset or blank leave it off. */
export const parseBehindProxy = (value) => {
  const text = String(value ?? '')
    .trim()
    .toLowerCase();
  if (text === '') return false;
  if (BEHIND_PROXY_ON.has(text)) return true;
  // Never the value itself: it reaches the startup log.
  throw new Error(BEHIND_PROXY_ERROR);
};

const NO_TRUST = Object.freeze({
  behindProxy: false,
  ranges: null,
  rangeCount: 0,
  proxySecret: null,
});

const listTrust = (ranges) =>
  Object.freeze({ behindProxy: false, ranges, rangeCount: ranges.rules.length, proxySecret: null });

/**
 * The gateway trust from the environment: VELVET_WEB_BEHIND_PROXY, VELVET_WEB_TRUSTED_PROXIES and
 * the proxy hop (VELVET_WEB_PROXY_SECRET_FILE or VELVET_WEB_PROXY_SECRET, and
 * VELVET_WEB_PROXY_SECRET_HEADER; proxy-secret.js). Throws on an invalid value of any, so a
 * mistyped or weak setting fails startup. `readFile` reads the hop file (tests pass their own).
 */
export const gatewayTrustFromEnv = (env = process.env, { readFile } = {}) => {
  const ranges = parseTrustedProxies(env.VELVET_WEB_TRUSTED_PROXIES ?? '');
  const behindProxy = parseBehindProxy(env.VELVET_WEB_BEHIND_PROXY);
  return Object.freeze({
    behindProxy,
    ranges,
    rangeCount: ranges.rules.length,
    proxySecret: proxySecretFromEnv(env, {
      ...(readFile ? { readFile } : {}),
      reservedHeader: (name) => FORWARDED_HEADER.test(name),
    }),
  });
};

// A gateway trust, or a bare parsed list (list-only), or nothing.
const gatewayTrustOf = (trust) => {
  if (!trust) return NO_TRUST;
  if (trust instanceof net.BlockList) return listTrust(trust);
  return trust;
};

const isListed = (ranges, address) => Boolean(ranges) && trusted(ranges, address);

// Whether the address alone qualifies the direct peer. With a proxy hop value and no
// behind-proxy, a configured list pins the peer; an empty one leaves the value to decide alone.
const peerAddressQualifies = (trust, peer) => {
  if (trust.behindProxy) return true;
  if (trust.proxySecret && trust.rangeCount === 0) return true;
  return isListed(trust.ranges, peer);
};

// The one decision: whether the request's direct peer may speak for the client. With a proxy hop
// value configured, the request must carry it (checked, and the header removed, once per request).
const peerSpeaksForClient = (trust, request) => {
  if (trust.proxySecret && !trust.proxySecret.verified(request)) return false;
  return peerAddressQualifies(trust, request?.socket?.remoteAddress ?? '');
};

/**
 * Whether a direct peer address may speak for a client under the gateway trust (or a parsed
 * list), before the proxy hop value: with one configured, each request must carry it too.
 */
export const isTrustedProxy = (trust, address) =>
  peerAddressQualifies(gatewayTrustOf(trust), address);

/**
 * Removes the proxy hop header (the configured name, or X-Velvet-Proxy-Secret without a value)
 * from a request before anything else reads it, and records whether it carried the value. Called
 * by the first middleware applyGatewayTrust installs, and by clientAddressKey for requests that
 * bypass Express (WebSocket upgrades), so no route, log line or upstream request ever sees it.
 */
export const takeProxySecret = (request, trust) => {
  const policy = gatewayTrustOf(trust);
  if (policy.proxySecret) return policy.proxySecret.verified(request);
  takeRequestHeader(request, DEFAULT_PROXY_SECRET_HEADER);
  return false;
};

const headerEntries = (header) =>
  (Array.isArray(header) ? header.join(',') : String(header ?? ''))
    .split(',')
    .map((entry) => entry.trim())
    .filter(Boolean);

// The one walk. The client address as written is the direct peer, or, when it may speak for the
// client, the rightmost X-Forwarded-For hop that is not a listed range. A malformed hop (a port,
// brackets, a name) ends the walk at the peer: nothing at or left of it is trustworthy. `chain` is
// that client followed by the listed hops after it, in header order (Express's req.ips), and
// empty when the client is the peer.
const walkClient = (request, trust) => {
  const peer = request.socket?.remoteAddress ?? '';
  if (!peerSpeaksForClient(trust, request)) return { client: peer, chain: [] };
  const hops = headerEntries(request.headers?.['x-forwarded-for']);
  for (let index = hops.length - 1; index >= 0; index -= 1) {
    const hop = unmapped(hops[index]);
    if (!net.isIP(hop)) break;
    if (!isListed(trust.ranges, hop)) return { client: hops[index], chain: hops.slice(index) };
  }
  return { client: peer, chain: [] };
};

/** The budget key for a request: its direct peer, or the forwarded client the trust allows. */
export const clientAddressKey = (request, trust) => {
  const policy = gatewayTrustOf(trust);
  // A request outside Express (a WebSocket upgrade) loses the hop header here too.
  takeProxySecret(request, policy);
  return clientBudgetAddress(walkClient(request, policy).client);
};

// Traefik sends ws/wss on a WebSocket upgrade: they mean http/https.
const FORWARDED_PROTOCOLS = new Map([
  ['http', 'http'],
  ['https', 'https'],
  ['ws', 'http'],
  ['wss', 'https'],
]);
// A host name or IP literal with an optional port: nothing a header could smuggle more into.
const FORWARDED_HOST = /^(?:[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*|\[[0-9A-Fa-f:.]+\])(?::\d{1,5})?$/;

const defineRequestGetter = (app, name, get) =>
  Object.defineProperty(app.request, name, { configurable: true, enumerable: true, get });

/**
 * Applies the gateway trust (or a parsed list) to an Express app. req.protocol (and so req.secure)
 * and req.host (and so req.hostname) take a trusted peer's own, rightmost X-Forwarded-Proto and
 * X-Forwarded-Host: Express would take the leftmost, which the client writes when a proxy appends.
 * From any other peer, and with neither setting, they are the socket's protocol and the Host
 * header.
 *
 * `trust proxy` trusts the direct peer when behind-proxy is on or it is listed, and further hops
 * only when listed. Behind the proxy, req.ip and req.ips come from the same walk as
 * clientAddressKey. List-only (and neither setting) leaves them to Express under that function,
 * exactly as before (fixtures/list-only-trust.json); the rate-limit key never reads them.
 *
 * With a proxy hop value (proxy-secret.js) Express cannot see the request in `trust proxy`, so it
 * trusts nothing and req.ip and req.ips come from the walk, which checks the value. Either way
 * the first middleware this installs removes the hop header from every request.
 */
export const applyGatewayTrust = (app, trust) => {
  const policy = gatewayTrustOf(trust);
  const fromTrustedPeer = (request) => peerSpeaksForClient(policy, request);
  app.set('trust proxy', (address, hop) =>
    policy.proxySecret
      ? false
      : (hop === 0 && policy.behindProxy) || isListed(policy.ranges, address)
  );
  app.use((request, _response, next) => {
    takeProxySecret(request, policy);
    next();
  });
  if (policy.behindProxy || policy.proxySecret) {
    defineRequestGetter(app, 'ip', function ip() {
      return walkClient(this, policy).client;
    });
    defineRequestGetter(app, 'ips', function ips() {
      return walkClient(this, policy).chain;
    });
  }
  defineRequestGetter(app, 'protocol', function protocol() {
    const own = this.socket?.encrypted ? 'https' : 'http';
    if (!fromTrustedPeer(this)) return own;
    const forwarded = String(headerEntries(this.headers['x-forwarded-proto']).at(-1) ?? '');
    return FORWARDED_PROTOCOLS.get(forwarded.toLowerCase()) ?? own;
  });
  defineRequestGetter(app, 'host', function host() {
    const own = this.get('Host') || undefined;
    if (!fromTrustedPeer(this)) return own;
    const forwarded = headerEntries(this.headers['x-forwarded-host']).at(-1) ?? '';
    return FORWARDED_HOST.test(forwarded) ? forwarded : own;
  });
  return app;
};

// Repeated wherever behind-proxy is described: the mode is safe only under this condition.
const BEHIND_PROXY_SAFETY =
  "Safe only while Web's port is reachable only by the proxy: every direct peer is trusted as " +
  'the proxy, so anyone else who can connect chooses their own client address.';

const plural = (count, noun) => `${count} listed ${noun}${count === 1 ? '' : 's'}`;

// Worded so the structured logger's redaction (a "secret" before a space, colon or equals sign)
// leaves the line intact: the header name is always followed by punctuation.
const describeProxyHop = (policy) => {
  const header = displayHeaderName(policy.proxySecret.header);
  const gate =
    'Gateway trust: forwarded headers only on requests carrying the reverse proxy hop value ' +
    `(header ${header}, from VELVET_WEB_PROXY_SECRET_FILE or VELVET_WEB_PROXY_SECRET)`;
  const rest =
    'Any other request is served as from its direct peer, and the header is removed from every ' +
    'request before it is logged or forwarded.';
  if (policy.behindProxy && policy.rangeCount > 0) {
    return (
      `${gate}, from any direct peer (VELVET_WEB_BEHIND_PROXY), with ` +
      `${plural(policy.rangeCount, 'range')} walked as CDN hops (VELVET_WEB_TRUSTED_PROXIES). ${rest}`
    );
  }
  if (policy.rangeCount > 0 && !policy.behindProxy) {
    return (
      `${gate}, and only from ${plural(policy.rangeCount, 'range')} ` +
      `(VELVET_WEB_TRUSTED_PROXIES). ${rest}`
    );
  }
  return (
    `${gate}, from any direct peer. The client is the rightmost X-Forwarded-For entry; protocol ` +
    `and host are the rightmost X-Forwarded-Proto and X-Forwarded-Host. ${rest}`
  );
};

/** The startup line naming the trust mode. Configuration only: never an address or a header value. */
export const describeGatewayTrust = (trust) => {
  const policy = gatewayTrustOf(trust);
  if (policy.proxySecret) return describeProxyHop(policy);
  if (policy.behindProxy && policy.rangeCount > 0) {
    return (
      'Gateway trust: behind one reverse proxy (VELVET_WEB_BEHIND_PROXY), plus ' +
      `${plural(policy.rangeCount, 'range')} walked as CDN hops (VELVET_WEB_TRUSTED_PROXIES). ` +
      'The client is the first unlisted X-Forwarded-For hop; protocol and host are the ' +
      "proxy's rightmost X-Forwarded-Proto and X-Forwarded-Host. " +
      BEHIND_PROXY_SAFETY
    );
  }
  if (policy.behindProxy) {
    return (
      'Gateway trust: behind one reverse proxy (VELVET_WEB_BEHIND_PROXY). Client, protocol and ' +
      "host are the direct peer's rightmost X-Forwarded-For, X-Forwarded-Proto and " +
      'X-Forwarded-Host. ' +
      BEHIND_PROXY_SAFETY
    );
  }
  if (policy.rangeCount > 0) {
    return (
      `Gateway trust: forwarded headers only from ${plural(policy.rangeCount, 'range')} ` +
      '(VELVET_WEB_TRUSTED_PROXIES).'
    );
  }
  return (
    'Gateway trust: no forwarded headers are trusted (VELVET_WEB_BEHIND_PROXY and ' +
    'VELVET_WEB_TRUSTED_PROXIES unset); clients are keyed on the direct peer.'
  );
};

// Loopback, private, carrier-grade NAT (overlay VPNs), link-local and unique-local ranges:
// where a reverse proxy normally reaches Web from.
const PRIVATE_PEERS = (() => {
  const list = new net.BlockList();
  for (const [address, prefix] of [
    ['127.0.0.0', 8],
    ['10.0.0.0', 8],
    ['172.16.0.0', 12],
    ['192.168.0.0', 16],
    ['100.64.0.0', 10],
    ['169.254.0.0', 16],
  ]) {
    list.addSubnet(address, prefix, 'ipv4');
  }
  list.addAddress('::1', 'ipv6');
  list.addSubnet('fc00::', 7, 'ipv6');
  list.addSubnet('fe80::', 10, 'ipv6');
  return list;
})();

const PUBLIC_PEER_WARNING =
  'VELVET_WEB_BEHIND_PROXY is on, but a request reached Web directly from a public address. ' +
  "Behind-proxy is safe only when Web's port is reachable solely through the reverse proxy: do " +
  "not publish it, or bind it to 127.0.0.1 or the proxy's network. (Logged once.)";

/**
 * Middleware that warns once, in behind-proxy mode, when a request arrives straight from a public
 * (non-private, non-loopback) peer: usually Web's port published past the proxy. Private peers are
 * trusted silently; only the deployment can keep them out (deploy/compose/README.md). `observe(request)`
 * runs the same once-only check for requests outside Express, such as WebSocket upgrades. The
 * warning names no address and no header.
 */
export const publicPeerWarning = (trust, warn) => {
  const policy = gatewayTrustOf(trust);
  let warned = false;
  const observe = (request) => {
    // With a proxy hop value a peer that reaches Web directly cannot speak for a client.
    if (!policy.behindProxy || policy.proxySecret || warned) return;
    const peer = unmapped(request?.socket?.remoteAddress);
    if (net.isIP(peer) && !trusted(PRIVATE_PEERS, peer)) {
      warned = true;
      warn(PUBLIC_PEER_WARNING);
    }
  };
  const middleware = (request, _response, next) => {
    observe(request);
    next();
  };
  middleware.observe = observe;
  return middleware;
};

const FORWARDED_HEADER = /^(?:x-forwarded-.*|forwarded)$/i;

/**
 * A copy of a header object without X-Forwarded-*, Forwarded and the proxy hop header. Code that
 * copies a whole request header bag (a proxy passing headers on) goes through this, so a client's
 * forwarded headers never travel past the gateway, where only this module reads them
 * (trust-policy-guard.node.test.js), and the hop value never leaves Web even if a request skipped
 * the middleware that removes it.
 */
export const withoutForwardedHeaders = (headers) =>
  Object.fromEntries(
    Object.entries(headers ?? {}).filter(
      ([name]) => !FORWARDED_HEADER.test(name) && !isProxySecretHeader(name)
    )
  );

const RETIRED_TRUST_PROXY = 'VELVET_WEB_TRUST_PROXY';

/**
 * VELVET_WEB_TRUST_PROXY (a hop count, used briefly) is no longer read. Named at
 * startup, never its value, with the setting that replaces it.
 */
export const retiredTrustProxyWarning = (env) =>
  typeof env[RETIRED_TRUST_PROXY] === 'string' && env[RETIRED_TRUST_PROXY].trim() !== ''
    ? `${RETIRED_TRUST_PROXY} is set but Web no longer reads it. Behind a reverse proxy, set ` +
      "VELVET_WEB_BEHIND_PROXY=true instead (and list a CDN's egress ranges in " +
      `VELVET_WEB_TRUSTED_PROXIES if one sits in front), then remove ${RETIRED_TRUST_PROXY}.`
    : null;
