import { describe, expect, it } from 'vitest';
import type { PausedHardwareDevice } from '../../velvet/generated';
import {
  pausedDeviceCause,
  quarantineCauseLabel,
  quarantineOperationLabel,
  quarantineSourceLabel,
  stallMediaLabel,
} from '../hardwareStallCopy';

const device = (cause: PausedHardwareDevice['cause']): PausedHardwareDevice => ({
  device: 'cuda:0',
  trippedAt: '2026-11-19T10:47:00Z',
  softwareUntil: '2026-11-19T11:17:00Z',
  cause,
});

const event = {
  device: 'cuda:0',
  source: 'playback' as const,
  reason: 'hardware playback transcode wrote no segment within 20s',
  at: '2026-11-19T10:47:00Z',
};

describe('hardware stall copy', () => {
  it('names the source the way people do', () => {
    expect(stallMediaLabel({ codec: 'hevc', width: 7680, height: 3840, vr: true })).toBe(
      '8K HEVC VR'
    );
    expect(stallMediaLabel({ codec: 'h264', width: 1920, height: 1080 })).toBe('1080p H.264');
    expect(stallMediaLabel({ codec: 'av1' })).toBe('AV1');
    // A stereo preview already says VR.
    expect(stallMediaLabel({ codec: 'hevc', vr: true }, 'stereo_preview')).toBe('HEVC');
    expect(stallMediaLabel(undefined)).toBe('');
  });

  it('explains each trigger in plain words', () => {
    expect(
      pausedDeviceCause(
        device({
          ...event,
          trigger: 'playback_first_output',
          operation: 'playback_transcode',
          media: { vr: true },
          stallTimeoutSeconds: 20,
        })
      )
    ).toMatch(/after a playback transcode \(VR\) wrote no video within 20 seconds of starting\.$/);
    expect(
      pausedDeviceCause(
        device({
          ...event,
          trigger: 'probe_timeout',
          operation: 'sprite',
          stallTimeoutSeconds: 120,
        })
      )
    ).toMatch(/after a test run of a seek-bar image decode produced nothing for 2 minutes\.$/);
    expect(
      pausedDeviceCause(device({ ...event, trigger: 'job_deadline', operation: 'fingerprint' }))
    ).toMatch(/after a fingerprint decode was still stuck when its job's time limit ran out\.$/);
  });

  it("falls back to the server's reason for a trigger it does not know", () => {
    expect(pausedDeviceCause(device({ ...event, trigger: 'something_new' }))).toMatch(
      /: hardware playback transcode wrote no segment within 20s\.$/
    );
  });

  it('says when several different files paused a GPU, and the new device evidence', () => {
    expect(
      pausedDeviceCause(
        device({ ...event, trigger: 'stall_timeout', distinctFiles: 3, windowSeconds: 600 })
      )
    ).toMatch(
      /^Paused at .* after 3 different files stopped responding on it within 10 minutes\.$/
    );
    expect(
      pausedDeviceCause(device({ ...event, trigger: 'probe_failed', operation: 'preview' }))
    ).toMatch(/after a test run of a preview decode failed on it\.$/);
    expect(
      pausedDeviceCause(device({ ...event, trigger: 'process_abandoned', operation: 'sprite' }))
    ).toMatch(/after a seek-bar image decode stopped responding and could not be stopped\.$/);
  });

  it('says when a GPU error after a reset paused a GPU, and marks such a quarantined file', () => {
    expect(
      pausedDeviceCause(device({ ...event, trigger: 'hardware_decode_error', operation: 'sprite' }))
    ).toMatch(/after a seek-bar image decode failed with a GPU error\.$/);
    expect(quarantineCauseLabel('hardware_decode_error')).toBe('Failed with a GPU error');
    expect(quarantineCauseLabel('stall_timeout')).toBe('');
    expect(quarantineCauseLabel(undefined)).toBe('');
    expect(quarantineOperationLabel('transcoded_rendition')).toBe('Rendition');
  });

  it('labels a quarantined file and its work', () => {
    expect(
      quarantineSourceLabel(
        { codec: 'hevc', width: 8192, height: 4096, bitDepth: 8, vr: true },
        'hevc-8bit-beyond_uhd-vr'
      )
    ).toBe('8K HEVC 8-bit VR');
    expect(quarantineSourceLabel(undefined, 'unknown-unknown-unknown')).toBe(
      'unknown-unknown-unknown'
    );
    expect(quarantineOperationLabel('stereo_preview')).toBe('VR preview');
    expect(quarantineOperationLabel('future_operation')).toBe('future_operation');
  });
});
