import {
  clearDirectPlayFailures,
  getJourneyTimingSummary,
  getPlaybackDeliverySummary,
  getPlaybackStartupSummary,
  type JourneyTimingSummary,
  type PlaybackDeliverySummary,
  type PlaybackStartupSummary,
} from '../velvet/generated';
import { VelvetSdkError, callVelvetSdk, compatibleVelvetSignal } from '../velvet/sdkTransport';

export type JourneySummaryWindow = JourneyTimingSummary['window'];

export type JourneySummaryResult =
  { status: 'ready'; summary: JourneyTimingSummary } | { status: 'disabled' };

const isCollectionDisabled = (error: unknown) =>
  error instanceof VelvetSdkError &&
  error.status === 404 &&
  error.code === 'performance_journeys_disabled';

export const readJourneyTimingSummary = async (
  window: JourneySummaryWindow,
  signal?: AbortSignal
): Promise<JourneySummaryResult> => {
  try {
    const summary = await callVelvetSdk(() =>
      getJourneyTimingSummary({
        query: { window },
        signal: compatibleVelvetSignal(signal),
        throwOnError: true,
      })
    );
    return { status: 'ready', summary };
  } catch (error) {
    if (isCollectionDisabled(error)) return { status: 'disabled' };
    throw error;
  }
};

export const readPlaybackStartupSummary = async (
  signal?: AbortSignal
): Promise<PlaybackStartupSummary> =>
  callVelvetSdk(() =>
    getPlaybackStartupSummary({ signal: compatibleVelvetSignal(signal), throwOnError: true })
  );

export const readPlaybackDeliverySummary = async (
  signal?: AbortSignal
): Promise<PlaybackDeliverySummary> =>
  callVelvetSdk(() =>
    getPlaybackDeliverySummary({ signal: compatibleVelvetSignal(signal), throwOnError: true })
  );

/**
 * Forgets every device's remembered direct-play failures; returns how many. The
 * hardware encoders' overshoot memory is kept: it is not a direct-play failure.
 */
export const forgetDirectPlayFailures = async (): Promise<number> => {
  const result = await callVelvetSdk(() =>
    clearDirectPlayFailures({ query: { scope: 'clients' }, throwOnError: true })
  );
  return result.cleared;
};
