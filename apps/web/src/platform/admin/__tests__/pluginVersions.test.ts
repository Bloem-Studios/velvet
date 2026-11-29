// @vitest-environment node
import { describe, expect, it } from 'vitest';
import { comparePluginVersions } from '../pluginVersions';

describe('plugin version precedence', () => {
  it.each([
    ['1.0.0-alpha-y', '1.0.0-alpha-z'],
    ['1.0.0-alpha.2', '1.0.0-alpha.10'],
    ['1.0.0-rc.1', '1.0.0'],
    ['1.9.0', '1.10.0'],
  ])('recognizes %s as older than %s for downgrade confirmation', (older, newer) => {
    expect(comparePluginVersions(older, newer)).toBeLessThan(0);
  });
  it('ignores build metadata when choosing a release', () => {
    expect(comparePluginVersions('1.0.0+build.2', '1.0.0+build.1')).toBe(0);
  });
});
