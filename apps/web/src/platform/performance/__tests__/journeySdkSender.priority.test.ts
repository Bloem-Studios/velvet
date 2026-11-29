import { describe, expect, it, vi } from 'vitest';

import type { JourneySample } from '../journeys';

const recordJourneyTimings = vi.hoisted(() =>
  vi.fn<(options: unknown) => Promise<object>>(async () => ({}))
);
vi.mock('../../velvet/generated', () => ({ recordJourneyTimings }));

import { sendJourneyTimingsWithSdk } from '../journeySdkSender';

const samples: JourneySample[] = [
  { journey: 'scene_open', platform: 'web', build: '2026.09.20.1615', durationMs: 321 },
];

// Journey timings are telemetry that nothing on screen waits for, so they ask for a low fetch
// priority (deprioritize-background-fetches). Browsers without Fetch Priority ignore
// the option and send at their default priority, as before.
describe('sendJourneyTimingsWithSdk priority', () => {
  it.each([false, true])('sends at low priority (keepalive %s)', async (keepalive) => {
    await sendJourneyTimingsWithSdk(samples, { keepalive });

    expect(recordJourneyTimings).toHaveBeenLastCalledWith(
      expect.objectContaining({ keepalive, priority: 'low', body: { samples } })
    );
  });
});
