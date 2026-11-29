// @vitest-environment node
import { describe, expect, it } from 'vitest';

import { markPluginClientUnavailable, parsePluginAvailability } from '../availability';

describe('plugin availability', () => {
  it('accepts the sanitized server manifest', () => {
    expect(
      parsePluginAvailability({
        enabled: true,
        state: 'active',
        plugins: [
          {
            id: 'userData',
            name: '@example/user-data',
            version: '1.2.3',
            status: 'active',
            modules: ['user-data'],
          },
        ],
        modules: {
          userData: {
            status: 'active',
            provider: 'plugin',
            pluginId: 'userData',
            clientEntry: '/api/plugins/userData/client.js',
          },
        },
      })
    ).toEqual({
      enabled: true,
      state: 'active',
      plugins: [
        {
          id: 'userData',
          name: '@example/user-data',
          version: '1.2.3',
          status: 'active',
          modules: ['user-data'],
        },
      ],
      modules: {
        userData: {
          status: 'active',
          provider: 'plugin',
          pluginId: 'userData',
          clientEntry: '/api/plugins/userData/client.js',
        },
      },
    });
  });

  it('falls back to an unavailable plugin manifest for malformed responses', () => {
    expect(parsePluginAvailability({ enabled: true, plugins: 'secret-token' })).toEqual({
      enabled: false,
      state: 'unavailable',
      plugins: [],
      modules: {
        userData: {
          status: 'unavailable',
          provider: 'plugin',
        },
      },
    });
  });

  it('marks a failed browser activation unavailable in the cached manifest', () => {
    const availability = parsePluginAvailability({
      enabled: true,
      state: 'active',
      plugins: [
        {
          id: 'userData',
          name: '@example/user-data',
          status: 'active',
          modules: ['user-data'],
        },
      ],
      modules: {
        userData: {
          status: 'active',
          provider: 'plugin',
          pluginId: 'userData',
          clientEntry: '/api/plugins/userData/client.js',
        },
      },
    });

    expect(markPluginClientUnavailable(availability, 'userData')).toMatchObject({
      state: 'degraded',
      plugins: [
        {
          id: 'userData',
          status: 'unavailable',
          modules: [],
          error: { code: 'PLUGIN_CLIENT_ACTIVATION_FAILED' },
        },
      ],
      modules: { userData: { status: 'unavailable', provider: 'plugin' } },
    });
    expect(availability.state).toBe('active');
  });
});
