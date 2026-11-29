// @vitest-environment node
import http from 'node:http';
import { once } from 'node:events';

import express from 'express';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { configureGatewayQueryParsing } from '../query-parsing.js';

// Express 5 defaults to the "simple" (node:querystring) parser, which keeps `a[]=1` as a literal
// `a[]` key. The gateway keeps Express 4's qs-based parsing for every mounted router.
describe('gateway query parsing', () => {
  let server;
  let origin;

  beforeAll(async () => {
    const app = configureGatewayQueryParsing(express());
    const router = express.Router();
    router.get('/echo', (req, res) => res.json(req.query));
    app.use('/nested', router);
    server = http.createServer(app);
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    origin = `http://127.0.0.1:${server.address().port}`;
  });

  afterAll(async () => {
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  });

  const query = async (search) => (await fetch(`${origin}/nested/echo?${search}`)).json();

  it('parses bracketed arrays', async () => {
    expect(await query('a[]=1&a[]=2')).toEqual({ a: ['1', '2'] });
    expect(await query('actorsIds[]=12&channelsIds[]=5&excludeTagIds[]=6')).toEqual({
      actorsIds: ['12'],
      channelsIds: ['5'],
      excludeTagIds: ['6'],
    });
  });

  it('parses indexed arrays', async () => {
    expect(await query('a[0]=1')).toEqual({ a: ['1'] });
    expect(await query('a[0]=1&a[1]=2')).toEqual({ a: ['1', '2'] });
  });

  it('keeps Jellyfin flat parameters as before', async () => {
    expect(await query('ItemIds=a,b&JobId=7')).toEqual({ ItemIds: 'a,b', JobId: '7' });
    expect(await query('Fields=Overview&Fields=Genres')).toEqual({
      Fields: ['Overview', 'Genres'],
    });
    expect(await query('SearchTerm=a%20b&Limit=20')).toEqual({ SearchTerm: 'a b', Limit: '20' });
  });
});
