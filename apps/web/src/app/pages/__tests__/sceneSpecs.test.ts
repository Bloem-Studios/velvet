import { describe, expect, it } from 'vitest';
import { resolutionClass } from '../../../platform/velvet/presentationSpecs';

import {
  deriveSceneSpecs,
  framesPerSecond,
  hasInteractiveScript,
  sceneResolutions,
  type SpecVersion,
} from '../sceneSpecs';

const flat = { kind: 'flat', projection: 'rectilinear', stereoLayout: 'mono' };
const vr180 = { kind: 'vr180', projection: 'equirectangular_180', stereoLayout: 'side_by_side' };

const version = (
  presentation: SpecVersion['presentation'],
  width: number,
  height: number,
  overrides: Partial<SpecVersion['rendition']> = {}
): SpecVersion => ({
  presentation,
  rendition: {
    width,
    height,
    durationMs: 3_725_000,
    frameRate: '60/1',
    availability: [{ available: true }],
    timedActions: [],
    ...overrides,
  },
});

const asRecord = (specs: ReturnType<typeof deriveSceneSpecs>) =>
  Object.fromEntries(specs.map((spec) => [spec.key, spec.value]));

describe('scene spec grid', () => {
  it('shows VR rows for a VR scene from the selected VR version', () => {
    const selected = version(vr180, 8192, 4096, { frameRate: '60000/1001' });
    const specs = deriveSceneSpecs({
      selected,
      versions: [selected, version(vr180, 5760, 2880), version(vr180, 3840, 1920)],
      releaseDate: 'Nov 13, 2026',
    });
    expect(specs.map((spec) => spec.key)).toEqual([
      'duration',
      'releaseDate',
      'resolution',
      'fps',
      'degree',
      'format',
    ]);
    expect(asRecord(specs)).toEqual({
      duration: '1:02:05',
      releaseDate: 'Nov 13, 2026',
      resolution: '8K, 6K, 4K',
      fps: '59.94',
      degree: '180°',
      format: '3D (SBS)',
    });
  });

  it('has no Degree or Format rows for a flat scene', () => {
    const selected = version(flat, 3840, 2160);
    const specs = asRecord(
      deriveSceneSpecs({
        selected,
        versions: [selected, version(flat, 1920, 1080)],
        releaseDate: '',
      })
    );
    expect(specs).toEqual({ duration: '1:02:05', resolution: '4K, 1080p', fps: '60' });
  });

  it('leaves out every value it does not know instead of saying unknown', () => {
    const selected = version(
      { kind: 'vr', projection: 'equirectangular_360', stereoLayout: 'unknown_layout' },
      0,
      0,
      { durationMs: 0, frameRate: '' }
    );
    const specs = deriveSceneSpecs({ selected, versions: [selected], releaseDate: '' });
    expect(asRecord(specs)).toEqual({ degree: '360°' });
    expect(deriveSceneSpecs({ versions: [], releaseDate: '' })).toEqual([]);
  });

  it('takes VR rows from the first available VR version when a flat one is selected', () => {
    const selected = version(flat, 1920, 1080);
    const specs = asRecord(
      deriveSceneSpecs({
        selected,
        versions: [
          selected,
          version(
            { kind: 'vr', projection: 'fisheye_190', stereoLayout: 'top_bottom' },
            7680,
            3840,
            {
              availability: [{ available: false }],
            }
          ),
          version(
            {
              kind: 'vr',
              projection: 'fisheye_200',
              stereoLayout: 'top_bottom',
              horizontalFov: 200,
            },
            5760,
            5760
          ),
        ],
        releaseDate: '',
      })
    );
    expect(specs.degree).toBe('200° fisheye');
    expect(specs.format).toBe('3D (OU)');
    // The unavailable 8K version is not offered by the picker, so it is not listed.
    expect(specs.resolution).toBe('6K, 1080p');
  });
});

describe('resolution line', () => {
  it('classifies by the long edge for K classes and the short edge for flat video', () => {
    expect(resolutionClass(8192, 4096, true)).toBe('8K');
    expect(resolutionClass(7200, 3600, true)).toBe('7K');
    expect(resolutionClass(5760, 2880, true)).toBe('6K');
    expect(resolutionClass(5120, 2560, true)).toBe('5K');
    expect(resolutionClass(4096, 2048, true)).toBe('4K');
    expect(resolutionClass(2880, 1440, true)).toBe('3K');
    expect(resolutionClass(1920, 960, true)).toBe('2K');
    expect(resolutionClass(3840, 2160, false)).toBe('4K');
    expect(resolutionClass(2560, 1440, false)).toBe('1440p');
    expect(resolutionClass(1920, 800, false)).toBe('720p');
    expect(resolutionClass(1920, 1080, false)).toBe('1080p');
    expect(resolutionClass(640, 360, false)).toBe('360p');
    expect(resolutionClass(0, 1080, false)).toBe('');
  });

  it('lists each class once, highest first, whatever order the versions come in', () => {
    expect(
      sceneResolutions([
        version(vr180, 3840, 1920),
        version(vr180, 8192, 4096),
        version(vr180, 4096, 2048),
        version(flat, 1920, 1080),
        version(vr180, 5760, 2880),
        version(vr180, 1920, 960),
      ])
    ).toEqual(['8K', '6K', '4K', '2K', '1080p']);
  });

  it('reads frame rates as numbers', () => {
    expect(framesPerSecond('30000/1001')).toBe('29.97');
    expect(framesPerSecond('60')).toBe('60');
    expect(framesPerSecond('0/0')).toBe('');
    expect(framesPerSecond('abc')).toBe('');
    expect(framesPerSecond(undefined)).toBe('');
  });
});

describe('interactive script badge', () => {
  it('shows exactly when an enabled, playable track is bound', () => {
    const withTracks = (tracks: Array<{ enabled: boolean; status: string }>) => [
      version(flat, 1920, 1080),
      version(flat, 1280, 720, { timedActions: tracks }),
    ];
    expect(hasInteractiveScript(withTracks([{ enabled: true, status: 'playable' }]))).toBe(true);
    expect(hasInteractiveScript(withTracks([{ enabled: false, status: 'playable' }]))).toBe(false);
    expect(hasInteractiveScript(withTracks([{ enabled: true, status: 'invalid' }]))).toBe(false);
    expect(hasInteractiveScript(withTracks([]))).toBe(false);
  });
});
