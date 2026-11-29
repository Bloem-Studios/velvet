import {
  PERFORMANCE_JOURNEY_TIMINGS_PATH,
  createJourneyTimingsBodyParser,
} from './performance-routes.js';
import {
  PERSONALIZATION_PIN_VERIFY_PATH,
  createPersonalizationPinBodyParser,
} from './personalization-pin-routes.js';

/**
 * Gateway routes whose bodies have a small cap: journey timings (16 KiB) and personalization PIN
 * verify (1 KiB). Call before the gateway's 10 MiB global JSON parser. Express matches these
 * paths case-insensitively, with a trailing slash and for every method, so each request that
 * names one of them is read by its own parser and never by the global one; an oversized or
 * malformed body is answered here (413/400) with the route's JSON error.
 *
 * Canonical requests then continue through the gateway as before: requireAuth, admission (the
 * PIN verify budget), the route's parser (a no-op on the body already read) and the gateway.
 * An alias still matches no gateway table entry, so it never reaches Velvet Server.
 */
export const mountOwnBodyParsers = (app) => {
  app.all(PERFORMANCE_JOURNEY_TIMINGS_PATH, ...createJourneyTimingsBodyParser());
  app.all(PERSONALIZATION_PIN_VERIFY_PATH, ...createPersonalizationPinBodyParser());
};
