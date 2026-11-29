import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

import { describe, expect, it } from 'vitest';

const trivyCiConfig = readFileSync(
  resolve(process.cwd(), '../../.github/workflows/ci.yml'),
  'utf8'
);

describe('Trivy container scanning CI config', () => {
  it('scans the exact Web image built by the unified CI workflow', () => {
    // Built with docker/build-push-action (GitHub's build cache) and loaded for Trivy.
    expect(trivyCiConfig).toContain('context: apps/web\n          tags: velvet-web:ci\n          load: true');
    expect(trivyCiConfig).toContain('sh scripts/trivy.sh image');
    expect(trivyCiConfig).toContain('velvet-web:ci');
  });

  it('uploads a JSON report and fails on critical findings', () => {
    // The scan runs from CI's Debian job container, where a bind mount would name a host path,
    // so Trivy writes the report to stdout.
    expect(trivyCiConfig).toContain('image --format json velvet-web:ci > trivy-results.json');
    expect(trivyCiConfig).toContain('--exit-code 1 --severity CRITICAL');
    expect(trivyCiConfig).toContain('path: trivy-results.json');
  });
});
