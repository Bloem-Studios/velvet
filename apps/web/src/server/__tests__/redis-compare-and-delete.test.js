// @vitest-environment node
import net from 'node:net';
import { once } from 'node:events';

import { afterEach, describe, expect, it, vi } from 'vitest';

import { RedisClient } from '../redis.js';

// A minimal RESP server: answers the connection handshake and the commands a compare-and-delete
// sends, holds one key, and drops the connection when it receives `dropOn` on a transaction
// (duplicated) connection, as a Valkey restart or a network cut would.
const startFakeValkey = async ({ dropOn, value }) => {
  const sockets = new Set();
  const received = [];
  const server = net.createServer((socket) => {
    sockets.add(socket);
    socket.on('close', () => sockets.delete(socket));
    socket.on('error', () => {});
    let buffer = Buffer.alloc(0);
    let sawWatch = false;
    socket.on('data', (chunk) => {
      buffer = Buffer.concat([buffer, chunk]);
      for (;;) {
        const parsed = parseCommand(buffer);
        if (!parsed) return;
        buffer = buffer.subarray(parsed.length);
        const [name, ...args] = parsed.command;
        const command = name.toUpperCase();
        received.push(command);
        if (command === 'WATCH') sawWatch = true;
        if (sawWatch && command === dropOn) {
          socket.destroy();
          return;
        }
        if (command === 'GET') {
          socket.write(args[0] === 'claim-key' ? `$${value.length}\r\n${value}\r\n` : '$-1\r\n');
        } else if (command === 'DEL') {
          socket.write('+QUEUED\r\n');
        } else if (command === 'EXEC') {
          socket.write('*1\r\n:1\r\n');
        } else {
          socket.write('+OK\r\n');
        }
      }
    });
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  return {
    url: `redis://127.0.0.1:${server.address().port}`,
    received,
    close: async () => {
      for (const socket of sockets) socket.destroy();
      await new Promise((resolve) => server.close(resolve));
    },
  };
};

// Parses one RESP array of bulk strings from the start of buffer, or null when incomplete.
const parseCommand = (buffer) => {
  const text = buffer.toString('latin1');
  if (!text.startsWith('*')) return null;
  let offset = text.indexOf('\r\n');
  if (offset < 0) return null;
  const count = Number(text.slice(1, offset));
  offset += 2;
  const command = [];
  for (let index = 0; index < count; index += 1) {
    const end = text.indexOf('\r\n', offset);
    if (end < 0) return null;
    const length = Number(text.slice(offset + 1, end));
    const start = end + 2;
    if (text.length < start + length + 2) return null;
    command.push(text.slice(start, start + length));
    offset = start + length + 2;
  }
  return { command, length: offset };
};

describe('compare-and-delete on a connection that drops', () => {
  const cleanups = [];
  afterEach(async () => {
    while (cleanups.length) await cleanups.pop()();
  });

  it.each(['WATCH', 'GET', 'EXEC'])(
    'fails the release safely when the connection drops at %s, without an unhandled error',
    async (dropOn) => {
      const valkey = await startFakeValkey({ dropOn, value: 'owner-a' });
      cleanups.push(valkey.close);
      const client = new RedisClient();
      client.redis_url = valkey.url;
      await client.connect();
      cleanups.push(() => client.client.destroy());
      const unhandled = vi.fn();
      process.on('uncaughtException', unhandled);
      cleanups.push(() => process.off('uncaughtException', unhandled));

      expect(await client.deleteIfEquals('claim-key', 'owner-a')).toBe(false);
      // Give a late 'error' event from the dropped connection a chance to surface.
      await new Promise((resolve) => setTimeout(resolve, 50));
      expect(unhandled).not.toHaveBeenCalled();
      expect(valkey.received).toContain(dropOn);
      // The parent connection is unaffected.
      expect(client.isConnected).toBe(true);
    }
  );

  it('deletes when the transaction completes', async () => {
    const valkey = await startFakeValkey({ dropOn: 'NONE', value: 'owner-a' });
    cleanups.push(valkey.close);
    const client = new RedisClient();
    client.redis_url = valkey.url;
    await client.connect();
    cleanups.push(() => client.client.destroy());

    expect(await client.deleteIfEquals('claim-key', 'owner-a')).toBe(true);
    expect(await client.deleteIfEquals('claim-key', 'owner-b')).toBe(false);
  });
});
