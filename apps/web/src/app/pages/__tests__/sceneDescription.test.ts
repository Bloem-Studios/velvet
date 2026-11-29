// @vitest-environment node
import { describe, expect, it } from 'vitest';

import { getTruncatedSceneDescription, isLongSceneDescription } from '../sceneDescription';

describe('scene description', () => {
  it('collapses a description longer than four lines to its first four', () => {
    const description = ['a', 'b', 'c', 'd', 'e'].join('\n');
    expect(isLongSceneDescription(description)).toBe(true);
    expect(getTruncatedSceneDescription(description)).toBe(['a', 'b', 'c', 'd'].join('\n'));
  });

  it('collapses a description longer than 400 characters', () => {
    const description = 'x'.repeat(401);
    expect(isLongSceneDescription(description)).toBe(true);
    expect(getTruncatedSceneDescription(description)).toBe(`${'x'.repeat(400)}...`);
  });

  it('leaves a short description whole', () => {
    expect(isLongSceneDescription('Short.')).toBe(false);
    expect(getTruncatedSceneDescription('Short.')).toBe('Short.');
  });
});
