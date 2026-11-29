import { describe, expect, it } from 'vitest';

import { jellyfinCapabilities } from './jellyfin-capabilities.js';

describe('Jellyfin/Emby playback negotiation', () => {
  it('normalizes real Jellyfin direct-play and transcode profiles', () => {
    expect(
      jellyfinCapabilities({
        MaxStreamingBitrate: 12_000_000,
        DeviceProfile: {
          MaxStreamingBitrate: 10_000_000,
          DirectPlayProfiles: [
            { Container: 'mp4,mkv', VideoCodec: 'h264,hevc', AudioCodec: 'aac,opus' },
          ],
          TranscodingProfiles: [
            { Container: 'ts', VideoCodec: 'h264', AudioCodec: 'aac', Protocol: 'hls' },
          ],
        },
      })
    ).toMatchObject({
      containers: ['mp4', 'mkv'],
      videoCodecs: ['h264', 'hevc'],
      audioCodecs: ['aac', 'opus'],
      maxBitrate: 10_000_000,
      allowRemux: true,
      allowTranscode: true,
    });
  });

  it('offers the audio its transcoding profiles take, so a profile without AAC keeps a plan', () => {
    const capabilities = jellyfinCapabilities({
      DeviceProfile: {
        DirectPlayProfiles: [{ Container: 'mkv', VideoCodec: 'hevc', AudioCodec: 'ac3,eac3,dts' }],
        TranscodingProfiles: [
          { Container: 'ts', VideoCodec: 'h264', AudioCodec: 'aac,mp3', Protocol: 'hls' },
        ],
      },
    });
    expect(capabilities.audioCodecs).toEqual(['ac3', 'eac3', 'dts', 'aac', 'mp3']);
  });
});
