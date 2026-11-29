import { describe, expect, it, vi } from 'vitest';
import {
  rejectDisabledStashMigrationRoute,
  resolveStashMigrationBoundary,
} from '../stash-migration-boundary.js';

describe('Stash migration boundary', () => {
  it('is absent by default and ignores ambient Stash configuration', () => {
    expect(
      resolveStashMigrationBoundary({
        STASH_API_URL: 'https://stash.example/graphql',
        STASH_API_KEY: 'must-not-activate-the-bridge',
      })
    ).toEqual({ enabled: false, serverOrigin: null, serviceToken: null });
  });

  it('requires an explicit flag and complete private configuration', () => {
    expect(() =>
      resolveStashMigrationBoundary({ VELVET_STASH_MIGRATION_BRIDGE_ENABLED: 'true' })
    ).toThrow(/requires VELVET_SERVER_URL and VELVET_STASH_BRIDGE_TOKEN/);

    expect(
      resolveStashMigrationBoundary({
        VELVET_STASH_MIGRATION_BRIDGE_ENABLED: 'true',
        VELVET_SERVER_URL: 'https://velvet.example',
        VELVET_STASH_BRIDGE_TOKEN: 'scoped-service-token',
      })
    ).toEqual({
      enabled: true,
      serverOrigin: 'https://velvet.example',
      serviceToken: 'scoped-service-token',
    });
  });

  it('fails closed for malformed or non-http upstreams', () => {
    for (const serverUrl of ['relative/api', 'file:///tmp/velvet']) {
      expect(() =>
        resolveStashMigrationBoundary({
          VELVET_STASH_MIGRATION_BRIDGE_ENABLED: 'true',
          VELVET_SERVER_URL: serverUrl,
          VELVET_STASH_BRIDGE_TOKEN: 'scoped-service-token',
        })
      ).toThrow(/HTTP or HTTPS origin/);
    }
  });

  it('returns a bounded not-found response when migration mode is disabled', () => {
    const json = vi.fn();
    const status = vi.fn(() => ({ json }));
    rejectDisabledStashMigrationRoute({ status });
    expect(status).toHaveBeenCalledWith(404);
    expect(json).toHaveBeenCalledWith({
      error: 'Not found',
      message: 'The optional Stash migration bridge is not enabled.',
    });
  });
});
