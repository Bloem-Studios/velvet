import { recordJourneyTimings } from '../velvet/generated';
import { VelvetSdkError } from '../velvet/sdkTransport';
import type { JourneySender } from './journeyReporter';

const DISABLED_CODE = 'performance_journeys_disabled';

/**
 * JourneySender backed by the generated SDK operation `recordJourneyTimings`. Timings are
 * telemetry nothing on screen waits for, so they go at low fetch priority; browsers without
 * Fetch Priority ignore the option.
 */
export const sendJourneyTimingsWithSdk: JourneySender = async (samples, { keepalive }) => {
  try {
    await recordJourneyTimings({
      body: { samples },
      keepalive,
      priority: 'low',
      throwOnError: true,
    });
    return 'sent';
  } catch (error) {
    if (error instanceof VelvetSdkError && error.status === 404 && error.code === DISABLED_CODE) {
      return 'disabled';
    }
    return 'failed';
  }
};
