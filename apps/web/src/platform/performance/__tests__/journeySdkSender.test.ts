import { afterEach, describe, expect, it, vi } from 'vitest';

import { sendJourneyTimingsWithSdk } from '../journeySdkSender';
import type { JourneySample } from '../journeys';

const samples: JourneySample[] = [
  { journey: 'scene_open', platform: 'web', build: '2026.09.20.1615', durationMs: 321 },
];

const captureRequests = (response: () => Response) => {
  const requests: Request[] = [];
  vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    requests.push(new Request(input, init));
    return response();
  });
  return requests;
};

describe('sendJourneyTimingsWithSdk', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('posts only the numbers-only batch to the recordJourneyTimings operation', async () => {
    const requests = captureRequests(() => new Response(null, { status: 202 }));

    await expect(sendJourneyTimingsWithSdk(samples, { keepalive: true })).resolves.toBe('sent');

    expect(requests).toHaveLength(1);
    const [request] = requests;
    expect(new URL(request.url).pathname).toBe('/api/v1/performance/journey-timings');
    expect(request.method).toBe('POST');
    expect(request.keepalive).toBe(true);
    expect(await request.json()).toEqual({ samples });
  });

  it('reports the server opt-out as disabled', async () => {
    captureRequests(() =>
      Response.json(
        { code: 'performance_journeys_disabled', error: { message: 'Disabled.' } },
        { status: 404 }
      )
    );
    await expect(sendJourneyTimingsWithSdk(samples, { keepalive: false })).resolves.toBe(
      'disabled'
    );
  });

  it('treats rate limits, validation and network errors as a dropped batch', async () => {
    captureRequests(() =>
      Response.json({ code: 'performance_rate_limited', error: { message: 'Slow down.' } }, {
        status: 429,
      })
    );
    await expect(sendJourneyTimingsWithSdk(samples, { keepalive: false })).resolves.toBe('failed');

    vi.restoreAllMocks();
    vi.spyOn(globalThis, 'fetch').mockRejectedValue(new TypeError('offline'));
    await expect(sendJourneyTimingsWithSdk(samples, { keepalive: false })).resolves.toBe('failed');
  });
});
