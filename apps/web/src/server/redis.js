import { createClient } from 'redis';
import crypto from 'crypto';

import logger from './logger.js';

// One server-side operation: logout/expiry and replacement generations cannot interleave
// between the comparison and SET/EXPIRE. An empty expected generation migrates an existing
// legacy record; it never permits creating a missing record.
const SESSION_WRITE_SCRIPT = `
local raw = redis.call('GET', KEYS[1])
if ARGV[1] == 'create' then
  if raw then return 0 end
else
  if not raw then return 0 end
  local current = cjson.decode(raw)
  local generation = current._sessionGeneration
  if ARGV[2] == '' then
    if generation ~= nil and generation ~= cjson.null then return 0 end
  elseif generation ~= ARGV[2] then
    return 0
  end
end
if ARGV[1] == 'touch' then
  return redis.call('EXPIRE', KEYS[1], ARGV[4])
end
redis.call('SET', KEYS[1], ARGV[3], 'EX', ARGV[4])
return 1
`;

export class RedisClient {
  constructor() {
    this.client = null;
    this.isConnected = false;
    this.redis_url = process.env.REDIS_URL || 'redis://localhost:6379';
    this.password = process.env.VALKEY_PASSWORD || null;
  }

  async connect() {
    try {
      const clientOptions = {
        url: this.redis_url,
        // node-redis 6 defaults to RESP3 (and with it Enterprise maintenance notifications).
        // Keep the RESP2 reply shapes the session store and caches were written against.
        RESP: 2,
        socket: {
          reconnectStrategy: (retries) => Math.min(retries * 50, 500),
        },
      };

      // Add password if configured (supports VALKEY_PASSWORD env var)
      if (this.password) {
        clientOptions.password = this.password;
      }

      this.client = createClient(clientOptions);

      this.client.on('error', (err) => {
        logger.error('Redis Client Error:', err);
        this.isConnected = false;
      });

      this.client.on('connect', () => {
        this.isConnected = true;
      });

      this.client.on('disconnect', () => {
        logger.error('❌ Disconnected from Valkey/Redis');
        this.isConnected = false;
      });

      await this.client.connect();
      this.isConnected = true;
      return this.client;
    } catch (error) {
      logger.error('Failed to connect to Valkey/Redis:', error.message);
      this.isConnected = false;
      throw error;
    }
  }

  generateCacheKey(prefix, data) {
    const hash = crypto
      .createHash('sha256')
      .update(JSON.stringify(data))
      .digest('hex')
      .substring(0, 16);
    return `${prefix}:${hash}`;
  }

  async get(key) {
    if (!this.isConnected || !this.client) return null;
    try {
      const result = await this.client.get(key);
      return result ? JSON.parse(result) : null;
    } catch (error) {
      logger.error('Redis GET error:', error.message);
      return null;
    }
  }

  async getStrict(key) {
    if (!this.isConnected || !this.client) throw new Error('Redis is not connected');
    const result = await this.client.get(key);
    return result ? JSON.parse(result) : null;
  }

  async set(key, value, ttl = 3600) {
    if (!this.isConnected || !this.client) return false;
    try {
      const serialized = JSON.stringify(value);
      if (ttl > 0) {
        await this.client.setEx(key, ttl, serialized);
      } else {
        await this.client.set(key, serialized);
      }
      return true;
    } catch (error) {
      logger.error('Redis SET error:', error.message);
      return false;
    }
  }

  async setSessionIfGeneration(key, generation, value, ttl) {
    if (!this.isConnected || !this.client) throw new Error('Redis is not connected');
    return (
      (await this.client.eval(SESSION_WRITE_SCRIPT, {
        keys: [key],
        arguments: [
          generation === undefined ? 'create' : 'set',
          generation ?? '',
          JSON.stringify(value),
          String(ttl),
        ],
      })) === 1
    );
  }

  async touchSessionIfGeneration(key, generation, ttl) {
    if (!this.isConnected || !this.client) throw new Error('Redis is not connected');
    return (
      (await this.client.eval(SESSION_WRITE_SCRIPT, {
        keys: [key],
        arguments: ['touch', generation ?? '', '', String(ttl)],
      })) === 1
    );
  }

  /**
   * Sets a raw string value with a TTL only when the key is absent, atomically (SET NX EX). True
   * when this call set it. Throws when the store fails, so callers can fail closed.
   */
  async setIfAbsent(key, value, ttlSeconds) {
    if (!this.isConnected || !this.client) throw new Error('Redis is not connected');
    const ttl = Math.max(1, Math.floor(ttlSeconds));
    return (await this.client.set(key, String(value), { NX: true, EX: ttl })) === 'OK';
  }

  /**
   * Deletes the key only while it still holds value: an optimistic transaction (WATCH, compare,
   * MULTI/DEL/EXEC) on a connection of its own, so a write by anyone else between the compare and
   * the delete aborts it. Used rarely (releasing a claim after a failed call), so the extra
   * connection is cheap. True when it was deleted.
   */
  async deleteIfEquals(key, value) {
    if (!this.isConnected || !this.client) return false;
    // A transaction connection must never reconnect or queue: a reconnect would silently drop the
    // WATCH. Any failure fails the release and leaves the claim to expire; never a wrong delete.
    const parentSocket = this.client.options?.socket ?? {};
    let isolated;
    try {
      isolated = this.client.duplicate({
        socket: { ...parentSocket, reconnectStrategy: false },
        disableOfflineQueue: true,
      });
      // duplicate() does not inherit the parent's listener; an unhandled 'error' would end the
      // process when the connection drops.
      isolated.on('error', (error) => {
        logger.error('Redis compare-and-delete connection error:', error?.message);
      });
      await isolated.connect();
      await isolated.sendCommand(['WATCH', key]);
      if ((await isolated.get(key)) !== String(value)) {
        await isolated.sendCommand(['UNWATCH']);
        return false;
      }
      await isolated.sendCommand(['MULTI']);
      await isolated.sendCommand(['DEL', key]);
      const committed = await isolated.sendCommand(['EXEC']);
      return Array.isArray(committed) && Number(committed[0]) === 1;
    } catch (error) {
      logger.error('Redis compare-and-delete error:', error?.message);
      return false;
    } finally {
      if (isolated) {
        try {
          if (isolated.isOpen) await isolated.close();
        } catch {
          // Closing a dropped connection can fail; destroy it instead.
        }
        try {
          if (isolated.isOpen) isolated.destroy();
        } catch {
          // Already closed.
        }
      }
    }
  }

  async getBuffer(key) {
    if (!this.isConnected || !this.client) return null;
    try {
      // For redis v4+, buffers are stored as base64 strings
      const result = await this.client.get(key);
      // Convert base64 string back to Buffer
      return result ? Buffer.from(result, 'base64') : null;
    } catch (error) {
      logger.error('Redis GETBUFFER error:', error.message);
      return null;
    }
  }

  async setBuffer(key, buffer, ttl = 3600) {
    if (!this.isConnected || !this.client) return false;
    try {
      // Convert Buffer to base64 string for storage (preserves binary data perfectly)
      const data = buffer.toString('base64');
      if (ttl > 0) {
        await this.client.setEx(key, ttl, data);
      } else {
        await this.client.set(key, data);
      }
      return true;
    } catch (error) {
      logger.error('Redis SETBUFFER error:', error.message);
      return false;
    }
  }

  async del(key) {
    if (!this.isConnected || !this.client) return false;
    try {
      await this.client.del(key);
      return true;
    } catch (error) {
      logger.error('Redis DEL error:', error.message);
      return false;
    }
  }

  // Refresh a key's TTL (express-session `touch`).
  async touch(key, ttl = 3600) {
    if (!this.isConnected || !this.client) return false;
    try {
      return Boolean(await this.client.expire(key, Math.max(1, Math.floor(ttl))));
    } catch (error) {
      logger.error('Redis EXPIRE error:', error.message);
      return false;
    }
  }

  async incr(key) {
    if (!this.isConnected || !this.client) return null;
    try {
      return await this.client.incr(key);
    } catch (error) {
      logger.error('Redis INCR error:', error.message);
      return null;
    }
  }

  // Like keys(), but an unreachable store or a failed scan rejects instead of returning [].
  async keysStrict(pattern) {
    if (!this.isConnected || !this.client) throw new Error('Redis is not connected');
    const results = [];
    // node-redis 5 yields one array of keys per SCAN reply.
    for await (const batch of this.client.scanIterator({ MATCH: pattern, COUNT: 100 })) {
      results.push(...batch);
    }
    return results;
  }

  async keys(pattern) {
    if (!this.isConnected || !this.client) return [];
    try {
      // Use SCAN instead of KEYS to avoid blocking Redis in production
      const results = [];
      for await (const batch of this.client.scanIterator({ MATCH: pattern, COUNT: 100 })) {
        results.push(...batch);
      }
      return results;
    } catch (error) {
      logger.error('Redis SCAN error:', error.message);
      return [];
    }
  }

  async flushPattern(pattern) {
    if (!this.isConnected || !this.client) return 0;
    try {
      let deleted = 0;
      // Use SCAN to find keys, then delete in batches
      const batch = [];
      for await (const key of this.client.scanIterator({ MATCH: pattern, COUNT: 100 })) {
        batch.push(key);
        if (batch.length >= 100) {
          await this.client.del(batch);
          deleted += batch.length;
          batch.length = 0;
        }
      }
      if (batch.length > 0) {
        await this.client.del(batch);
        deleted += batch.length;
      }
      return deleted;
    } catch (error) {
      logger.error('Redis FLUSHPATTERN error:', error.message);
      return 0;
    }
  }
}

const redisClient = new RedisClient();
export default redisClient;
