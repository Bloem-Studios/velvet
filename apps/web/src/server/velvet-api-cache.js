import crypto from 'node:crypto';

import { gatewayRouteFor } from './velvet-gateway-routes.js';

const GENERATION_KEY = 'velvet-api:v1:catalog-generation';
const CACHE_PREFIX = 'velvet-api:v1:catalog';
const DEFAULT_TTL_SECONDS = 15;
const DEFAULT_OPERATION_TIMEOUT_MS = 100;
const DEFAULT_CIRCUIT_BREAKER_MS = 1_000;

// Both questions are answered by the gateway route table entry the request matches; requests
// that match no published operation are neither cached nor treated as catalog writes.
export const isCacheableCatalogRead = (request) => {
  if (request.method !== 'GET') return false;
  const route = gatewayRouteFor(request);
  if (route?.cacheable !== true) return false;
  if (route.uncachedWith.length === 0) return true;
  const url = request.originalUrl ?? request.url ?? '';
  const query = new URLSearchParams(url.includes('?') ? url.slice(url.indexOf('?') + 1) : '');
  return !route.uncachedWith.some((name) => query.has(name));
};

export const invalidatesCatalogReads = (request, status) =>
  status >= 200 &&
  status < 300 &&
  request.method !== 'GET' &&
  request.method !== 'HEAD' &&
  gatewayRouteFor(request)?.invalidates === true;

const cacheIdentity = ({ generation, request, authorization }) => {
  const digest = crypto
    .createHash('sha256')
    .update(
      JSON.stringify([
        generation,
        request.originalUrl,
        request.headers?.accept || 'application/json',
        request.headers?.['velvet-device-class'] || 'web',
        authorization || 'anonymous',
      ])
    )
    .digest('hex');
  return `${CACHE_PREFIX}:${generation}:${digest}`;
};

const isCachedEnvelope = (value) =>
  value &&
  typeof value === 'object' &&
  Number.isInteger(value.status) &&
  typeof value.contentType === 'string' &&
  typeof value.bodyBase64 === 'string';

export const createVelvetApiCache = ({
  store,
  logger,
  ttlSeconds = DEFAULT_TTL_SECONDS,
  operationTimeoutMs = DEFAULT_OPERATION_TIMEOUT_MS,
  circuitBreakerMs = DEFAULT_CIRCUIT_BREAKER_MS,
} = {}) => {
  const pending = new Map();
  const enabled = Boolean(store) && Number.isFinite(ttlSeconds) && ttlSeconds > 0;
  let invalidationRequired = false;
  let invalidationPromise = null;
  let circuitOpenUntil = 0;

  const runStoreOperation = (operation, label) =>
    new Promise((resolve, reject) => {
      if (Date.now() < circuitOpenUntil) {
        reject(new Error('Redis cache circuit is open'));
        return;
      }
      const timeout = setTimeout(() => {
        circuitOpenUntil = Date.now() + circuitBreakerMs;
        reject(new Error(`${label} timed out`));
      }, operationTimeoutMs);
      let result;
      try {
        result = operation();
      } catch (error) {
        clearTimeout(timeout);
        reject(error);
        return;
      }
      Promise.resolve(result).then(
        (value) => {
          clearTimeout(timeout);
          resolve(value);
        },
        (error) => {
          clearTimeout(timeout);
          reject(error);
        }
      );
    });

  const advanceGeneration = async () => {
    try {
      if (typeof store.incr !== 'function') throw new Error('Redis INCR is unavailable');
      const next = await runStoreOperation(() => store.incr(GENERATION_KEY), 'Redis INCR');
      if (!Number.isSafeInteger(next) || next < 1) {
        throw new Error('Redis INCR did not return a generation');
      }
      invalidationRequired = false;
      return true;
    } catch (error) {
      logger?.warn?.('Velvet API cache invalidation failed', { error: error.message });
      return false;
    }
  };

  const recoverInvalidation = async () => {
    if (!invalidationRequired) return true;
    if (!invalidationPromise) {
      invalidationPromise = advanceGeneration().finally(() => {
        invalidationPromise = null;
      });
    }
    return invalidationPromise;
  };

  const readGeneration = async () => {
    if (!enabled) return 0;
    try {
      const value = Number(
        await runStoreOperation(
          () =>
            typeof store.getStrict === 'function'
              ? store.getStrict(GENERATION_KEY)
              : store.get(GENERATION_KEY),
          'Redis generation read'
        )
      );
      return Number.isSafeInteger(value) && value >= 0 ? value : 0;
    } catch (error) {
      logger?.warn?.('Velvet API cache generation read failed', { error: error.message });
      return null;
    }
  };

  const getOrLoad = async ({ request, authorization }, load) => {
    if (!enabled || !isCacheableCatalogRead(request)) return load();
    if (!(await recoverInvalidation())) return load();
    const generation = await readGeneration();
    if (generation === null) return load();
    const key = cacheIdentity({ generation, request, authorization });
    try {
      const cached = await runStoreOperation(
        () => (typeof store.getStrict === 'function' ? store.getStrict(key) : store.get(key)),
        'Redis cache read'
      );
      if (isCachedEnvelope(cached)) {
        return {
          status: cached.status,
          contentType: cached.contentType,
          body: Buffer.from(cached.bodyBase64, 'base64'),
        };
      }
    } catch (error) {
      logger?.warn?.('Velvet API cache read failed', { error: error.message });
    }

    if (pending.has(key)) return pending.get(key);
    const operation = (async () => {
      const envelope = await load();
      if (
        envelope.status >= 200 &&
        envelope.status < 300 &&
        envelope.contentType.toLowerCase().includes('application/json')
      ) {
        try {
          const stored = await runStoreOperation(
            () =>
              store.set(
                key,
                {
                  status: envelope.status,
                  contentType: envelope.contentType,
                  bodyBase64: envelope.body.toString('base64'),
                },
                ttlSeconds
              ),
            'Redis cache write'
          );
          if (stored === false) throw new Error('Redis cache write was not accepted');
        } catch (error) {
          logger?.warn?.('Velvet API cache write failed', { error: error.message });
        }
      }
      return envelope;
    })();
    pending.set(key, operation);
    try {
      return await operation;
    } finally {
      pending.delete(key);
    }
  };

  const invalidate = async () => {
    if (!enabled) return;
    invalidationRequired = true;
    await recoverInvalidation();
  };

  return { getOrLoad, invalidate };
};
