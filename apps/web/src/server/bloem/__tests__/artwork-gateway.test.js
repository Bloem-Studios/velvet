// @vitest-environment node
import fs from 'node:fs';

import { describe, expect, it } from 'vitest';

import {
  browserGatewayTier,
  createBrowserGatewayRoutes,
  matchGatewayRoute,
} from '../../velvet-gateway-routes.js';

// Bloem: the gateway must forward every artwork role the contract publishes. A role it does not
// know answers 405 before Core sees it (the scene backdrop did, so the movie page never showed
// one). The roles are read from the generated types, the web's copy of the OpenAPI enum.
const generatedTypes = fs.readFileSync(
  new URL('../../../platform/velvet/generated/types.gen.ts', import.meta.url),
  'utf8'
);

const publishedArtworkRoles = () => {
  const match = /export type ArtworkRole =([^;]+);/.exec(generatedTypes);
  expect(match).not.toBeNull();
  return [...match[1].matchAll(/'([^']+)'/g)].map(([, role]) => role);
};

const artworkUrl = (targetKind, role) =>
  `/api/v1/libraries/library-1/artwork/${targetKind}/target-1/${role}`;

describe('Bloem artwork gateway routes', () => {
  it('forwards every published ArtworkRole', () => {
    const roles = publishedArtworkRoles();
    expect(roles).toContain('backdrop');
    for (const role of roles) {
      for (const method of ['GET', 'POST', 'PUT', 'DELETE']) {
        expect(matchGatewayRoute(method, artworkUrl('scene', role)), `${method} ${role}`).not.toBeNull();
      }
      expect(
        matchGatewayRoute('POST', `${artworkUrl('scene', role)}/upload`),
        `upload ${role}`
      ).not.toBeNull();
    }
  });

  it('lets every viewer read a scene backdrop; everything else about artwork stays admin', () => {
    expect(matchGatewayRoute('GET', artworkUrl('scene', 'backdrop'))?.tier).toBe('read');
    expect(matchGatewayRoute('HEAD', artworkUrl('scene', 'backdrop'))?.tier).toBe('read');
    expect(matchGatewayRoute('POST', `${artworkUrl('scene', 'backdrop')}/upload`)?.tier).toBe(
      'admin'
    );
    for (const method of ['POST', 'PUT', 'DELETE']) {
      expect(matchGatewayRoute(method, artworkUrl('scene', 'backdrop'))?.tier).toBe('admin');
    }
    // Only the scene backdrop read widened.
    expect(matchGatewayRoute('GET', artworkUrl('scene', 'cover'))?.tier).toBe('admin');
    expect(matchGatewayRoute('GET', artworkUrl('studio', 'backdrop'))?.tier).toBe('admin');
    expect(matchGatewayRoute('GET', artworkUrl('scene', 'backdropx'))).toBeNull();
  });

  it('admits a non-administrator to the scene backdrop read', () => {
    const calls = [];
    const pass = (name) => (_request, _response, next) => {
      calls.push(name);
      next();
    };
    const handler = createBrowserGatewayRoutes({
      requireAuth: pass('auth'),
      requireAdmin: (_request, response) => {
        calls.push('admin-refused');
        response.statusCode = 403;
      },
      admission: pass('admission'),
      gateway: (_request, response) => {
        calls.push('gateway');
        response.statusCode = 200;
      },
    });
    const request = {
      method: 'GET',
      url: artworkUrl('scene', 'backdrop'),
      originalUrl: artworkUrl('scene', 'backdrop'),
      headers: {},
    };
    expect(browserGatewayTier(request)).toBe('read');
    const response = { statusCode: 0 };
    handler(request, response, () => calls.push('fell-through'));
    expect(calls).toEqual(['auth', 'admission', 'gateway']);
    expect(response.statusCode).toBe(200);
  });
});
