import { queryOptions } from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import {
  readJourneyTimingSummary,
  readPlaybackDeliverySummary,
  readPlaybackStartupSummary,
  type JourneySummaryWindow,
} from './performanceApi';

export const journeyTimingQuery = (window: JourneySummaryWindow) =>
  queryOptions({
    queryKey: queryKeys.performanceJourneys(window),
    queryFn: ({ signal }) => readJourneyTimingSummary(window, signal),
  });

export const playbackStartupQuery = () =>
  queryOptions({
    queryKey: queryKeys.playbackStartup(),
    queryFn: ({ signal }) => readPlaybackStartupSummary(signal),
  });

export const playbackDeliveryQuery = () =>
  queryOptions({
    queryKey: queryKeys.playbackDelivery(),
    queryFn: ({ signal }) => readPlaybackDeliverySummary(signal),
  });
